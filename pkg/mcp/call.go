package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// call returns what answers a call to t: its handler within its middlewares, under a deadline of
// timeout unless that is 0.
func (t Tool) call(timeout time.Duration) sdk.ToolHandler {
	var args schema
	if err := json.Unmarshal([]byte(t.InputSchema), &args); err != nil {
		panic("mcp: input schema of tool " + t.Name + ": " + err.Error())
	}
	t.Handler = t.Middlewares.Then(args.checked(t.Handler))
	return func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		in := exchangeOf(ctx)
		// The request's context ends once the client leaves, which the SDK's does not.
		ctx = in.r.Context()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		body := []byte(req.Params.Arguments)
		if len(body) == 0 || string(body) == "null" {
			body = []byte("{}")
		}
		r := in.r.Clone(ctx)
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		r.Header.Set("Content-Type", "application/json")
		for _, name := range []string{"Content-Length", "Content-Encoding", "Accept-Encoding"} {
			r.Header.Del(name)
		}
		w := &response{header: http.Header{}}
		// The answer to a call that does not return.
		status, text := http.StatusInternalServerError, statusText(http.StatusInternalServerError)
		isolate(ctx, func() { status, text = t.answer(w, r) })
		in.w.AddAccessFields(append(w.access, log.String("tool", t.Name), log.Int("tool_status", status))...)
		return &sdk.CallToolResult{
			IsError: status >= 300,
			Content: []sdk.Content{&sdk.TextContent{Text: text}},
		}, nil
	}
}

// isolate runs f on a goroutine of its own and returns once that has ended: f returned, it panicked,
// which is logged under ctx, or it called runtime.Goexit, as t.FailNow in a stub does. On the SDK's
// goroutine a panic would end the process, and a Goexit leave the request without an answer.
func isolate(ctx context.Context, f func()) {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		defer func() { _ = recover() }()
		defer logPanic(ctx) // of the logger, on a value it cannot encode
		defer logPanic(ctx)
		f()
	}()
	<-ended
}

// logPanic, deferred, recovers a panic and logs it under ctx with its stack.
func logPanic(ctx context.Context) {
	if rec := recover(); rec != nil {
		log.Default().WithContext(ctx).Error("panic recovered",
			log.Any("panic", rec),
			log.String("stack", string(debug.Stack())),
		)
	}
}

// statusClientClosed is the status of a call whose client left before the tool answered, as
// [server.AccessLog] gives a request.
const statusClientClosed = 499

// answer returns the status and the text of what t answers r on w.
func (t Tool) answer(w *response, r *http.Request) (status int, text string) {
	t.Handler.ServeHTTP(w, r)
	// A handler may have written nothing: past the deadline WriteError answers 504 for it, for a
	// client that left it writes nothing, and otherwise the status is net/http's 200.
	if err := r.Context().Err(); err != nil {
		server.WriteError(w, r, err)
		w.WriteHeader(statusClientClosed)
	}
	w.WriteHeader(http.StatusOK)
	if w.status >= 300 {
		return w.status, w.failure(t.Errors)
	}
	return w.status, cmp.Or(w.text(), "OK")
}

// statusText returns what a failure without a body says: its status text, in lower case as in
// craftgo's own answers, or the number of a status that has none.
func statusText(status int) string {
	return cmp.Or(strings.ToLower(http.StatusText(status)), strconv.Itoa(status))
}

// response is the writer of an answer that is read when it is whole: a tool's, for the text of the
// result, and the transport's, for the request's own writer.
type response struct {
	header http.Header
	status int // 0 until the head is written
	body   bytes.Buffer
	failed server.StatusError
	access []log.Field
}

func (w *response) Header() http.Header { return w.header }

// WriteHeader keeps the first final status, and panics on a code net/http panics on.
func (w *response) WriteHeader(code int) {
	if code < 100 || code > 999 {
		panic(fmt.Sprintf("invalid WriteHeader code %d", code))
	}
	if code >= 200 && !w.Committed() {
		w.status = code
	}
}

func (w *response) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

// Flush commits the head, as net/http's writer does.
func (w *response) Flush() { w.WriteHeader(http.StatusOK) }

// Committed tells [server.WriteError] whether the answer is under way.
func (w *response) Committed() bool { return w.status != 0 }

// Failed receives the error [server.WriteError] writes.
func (w *response) Failed(err server.StatusError) { w.failed = err }

// AddAccessFields receives the fields [server.AddAccessFields] adds.
func (w *response) AddAccessFields(fields ...log.Field) { w.access = append(w.access, fields...) }

// unescape undoes the escapes encoding/json writes for <, > and & in a string. The pair for the
// escaped backslash leaves the text `\u003c` as it is.
var unescape = strings.NewReplacer(`\\`, `\\`, `\u003c`, "<", `\u003e`, ">", `\u0026`, "&")

// text returns the body as the model reads it: a JSON string as its own text, unless that is empty,
// and anything else without the escapes of HTML.
func (w *response) text() string {
	var s string
	if json.Unmarshal(w.body.Bytes(), &s) == nil && s != "" {
		return s
	}
	return unescape.Replace(strings.TrimSpace(w.body.String()))
}

// failure returns what the model reads of a failed call: `CODE: ` and what docs says of the error's
// code, else its message, with the JSON body on a line of its own when that holds more; without a
// code, the message when the body holds nothing else, or the body.
func (w *response) failure(docs map[string]string) string {
	var body map[string]any
	_ = json.Unmarshal(w.body.Bytes(), &body)
	code, _ := body["code"].(string)
	message, _ := body["message"].(string)
	// The JSON of an error with fields of its own names no code. Another status is the answer a
	// middleware gave in the error's place.
	if coded, ok := w.failed.(interface{ ErrCode() string }); ok && w.failed.HTTPStatus() == w.status {
		code, message = coded.ErrCode(), w.failed.Error()
	}
	if body["code"] == code {
		delete(body, "code")
	}
	if body["message"] == message {
		delete(body, "message")
	}
	says := cmp.Or(docs[code], message)
	switch {
	case says == "" || code == "" && len(body) > 0:
		return cmp.Or(w.text(), statusText(w.status))
	case code == "":
		return says
	case len(body) > 0:
		return code + ": " + says + "\n" + w.text()
	}
	return code + ": " + says
}

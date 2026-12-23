package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// run has the handler of m answer r, a request of in's, and returns the status of the answer and its
// text, that of a success as read makes it. The access line of in's request gets m and the status.
func (m member) run(in exchange, r *http.Request, read func(*response) string) (status int, text string) {
	ctx := r.Context()
	if m.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.timeout)
		defer cancel()
		r = r.WithContext(ctx)
	}
	w := &response{header: http.Header{}}
	// The answer of a handler that does not return.
	status, text = http.StatusInternalServerError, statusText(http.StatusInternalServerError)
	isolate(ctx, func() { status, text = m.answer(w, r, read) })
	in.w.AddAccessFields(append(w.access, log.String(m.kind, m.name), log.Int(m.kind+"_status", status))...)
	return status, text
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

// statusClientClosed is the status of a run whose client left before the handler answered, as
// [server.AccessLog] gives a request.
const statusClientClosed = 499

// answer returns the status and the text of what m answers r on w.
func (m member) answer(w *response, r *http.Request, read func(*response) string) (status int, text string) {
	m.handler.ServeHTTP(w, r)
	// A handler may have written nothing: past the deadline WriteError answers 504 for it, for a
	// client that left it writes nothing, and otherwise the status is net/http's 200.
	if err := r.Context().Err(); err != nil {
		server.WriteError(w, r, err)
		w.WriteHeader(statusClientClosed)
	}
	w.WriteHeader(http.StatusOK)
	if w.status >= 300 {
		return w.status, w.failure(m.errors)
	}
	return w.status, read(w)
}

// protocolError returns the error that answers a message whose member failed with status and text, or
// nil when it did not fail: only a tool's failure is a result.
func protocolError(status int, text string) error {
	switch {
	case status < 300:
		return nil
	case status < 500:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: text}
	}
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: text}
}

// statusText returns what a failure without a body says: its status text, in lower case as in
// craftgo's own answers, or the number of a status that has none.
func statusText(status int) string {
	return cmp.Or(strings.ToLower(http.StatusText(status)), strconv.Itoa(status))
}

// response is the writer of an answer that is read when it is whole: a member's, for the text of the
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
// and anything else as json does.
func (w *response) text() string {
	var s string
	if json.Unmarshal(w.body.Bytes(), &s) == nil && s != "" {
		return s
	}
	return w.json()
}

// json returns the body without the escapes of HTML.
func (w *response) json() string { return unescape.Replace(strings.TrimSpace(w.body.String())) }

// plain returns the body as text does, but an empty JSON string as the empty text it is.
func (w *response) plain() string {
	var s string
	if json.Unmarshal(w.body.Bytes(), &s) == nil {
		return s
	}
	return w.text()
}

// failure returns what a client is told of a failed run: `CODE: ` and what docs says of the error's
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

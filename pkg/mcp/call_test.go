package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// declared is an error as the generator writes one without fields.
type declared struct {
	code, message string
	status        int
}

func (e declared) Error() string   { return e.message }
func (e declared) ErrCode() string { return e.code }
func (e declared) HTTPStatus() int { return e.status }
func (e declared) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"code": e.code, "message": e.message})
}

var (
	slotTaken = declared{"SLOT_TAKEN", "Conflict", http.StatusConflict}
	locked    = declared{"LOCKED", "Forbidden", http.StatusForbidden}
)

// soldOut is an error as the generator writes one with fields: its JSON is theirs alone.
type soldOut struct{ fields any }

func (soldOut) Error() string                  { return "Conflict" }
func (soldOut) ErrCode() string                { return "SOLD_OUT" }
func (soldOut) HTTPStatus() int                { return http.StatusConflict }
func (e soldOut) MarshalJSON() ([]byte, error) { return json.Marshal(e.fields) }

// silentError is an error whose message panics.
type silentError struct{ declared }

func (silentError) Error() string { panic("no message") }

// noJSON is a value whose encoding panics.
type noJSON struct{}

func (noJSON) MarshalJSON() ([]byte, error) { panic("no JSON") }

// failing returns a handler that answers err, as a generated one does when the logic returns it.
func failing(err error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { server.WriteError(w, r, err) }
}

// answering returns a handler that writes status and body.
func answering(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// returning returns a handler that answers v, as a generated one does.
func returning(v any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { server.WriteResponse(w, r, http.StatusOK, v) }
}

// opaque hides every method of the writer but http.ResponseWriter's from h.
func opaque(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { h(struct{ http.ResponseWriter }{w}, r) }
}

// masking answers 404 in place of what h answers.
func masking(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { h(&maskingWriter{ResponseWriter: w}, r) }
}

type maskingWriter struct{ http.ResponseWriter }

func (w *maskingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *maskingWriter) WriteHeader(int)             { w.ResponseWriter.WriteHeader(http.StatusNotFound) }
func (w *maskingWriter) Write(p []byte) (int, error) {
	_, err := io.WriteString(w.ResponseWriter, `{"message":"not found"}`)
	return len(p), err
}

// What a handler writes is the text of the result, and its status whether the call failed.
func TestTextOfACall(t *testing.T) {
	docs := map[string]string{"SLOT_TAKEN": "The pickup is gone. Call list_slots again.", "SOLD_OUT": "Offer another size."}
	rows := []struct {
		name   string
		h      http.HandlerFunc
		failed bool
		text   string
		status int64
	}{
		{"an object", returning(map[string]any{"id": "7", "tags": []string{"a"}}), false, `{"id":"7","tags":["a"]}`, 200},
		{"characters of HTML", returning(map[string]string{"note": `<b> & "\u003c" \\u0026`}), false, `{"note":"<b> & \"\\u003c\" \\\\u0026"}`, 200},
		{"a string", returning(`<b> of "7"`), false, `<b> of "7"`, 200},
		{"an empty string", returning(""), false, `""`, 200},
		{"text", answering(200, "ready\n"), false, "ready", 200},
		{"text in quotes", answering(200, `"a" and "b"`), false, `"a" and "b"`, 200},
		{"no response type", answering(204, ""), false, "OK", 204},
		{"nothing written", func(http.ResponseWriter, *http.Request) {}, false, "OK", 200},
		{"early hints", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			returning(1)(w, r)
		}, false, `1`, 200},
		{"a second status", func(w http.ResponseWriter, r *http.Request) {
			answering(201, `{"id":"7"}`)(w, r)
			w.WriteHeader(http.StatusInternalServerError)
		}, false, `{"id":"7"}`, 201},
		{"a flush", func(w http.ResponseWriter, r *http.Request) {
			returning("ready")(w, r)
			w.(http.Flusher).Flush()
		}, false, "ready", 200},
		{"a status after a flush", func(w http.ResponseWriter, r *http.Request) {
			w.(http.Flusher).Flush()
			w.WriteHeader(http.StatusInternalServerError)
		}, false, "OK", 200},
		{"an error after the answer", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"id":"7"}`)
			server.WriteError(w, r, slotTaken)
		}, false, `{"id":"7"}`, 200},

		{"an error with a @doc", failing(slotTaken), true, "SLOT_TAKEN: The pickup is gone. Call list_slots again.", 409},
		{"one wrapped", failing(fmt.Errorf("slots at 10.0.0.7: %w", slotTaken)), true, "SLOT_TAKEN: The pickup is gone. Call list_slots again.", 409},
		{"one with fields", failing(soldOut{map[string][]string{"sizes": {"<S>", "M"}}}), true, "SOLD_OUT: Offer another size.\n" + `{"sizes":["<S>","M"]}`, 409},
		{"one with a message field", failing(soldOut{map[string]string{"message": "M is gone"}}), true, "SOLD_OUT: Offer another size.\n" + `{"message":"M is gone"}`, 409},
		{"one with a code field", failing(soldOut{map[string]string{"code": "M-404"}}), true, "SOLD_OUT: Offer another size.\n" + `{"code":"M-404"}`, 409},
		{"one whose fields are all absent", failing(soldOut{struct{}{}}), true, "SOLD_OUT: Offer another size.", 409},
		{"one behind a writer without Unwrap", opaque(failing(slotTaken)), true, "SLOT_TAKEN: The pickup is gone. Call list_slots again.", 409},
		{"one with fields behind it", opaque(failing(soldOut{map[string]int{"left": 0}})), true, `{"left":0}`, 409},
		{"one a middleware masks", masking(failing(slotTaken)), true, "not found", 404},
		{"an error without a @doc", failing(locked), true, "LOCKED: Forbidden", 403},
		{"a stub", failing(server.ErrNotImplemented), true, "not implemented", 501},
		{"an unknown error", failing(errors.New("dial tcp 10.0.0.7:5432: refused")), true, "internal server error", 500},
		{"a response without a JSON form", returning(make(chan int)), true, "internal server error", 500},
		{"a stub that calls t.FailNow", func(http.ResponseWriter, *http.Request) { runtime.Goexit() }, true, "internal server error", 500},
		{"an invalid argument", func(w http.ResponseWriter, r *http.Request) {
			server.WriteValidationError(w, r, errors.New("limit: must be <= 50"))
		}, true, "limit: must be <= 50", 400},
		{"a middleware's message", answering(401, `{"message":"sign in first"}`), true, "sign in first", 401},
		{"its code and message", answering(401, `{"code":"NO_LOGIN","message":"sign in first"}`), true, "NO_LOGIN: sign in first", 401},
		{"more beside them", answering(429, `{"code":"SLOW_DOWN","message":"wait","after":30}`), true, "SLOW_DOWN: wait\n" + `{"code":"SLOW_DOWN","message":"wait","after":30}`, 429},
		{"more beside a message", answering(429, `{"message":"wait","after":30}`), true, `{"message":"wait","after":30}`, 429},
		{"a code alone", answering(429, `{"code":"SLOW_DOWN"}`), true, `{"code":"SLOW_DOWN"}`, 429},
		{"text", answering(403, "staff only\n"), true, "staff only", 403},
		{"a status", answering(403, ""), true, "forbidden", 403},
		{"a status without a name", answering(599, ""), true, "599", 599},
		{"a redirect", answering(302, ""), true, "found", 302},
	}
	logs := observeLogs(t)
	tools := make([]Tool, len(rows))
	for i, row := range rows {
		tools[i] = tool(fmt.Sprintf("tool_%d", i), row.h)
		tools[i].Errors = docs
	}
	url, stop := serve(t, server.New(nil).Use(server.AccessLog(log.Follow())), tools...)
	cs := dial(t, url)
	for i, row := range rows {
		if failed, text := callTool(t, cs, tools[i].Name, nil); failed != row.failed || text != row.text {
			t.Errorf("%s: failed %v, %q; want %v, %q", row.name, failed, text, row.failed, row.text)
		}
	}
	stop()
	statuses := map[any]any{}
	for _, e := range logs.FilterMessage("http access").All() {
		f := e.ContextMap()
		statuses[f["tool"]] = f["tool_status"]
	}
	for i, row := range rows {
		if got := statuses[tools[i].Name]; got != row.status {
			t.Errorf("%s: tool_status %v, want %d", row.name, got, row.status)
		}
	}
}

// A panic under a tool, wherever and with whatever it comes, fails that call, is logged once with
// its stack and the request's trace id, and leaves the process and the block as they were.
func TestPanicsFailTheCall(t *testing.T) {
	boom := func(v any) http.HandlerFunc { return func(http.ResponseWriter, *http.Request) { panic(v) } }
	after := func(h, then http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r); then(w, r) }
	}
	rows := map[string]struct {
		h     http.HandlerFunc
		value string
	}{
		"before_a_write":         {boom("boom"), "boom"},
		"after_a_write":          {after(answering(200, `{"half":`), boom("boom")), "boom"},
		"abort":                  {boom(http.ErrAbortHandler), "net/http: abort Handler"},
		"abort_after_a_write":    {after(answering(200, `{"half":`), boom(http.ErrAbortHandler)), "net/http: abort Handler"},
		"after_an_error":         {after(failing(slotTaken), boom(errors.New("boom"))), "boom"},
		"in_an_errors_message":   {failing(silentError{slotTaken}), "no message"},
		"on_a_status_too_low":    {failing(declared{status: 99}), "invalid WriteHeader code 99"},
		"on_a_status_too_high":   {failing(declared{status: 1000}), "invalid WriteHeader code 1000"},
		"that_panics_the_logger": {boom(noJSON{}), "no JSON"},
	}
	tools := []Tool{tool("echo", echo)}
	for name, row := range rows {
		tools = append(tools, tool(name, row.h))
	}
	logs := observeLogs(t)
	span := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}})
	url, _ := serve(t, server.New(nil).Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(trace.ContextWithSpanContext(r.Context(), span)))
		})
	}), tools...)
	cs := dial(t, url)
	for name, row := range rows {
		logs.TakeAll()
		if failed, text := callTool(t, cs, name, nil); !failed || text != "internal server error" {
			t.Errorf("%s: failed %v, %q", name, failed, text)
		}
		lines := logs.TakeAll()
		if len(lines) != 1 || lines[0].Message != "panic recovered" {
			t.Errorf("%s: logged %v, want the panic once", name, lines)
			continue
		}
		if f := lines[0].ContextMap(); fmt.Sprint(f["panic"]) != row.value || f["trace_id"] != span.TraceID().String() || !strings.Contains(fmt.Sprint(f["stack"]), "call_test.go") {
			t.Errorf("%s: logged %v, want panic %q with its stack and trace id", name, f, row.value)
		}
		if failed, text := callTool(t, cs, "echo", map[string]int{"n": 1}); failed || text != `{"n":1}` {
			t.Errorf("the call after %s: failed %v, %q", name, failed, text)
		}
	}
}

// brokenLogger panics on every error it is to log.
type brokenLogger struct{ log.Logger }

func (l brokenLogger) WithContext(context.Context) log.Logger { return l }
func (brokenLogger) Error(string, ...log.Field)               { panic("no disk") }

// A panic under a tool fails the call and nothing more, though the logger panics too.
func TestPanicTheLoggerCannotTake(t *testing.T) {
	observeLogs(t)
	log.SetDefault(brokenLogger{log.Default()})
	url, _ := serve(t, server.New(nil), tool("boom", func(http.ResponseWriter, *http.Request) { panic("boom") }))
	if failed, text := callTool(t, dial(t, url), "boom", nil); !failed || text != "internal server error" {
		t.Errorf("failed %v, %q", failed, text)
	}
}

// A tool gets the block's request, with its path values, headers and context, and the arguments for
// a JSON body: what the headers say of the message's own body and answer does not hold for it.
func TestToolGetsTheBlocksRequest(t *testing.T) {
	type userKey struct{}
	var got *http.Request
	var body string
	probe := tool("probe", func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
	})
	srv := server.New(nil)
	srv.Handle("POST /{shop}/mcp", Handler(srv, Info{Name: "desk", Version: "1"}, probe), func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, "u1")))
		})
	})
	for _, version := range versions {
		for name, tc := range map[string]struct {
			args any
			want string
		}{
			"an object": {map[string]any{"a": 1}, `{"a":1}`},
			"none":      {nil, `{}`},
			"null":      {json.RawMessage("null"), `{}`},
		} {
			r := call(t.Context(), "http://x/north/mcp", version, "probe", tc.args)
			for header, value := range map[string]string{
				"Authorization": "Bearer t", "Content-Type": "application/json; charset=utf-8", "Content-Length": "999", "Content-Encoding": "identity", "Accept-Encoding": "gzip",
			} {
				r.Header.Set(header, value)
			}
			got = nil
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, r)
			if got == nil {
				t.Fatalf("%s, %s: the tool did not run: %d %s", version, name, rec.Code, rec.Body)
			}
			if body != tc.want || got.ContentLength != int64(len(tc.want)) {
				t.Errorf("%s, %s: body %q of length %d, want %q", version, name, body, got.ContentLength, tc.want)
			}
			if got.Method != http.MethodPost || got.URL.Path != "/north/mcp" || got.PathValue("shop") != "north" || got.Context().Value(userKey{}) != "u1" {
				t.Errorf("%s, %s: %s %s, shop %q, user %v", version, name, got.Method, got.URL, got.PathValue("shop"), got.Context().Value(userKey{}))
			}
			if r.Header.Get("Accept-Encoding") != "gzip" {
				t.Errorf("%s, %s: the block's own request has lost its headers: %v", version, name, r.Header)
			}
			if h := got.Header; h.Get("Authorization") != "Bearer t" || h.Get("Content-Type") != "application/json" || h["Content-Length"] != nil || h["Content-Encoding"] != nil || h["Accept-Encoding"] != nil {
				t.Errorf("%s, %s: headers %v", version, name, h)
			}
		}
	}
}

// Arguments that are no object, or that name what the schema does not, are refused before the tool
// runs, as any invalid argument is.
func TestInvalidArgumentsDoNotReachTheTool(t *testing.T) {
	observeLogs(t)
	server.SetDefaultValidationFailed(func(w http.ResponseWriter, r *http.Request, err error) {
		if err.Error() == "boom: unknown field" {
			panic(err)
		}
		answering(http.StatusUnprocessableEntity, "invalid: "+err.Error())(w, r)
	})
	t.Cleanup(func() { server.SetDefaultValidationFailed(nil) })
	strict := tool("strict", func(http.ResponseWriter, *http.Request) { t.Error("the tool ran") })
	strict.InputSchema = `{"type":"object","properties":{"id":{"type":"string"}},"additionalProperties":false}`
	url, _ := serve(t, server.New(nil), strict)
	cs := dial(t, url)
	for args, want := range map[string]string{
		`[1]`:                 "invalid: arguments: expected object",
		`{"id":"7","ID":"8"}`: "invalid: ID: unknown field",
		`{"boom":1}`:          "internal server error",
	} {
		if failed, text := callTool(t, cs, "strict", json.RawMessage(args)); !failed || text != want {
			t.Errorf("%s: failed %v, %q, want %q", args, failed, text, want)
		}
	}
}

// The middlewares of a tool run around each call, outermost first, one with invalid arguments
// included, and the tool gets the arguments as they leave them.
func TestMiddlewaresOfATool(t *testing.T) {
	var ran []string
	// step runs before the rest and leaves it what change makes of the body: nil for no body at all.
	step := func(name string, change func(string) io.Reader) server.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ran = append(ran, name)
				b, _ := io.ReadAll(r.Body)
				r.Body = nil
				if left := change(string(b)); left != nil {
					r.Body = io.NopCloser(left)
				}
				next.ServeHTTP(w, r)
			})
		}
	}
	keep := func(body string) io.Reader { return strings.NewReader(body) }
	got := func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil {
			_, _ = io.WriteString(w, "got no body")
			return
		}
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write(append([]byte("got "), b...))
	}
	for name, tc := range map[string]struct {
		args  string
		inner func(string) io.Reader
		want  string
	}{
		"valid":       {`{"id":"7"}`, keep, `got {"id":"7"}`},
		"unknown":     {`{"ID":"7"}`, keep, "ID: unknown field"},
		"no object":   {`[1]`, keep, "arguments: expected object"},
		"put right":   {`{"ID":"7"}`, func(s string) io.Reader { return keep(strings.ToLower(s)) }, `got {"id":"7"}`},
		"made wrong":  {`{"id":"7"}`, func(s string) io.Reader { return keep(strings.ToUpper(s)) }, "ID: unknown field"},
		"indented":    {`{"id":"7"}`, func(s string) io.Reader { return keep("\r\n\t " + s) }, `got {"id":"7"}`},
		"read to end": {`{"id":"7"}`, func(string) io.Reader { return keep("") }, "got"},
		"taken away":  {`{"id":"7"}`, func(string) io.Reader { return nil }, "got no body"},
		"cut off": {`{"id":"7"}`, func(s string) io.Reader {
			return io.MultiReader(keep(s), iotest.ErrReader(&http.MaxBytesError{Limit: 1}))
		}, "request entity too large"},
	} {
		ran = nil
		held := tool("held", got)
		held.InputSchema = `{"type":"object","properties":{"id":{"type":"string"}},"additionalProperties":false}`
		held.Middlewares = server.NewChain(step("outer", keep), step("inner", tc.inner))
		url, _ := serve(t, server.New(nil), held)
		if _, text := callTool(t, dial(t, url), "held", json.RawMessage(tc.args)); text != tc.want || !slices.Equal(ran, []string{"outer", "inner"}) {
			t.Errorf("%s: %q after %v, want %q after outer and inner", name, text, ran, tc.want)
		}
	}
}

// A call has the tool's own deadline, else the server's default, and says when it has passed; the
// route is held to the longest of them, and to none without a default.
func TestDeadlines(t *testing.T) {
	const short, long = 30 * time.Millisecond, time.Hour
	// waits answers with the context's error, as logic that watches it does; late with what it has.
	waits := func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		server.WriteError(w, r, r.Context().Err())
	}
	late := func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		returning("late")(w, r)
	}
	silent := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	// left answers whether the call has a deadline, and, past the default, that it still runs.
	left := func(w http.ResponseWriter, r *http.Request) {
		at, bound := r.Context().Deadline()
		select {
		case <-time.After(3 * short):
			returning(fmt.Sprintf("runs, bound %v, for more than a minute %v", bound, time.Until(at) > time.Minute))(w, r)
		case <-r.Context().Done():
			server.WriteError(w, r, r.Context().Err())
		}
	}
	for name, tc := range map[string]struct {
		byDefault, own time.Duration
		h              http.HandlerFunc
		others         time.Duration // the timeout of the tools before and after it
		failed         bool
		text           string
	}{
		"none":                                  {0, 0, left, 0, false, "runs, bound false, for more than a minute false"},
		"none, beside a tool with one":          {0, 0, left, short, false, "runs, bound false, for more than a minute false"},
		"its own alone":                         {0, short, waits, 0, true, "gateway timeout"},
		"the default":                           {short, 0, waits, 0, true, "gateway timeout"},
		"the default, beside a longer one":      {short, 0, waits, long, true, "gateway timeout"},
		"its own, shorter than the default":     {long, short, waits, 0, true, "gateway timeout"},
		"its own, longer than the default":      {short, long, left, 2 * short, false, "runs, bound true, for more than a minute true"},
		"a tool that answers late all the same": {short, 0, late, 0, false, "late"},
		"one that stops without an answer":      {short, 0, silent, 0, true, "gateway timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			logs := observeLogs(t)
			srv := server.New(nil)
			srv.SetDefaultHandlerTimeout(tc.byDefault)
			before, timed, after := tool("before", echo), tool("timed", tc.h), tool("after", echo)
			before.Timeout, timed.Timeout, after.Timeout = tc.others, tc.own, tc.others
			url, _ := serve(t, srv, before, timed, after)
			for _, version := range versions {
				if failed, text := sendCall(t, call(t.Context(), url, version, "timed", nil)); failed != tc.failed || text != tc.text {
					t.Errorf("%s: failed %v, %q; want %v, %q", version, failed, text, tc.failed, tc.text)
				}
			}
			if logs.Len() != 0 {
				t.Errorf("logged %v", logs.All())
			}
		})
	}
}

// A client that leaves cancels its call, before the default timeout has passed and after it, in
// every version, and the call is logged as a request it leaves is.
func TestClientThatLeavesCancelsTheCall(t *testing.T) {
	const short = 30 * time.Millisecond
	for _, version := range versions {
		for name, byDefault := range map[string]time.Duration{"without a default": 0, "before the default": time.Hour, "after the default": short} {
			t.Run(version+"/"+name, func(t *testing.T) {
				logs := observeLogs(t)
				started, ended := make(chan struct{}), make(chan error, 1)
				waits := tool("waits", func(w http.ResponseWriter, r *http.Request) {
					if byDefault == short {
						time.Sleep(3 * short)
					}
					close(started)
					<-r.Context().Done()
					ended <- r.Context().Err()
					server.WriteError(w, r, r.Context().Err())
				})
				waits.Timeout = 2 * time.Hour
				srv := server.New(nil).Use(server.AccessLog(log.Follow()))
				srv.SetDefaultHandlerTimeout(byDefault)
				url, stop := serve(t, srv, waits)
				ctx, leave := context.WithCancel(t.Context())
				gone := make(chan error, 1)
				go func() {
					res, err := http.DefaultClient.Do(call(ctx, url, version, "waits", nil))
					if err == nil {
						_ = res.Body.Close()
					}
					gone <- err
				}()
				receive(t, started, "the call")
				leave()
				if err := receive(t, ended, "the end of the call"); !errors.Is(err, context.Canceled) {
					t.Errorf("the call's context ended with %v, want it canceled", err)
				}
				if err := receive(t, gone, "the client"); !errors.Is(err, context.Canceled) {
					t.Errorf("the client was answered: %v", err)
				}
				stop()
				lines := logs.All()
				if len(lines) != 1 || lines[0].ContextMap()["status"] != int64(499) || lines[0].ContextMap()["tool_status"] != int64(499) {
					t.Errorf("logged %v, want an access line with status and tool_status 499", lines)
				}
			})
		}
	}
}

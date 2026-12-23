package mcp

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// A client is told the block and its tools with every hint, an unset one as the case to be careful
// with. A hidden tool is in no list, whatever the version, and answers calls.
func TestListTellsTheToolsAndTheirHints(t *testing.T) {
	bare, read, add, put, closed, hidden := tool("bare", echo), tool("read", echo), tool("add", echo), tool("put", echo), tool("closed", echo), tool("hidden", echo)
	bare.Title, bare.Description, bare.InputSchema = "Bare", "Takes <a> & b.", `{"type":"object","properties":{"a":{"type":"string"}}}`
	read.ReadOnly, add.Additive, put.Idempotent, closed.ClosedWorld, hidden.Hidden = true, true, true, true, true
	url, _ := serve(t, server.New(nil), bare, read, add, put, closed, hidden)
	cs := dial(t, url)

	block := cs.InitializeResult()
	if block.ServerInfo.Name != "desk" || block.ServerInfo.Version != "1.2.0" || block.Instructions != "Orders of the signed-in customer." {
		t.Errorf("block %+v with instructions %q", block.ServerInfo, block.Instructions)
	}
	if c := block.Capabilities.Tools; c == nil || c.ListChanged {
		t.Errorf("tools capability %+v, want one without listChanged", c)
	}
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if list.CacheScope != "private" {
		t.Errorf("the list may be cached as %q, want private", list.CacheScope)
	}
	got := map[string]string{}
	for _, l := range list.Tools {
		a := l.Annotations
		got[l.Name] = fmt.Sprintf("read-only %v, destructive %v, idempotent %v, open %v", a.ReadOnlyHint, *a.DestructiveHint, a.IdempotentHint, *a.OpenWorldHint)
		if l.Name == "bare" {
			schema := map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "string"}}}
			if l.Title != "Bare" || a.Title != "Bare" || l.Description != "Takes <a> & b." || !reflect.DeepEqual(l.InputSchema, schema) {
				t.Errorf("listed as %+v, annotations %+v", l, a)
			}
		}
	}
	want := map[string]string{
		"bare":   "read-only false, destructive true, idempotent false, open true",
		"read":   "read-only true, destructive false, idempotent false, open true",
		"add":    "read-only false, destructive false, idempotent false, open true",
		"put":    "read-only false, destructive true, idempotent true, open true",
		"closed": "read-only false, destructive true, idempotent false, open false",
	}
	if !maps.Equal(got, want) {
		t.Errorf("tools %v, want %v", got, want)
	}
	for _, version := range versions {
		_, body := send(t, message(t.Context(), url, version, "tools/list", "1", nil))
		if !strings.Contains(body, `"name":"bare"`) || strings.Contains(body, "hidden") {
			t.Errorf("%s: the list is %s, want bare in it and hidden not", version, body)
		}
	}
	if failed, text := callTool(t, cs, "hidden", map[string]any{"a": 1}); failed || text != `{"a":1}` {
		t.Errorf("the hidden tool answers %v %q", failed, text)
	}
}

// A tool no client can call stops the boot.
func TestHandlerPanicsOnAnUnusableTool(t *testing.T) {
	ok := tool("ok", echo)
	named := func(name string) Tool { return tool(name, echo) }
	typed := func(schema string) Tool { return Tool{Name: "typed", InputSchema: schema, Handler: ok.Handler} }
	for name, tc := range map[string]struct {
		tools []Tool
		want  string
	}{
		"two of one name":   {[]Tool{ok, ok}, "mcp: two tools are named ok"},
		"a space in a name": {[]Tool{named("find order")}, "mcp: a tool cannot be named find order"},
		"no name":           {[]Tool{named("")}, "mcp: a tool cannot be named "},
		"too long a name":   {[]Tool{named(strings.Repeat("a", 129))}, "mcp: a tool cannot be named aaa"},
		"no handler":        {[]Tool{{Name: "bare", InputSchema: ok.InputSchema}}, "mcp: tool bare has no handler"},
		"no schema":         {[]Tool{typed("")}, "mcp: input schema of tool typed: unexpected end of JSON input"},
		"a schema of text":  {[]Tool{typed(`{"type":"string"}`)}, `AddTool "typed": input schema must have type "object"`},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if got := fmt.Sprint(recover()); !strings.HasPrefix(got, tc.want) {
					t.Errorf("panic %q, want %q", got, tc.want)
				}
			}()
			Handler(server.New(nil), Info{Name: "desk", Version: "1"}, members(tc.tools)...)
		})
	}
	Handler(server.New(nil), Info{Name: "desk", Version: "1"}, ok, named(strings.Repeat("a", 128)), named("A.b-c_9"))
}

// A browser page reaches a block when CORS allows its origin, by craftgo's middleware or by one that
// names the same origin to every page, or when it is the server's own; a client that sends no Origin
// always does, through a proxy on the same machine too. A page that rebound its name to a loopback
// address gives itself away by that name.
func TestOrigins(t *testing.T) {
	loop, public := net.IPv4(127, 0, 0, 1), net.IPv4(10, 0, 0, 7)
	for name, tc := range map[string]struct {
		local              net.IP
		host, origin, site string // site is Sec-Fetch-Site, which an old browser does not send
		named              string // the Access-Control-Allow-Origin of every answer
		cors, allowed      bool
	}{
		"an AI client":                        {local: loop, host: "localhost:8080", allowed: true},
		"one through a proxy on this machine": {local: loop, host: "api.shop.example", allowed: true},
		"a page of another site":              {local: public, host: "api.shop.example", origin: "https://evil.example", site: "cross-site"},
		"one in an old browser":               {local: public, host: "api.shop.example", origin: "https://evil.example"},
		"a sandboxed page":                    {local: public, host: "api.shop.example", origin: "null", site: "cross-site"},
		"a page of the server":                {local: public, host: "api.shop.example", origin: "https://api.shop.example", site: "same-origin", allowed: true},
		"one on localhost":                    {local: loop, host: "localhost:8080", origin: "http://localhost:8080", site: "same-origin", allowed: true},
		"one on 127.0.0.1":                    {local: loop, host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080", site: "same-origin", allowed: true},
		"one on ::1":                          {local: net.IPv6loopback, host: "[::1]", origin: "http://[::1]", site: "same-origin", allowed: true},
		"one on no listener":                  {host: "api.shop.example", origin: "https://api.shop.example", site: "same-origin", allowed: true},
		"a rebound page":                      {local: loop, host: "evil.example:8080", origin: "http://evil.example:8080", site: "same-origin"},
		"a rebound page in an old browser":    {local: net.IPv6loopback, host: "evil.example:8080", origin: "http://evil.example:8080"},
		"a page CORS allows":                  {local: public, host: "api.shop.example", origin: "https://app.example", site: "cross-site", cors: true, allowed: true},
		"one through a proxy":                 {local: loop, host: "api.shop.example", origin: "https://app.example", site: "cross-site", cors: true, allowed: true},
		"a page CORS does not allow":          {local: public, host: "api.shop.example", origin: "https://evil.example", site: "cross-site", cors: true},
		"a page every answer names":           {local: public, host: "api.shop.example", origin: "https://app.example", site: "cross-site", named: "https://app.example", allowed: true},
		"a page of any origin":                {local: public, host: "api.shop.example", origin: "https://evil.example", site: "cross-site", named: "*", allowed: true},
		"a page beside the one named":         {local: public, host: "api.shop.example", origin: "https://evil.example", site: "cross-site", named: "https://app.example"},
		"a rebound page beside it":            {local: loop, host: "evil.example:8080", origin: "http://evil.example:8080", site: "same-origin", named: "https://app.example"},
		"a page that tells no origin":         {local: public, host: "api.shop.example", site: "cross-site"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := server.New(nil)
			if tc.cors {
				srv.SetCORS(server.CORSStrict("https://app.example"))
			}
			srv.Handle("POST /mcp/desk", Handler(srv, Info{Name: "desk", Version: "1"}, tool("echo", echo)), func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.named != "" {
						w.Header().Set("Access-Control-Allow-Origin", tc.named)
					}
					next.ServeHTTP(w, r)
				})
			})
			ctx := t.Context()
			if tc.local != nil {
				ctx = context.WithValue(ctx, http.LocalAddrContextKey, net.Addr(&net.TCPAddr{IP: tc.local, Port: 8080}))
			}
			r := call(ctx, "http://x/mcp/desk", "2025-11-25", "echo", nil)
			r.Host = tc.host
			for header, value := range map[string]string{"Origin": tc.origin, "Sec-Fetch-Site": tc.site} {
				if value != "" {
					r.Header.Set(header, value)
				}
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, r)
			body := strings.TrimSpace(rec.Body.String())
			if tc.allowed && (rec.Code != http.StatusOK || !strings.Contains(body, `"result"`)) {
				t.Errorf("answered %d %s, want the call's result", rec.Code, body)
			}
			if !tc.allowed && (rec.Code != http.StatusForbidden || body != `{"message":"cross-origin request"}`) {
				t.Errorf("answered %d %s, want the JSON 403", rec.Code, body)
			}
		})
	}
}

// A batch is refused whole in every version, so the block's middlewares see each call.
func TestBatchIsRefused(t *testing.T) {
	var calls atomic.Int32
	url, _ := serve(t, server.New(nil), tool("count", func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	const one = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"count"}}`
	for _, version := range append([]string{""}, versions...) {
		for _, batch := range []string{"[" + one + "," + strings.Replace(one, `"id":1`, `"id":2`, 1) + "]", " \r\n\t[" + one + "]", "[]"} {
			r := raw(t.Context(), url, batch)
			if version != "" {
				r.Header.Set("Mcp-Protocol-Version", version)
			}
			res, body := send(t, r)
			if res.StatusCode != http.StatusBadRequest || body != `{"message":"batch requests are not supported"}`+"\n" {
				t.Errorf("%s %q: answered %d %q, want the JSON 400", version, batch, res.StatusCode, body)
			}
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the tool ran %d times", n)
	}
}

// The cap of a block is the route's, with a length declared or not: past it the answer is a route's,
// and below it the SDK has none of its own.
func TestBodyCap(t *testing.T) {
	for _, tc := range []struct {
		limit   int64
		size    int
		allowed bool
	}{{512, 100, true}, {512, 600, false}, {server.DefaultMaxBodySize, 5 << 20, true}} {
		for _, declared := range []bool{true, false} {
			srv := server.New(nil)
			srv.SetDefaultMaxBodySize(tc.limit)
			url, _ := serve(t, srv, tool("echo", echo))
			r := call(t.Context(), url, "2025-11-25", "echo", map[string]any{"a": strings.Repeat("a", tc.size)})
			if !declared {
				r.Body, r.ContentLength = io.NopCloser(r.Body), -1
			}
			res, body := send(t, r)
			if tc.allowed && !strings.Contains(body, `"result"`) {
				t.Errorf("%d bytes below the cap, declared %v: answered %d %.200s", tc.size, declared, res.StatusCode, body)
			}
			if !tc.allowed && (res.StatusCode != http.StatusRequestEntityTooLarge || body != `{"message":"request entity too large"}`+"\n") {
				t.Errorf("%d bytes past the cap, declared %v: answered %d %q, want the JSON 413", tc.size, declared, res.StatusCode, body)
			}
		}
	}
}

// A body the connection fails to deliver is answered as on a route, under a cap or without one, and
// without the socket's addresses.
func TestBodyCutOffByTheReadTimeout(t *testing.T) {
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 7), Port: 8080}
	for _, limit := range []int64{server.DefaultMaxBodySize, 0} {
		logs := observeLogs(t)
		srv := server.New(nil)
		srv.SetDefaultMaxBodySize(limit)
		srv.Handle("POST /mcp/desk", Handler(srv, Info{Name: "desk", Version: "1"}, tool("echo", echo)))
		r := raw(t.Context(), "http://x/mcp/desk", "")
		r.Body = io.NopCloser(io.MultiReader(strings.NewReader(`{"jsonrpc":`), iotest.ErrReader(&net.OpError{Op: "read", Net: "tcp", Source: addr, Addr: addr, Err: os.ErrDeadlineExceeded})))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		if rec.Code != http.StatusRequestTimeout || rec.Body.String() != `{"message":"request timeout"}`+"\n" {
			t.Errorf("cap %d: answered %d %q, want the JSON 408", limit, rec.Code, rec.Body)
		}
		if logs.FilterMessage("request body read failed").Len() != 1 {
			t.Errorf("cap %d: logged %v, want the failed read", limit, logs.All())
		}
	}
}

// A tools/call without an id is refused and never runs, during its request or after; a notification
// is accepted.
func TestMessagesWithoutAnID(t *testing.T) {
	observeLogs(t)
	var calls atomic.Int32
	url, stop := serve(t, server.New(nil).Use(server.AccessLog(log.Follow())), tool("count", func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	for _, version := range versions {
		for _, id := range []string{"", "null"} {
			res, body := send(t, message(t.Context(), url, version, "tools/call", id, map[string]any{"name": "count"}))
			if res.StatusCode != http.StatusBadRequest || strings.Contains(body, `"result"`) {
				t.Errorf("%s, id %q: answered %d %s, want 400", version, id, res.StatusCode, body)
			}
		}
		for range 50 {
			res, body := send(t, message(t.Context(), url, version, "notifications/initialized", "", nil))
			if res.StatusCode != http.StatusAccepted || body != "" {
				t.Fatalf("%s: a notification is answered %d %q, want 202", version, res.StatusCode, body)
			}
		}
	}
	stop()
	if n := calls.Load(); n != 0 {
		t.Errorf("the tool ran %d times", n)
	}
}

// The access line of a message names its method, the tool that ran, with its status and the fields it
// adds, and the code of a protocol error. Of what a client makes up, only the start of a method gets
// there.
func TestAccessLineOfAMessage(t *testing.T) {
	long := strings.Repeat("n", 1<<16)
	taken := tool("taken", func(w http.ResponseWriter, r *http.Request) { server.WriteError(w, r, slotTaken) })
	signed := tool("signed", func(w http.ResponseWriter, r *http.Request) {
		server.AddAccessFields(w, log.String("user", "u1"))
		echo(w, r)
	})
	type two [2]int64 // before 2026-07-28, and from then on
	for name, tc := range map[string]struct {
		method, id string
		params     map[string]any
		want       map[string]any // the fields beside mcp_method and those every line has
		status     two
		code       two // mcp_error, 0 for none
	}{
		"a call":                      {"tools/call", "1", map[string]any{"name": "echo"}, map[string]any{"tool": "echo", "tool_status": int64(200)}, two{200, 200}, two{}},
		"a failed call":               {"tools/call", "1", map[string]any{"name": "taken"}, map[string]any{"tool": "taken", "tool_status": int64(409)}, two{200, 200}, two{}},
		"a call that adds a field":    {"tools/call", "1", map[string]any{"name": "signed"}, map[string]any{"tool": "signed", "tool_status": int64(200), "user": "u1"}, two{200, 200}, two{}},
		"a list":                      {"tools/list", "1", nil, nil, two{200, 200}, two{}},
		"a list from nowhere":         {"tools/list", "1", map[string]any{"cursor": "nowhere"}, nil, two{200, 400}, two{-32602, -32602}},
		"a list from a number":        {"tools/list", "1", map[string]any{"cursor": 7}, nil, two{200, 400}, two{-32602, -32602}},
		"an unknown tool":             {"tools/call", "1", map[string]any{"name": long}, nil, two{200, 400}, two{-32602, -32602}},
		"an unknown method":           {long, "1", nil, nil, two{400, 404}, two{0, -32601}},
		"a method of 2026-07-28":      {"server/discover", "1", nil, nil, two{200, 200}, two{-32601, 0}},
		"a subscription":              {"subscriptions/listen", "1", map[string]any{"notifications": struct{}{}}, nil, two{200, 200}, two{}},
		"a subscription to no change": {"subscriptions/listen", "1", nil, nil, two{200, 400}, two{-32602, -32602}},
		"a notification":              {"notifications/initialized", "", nil, nil, two{202, 202}, two{}},
		"a call without an id":        {"tools/call", "", map[string]any{"name": "echo"}, nil, two{400, 400}, two{}},
	} {
		for _, version := range versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				logs := observeLogs(t)
				srv := server.New(nil).Use(server.AccessLog(log.Follow()))
				srv.Handle("POST /mcp/desk", Handler(srv, Info{Name: "desk", Version: "1"}, tool("echo", echo), taken, signed))
				srv.Handler().ServeHTTP(httptest.NewRecorder(), message(t.Context(), "http://x/mcp/desk", version, tc.method, tc.id, maps.Clone(tc.params)))
				if logs.Len() != 1 {
					t.Fatalf("%d log lines, want the access line alone: %v", logs.Len(), logs.All())
				}
				got := logs.All()[0].ContextMap()
				status, code := tc.status[0], tc.code[0]
				if version == v2026 {
					status, code = tc.status[1], tc.code[1]
				}
				if got["method"] != "POST" || got["path"] != "/mcp/desk" || got["status"] != status {
					t.Errorf("%v %v answered %v, want %d", got["method"], got["path"], got["status"], status)
				}
				for _, every := range []string{"method", "path", "status", "latency"} {
					delete(got, every)
				}
				want := map[string]any{"mcp_method": tc.method[:min(len(tc.method), 64)]}
				maps.Copy(want, tc.want)
				if code != 0 {
					want["mcp_error"] = code
				}
				if !maps.Equal(got, want) {
					t.Errorf("fields %.200v, want %v", got, want)
				}
			})
		}
	}
}

// A subscription ends at once, as the list never changes, and one that is refused does too: neither
// leaves anything of the SDK's running.
func TestSubscriptionEndsAtOnce(t *testing.T) {
	url, stop := serve(t, server.New(nil), tool("echo", echo))
	for _, version := range versions {
		for want, params := range map[string]map[string]any{`"result"`: {"notifications": map[string]any{"toolsListChanged": true}}, `"error"`: nil} {
			if res, body := send(t, message(t.Context(), url, version, "subscriptions/listen", "1", params)); !strings.Contains(body, want) {
				t.Errorf("%s: answered %d %s, want its %s", version, res.StatusCode, body, want)
			}
		}
	}
	stop()
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		if !bytes.Contains(stacks, []byte("/go-sdk/")) {
			return
		}
		if time.Since(start) > guard {
			t.Fatalf("still running after %s:\n%s", guard, stacks)
		}
	}
}

// brittleWriter panics on the head of an answer, or on its body.
type brittleWriter struct {
	http.ResponseWriter
	head bool
}

func (w brittleWriter) WriteHeader(int) {
	if w.head {
		panic("boom")
	}
}

func (w brittleWriter) Write([]byte) (int, error) { panic("boom") }

// A writer that a middleware puts around the block panics on the goroutine of the request, whose
// panics the server recovers, and not on one of the SDK's.
func TestPanicOfTheBlocksWriter(t *testing.T) {
	h := Handler(server.New(nil), Info{Name: "desk", Version: "1"}, tool("echo", echo))
	for _, version := range versions {
		for _, head := range []bool{true, false} {
			func() {
				defer func() {
					if got := recover(); got != "boom" {
						t.Errorf("%s, on the head %v: panic %v, want the writer's", version, head, got)
					}
				}()
				h.ServeHTTP(brittleWriter{httptest.NewRecorder(), head}, call(t.Context(), "http://x/mcp/desk", version, "echo", nil))
			}()
		}
	}
}

// Compress encodes the answer of a block and leaves alone the text of a tool it wraps.
func TestCompress(t *testing.T) {
	big := func(w http.ResponseWriter, r *http.Request) {
		server.WriteResponse(w, r, http.StatusOK, map[string]string{"text": strings.Repeat("craftgo ", 1024)})
	}
	wrapped := tool("wrapped", nil)
	wrapped.Handler = server.NewChain(server.Compress()).Then(http.HandlerFunc(big))
	url, _ := serve(t, server.New(nil).Use(server.Compress()), tool("big", big), wrapped)
	for _, name := range []string{"big", "wrapped"} {
		r := call(t.Context(), url, "2025-11-25", name, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		res, body := send(t, r)
		zr, err := gzip.NewReader(strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s: Content-Encoding %q: %v", name, res.Header.Get("Content-Encoding"), err)
		}
		plain, err := io.ReadAll(zr)
		if err != nil || res.Header.Get("Content-Encoding") != "gzip" || !strings.Contains(string(plain), `{\"text\":\"craftgo craftgo`) {
			t.Errorf("%s: Content-Encoding %q, %.120q, %v", name, res.Header.Get("Content-Encoding"), plain, err)
		}
	}
}

// Calls of one client run side by side, each to its own answer.
func TestParallelCalls(t *testing.T) {
	const n = 200
	var running atomic.Int32
	all := make(chan struct{})
	url, _ := serve(t, server.New(nil), tool("echo", func(w http.ResponseWriter, r *http.Request) {
		if running.Add(1) == n {
			close(all)
		}
		select {
		case <-all:
			echo(w, r)
		case <-r.Context().Done():
		}
	}))
	cs := dial(t, url)
	ctx, cancel := context.WithTimeout(t.Context(), guard)
	defer cancel()
	var calls sync.WaitGroup
	for i := range n {
		calls.Go(func() {
			res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "echo", Arguments: map[string]int{"n": i}})
			if err != nil {
				t.Errorf("call %d: %v", i, err)
				return
			}
			if failed, text := resultOf(t, res); failed || text != fmt.Sprintf(`{"n":%d}`, i) {
				t.Errorf("call %d: failed %v, %q", i, failed, text)
			}
		})
	}
	calls.Wait()
}

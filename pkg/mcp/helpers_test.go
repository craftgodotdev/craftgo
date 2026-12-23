package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// versions are the protocol versions a raw request is sent in: before 2026-07-28 the SDK handles a
// message apart from the HTTP request it came in, and from 2025-06-18 on it refuses batches itself.
var versions = []string{"2025-03-26", "2025-06-18", "2025-11-25", v2026}

// v2026 is the version whose requests name themselves in _meta and in headers.
const v2026 = "2026-07-28"

// guard is how long a test waits for what must happen before it fails.
const guard = 30 * time.Second

// observeLogs points log.Default at an observer until the test ends, behind an encoder, as an app's
// logger has one: a line that panics on its way there is not observed.
func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.InfoLevel)
	encoder := zapcore.NewCore(zapcore.NewJSONEncoder(zapcore.EncoderConfig{}), zapcore.AddSync(io.Discard), zapcore.InfoLevel)
	prev := log.Default()
	log.SetDefault(log.NewZap(zap.New(zapcore.NewTee(encoder, core))))
	t.Cleanup(func() { log.SetDefault(prev) })
	return logs
}

// tool returns a tool that takes any object and answers with h.
func tool(name string, h http.HandlerFunc) Tool {
	return Tool{Name: name, InputSchema: `{"type":"object"}`, Handler: h}
}

// echo answers with the body it is called with.
func echo(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	server.WriteResponse(w, r, http.StatusOK, json.RawMessage(b))
}

// serve serves a block of tools on srv and returns the URL of its route. stop, which the end of the
// test calls too, returns once every request has been answered.
func serve(t *testing.T, srv *server.Server, tools ...Tool) (url string, stop func()) {
	t.Helper()
	srv.Handle("POST /mcp/desk", Handler(srv, Info{Name: "desk", Version: "1.2.0", Instructions: "Orders of the signed-in customer."}, members(tools)...))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		// A call that hangs has failed the test, and would hang Close too.
		if !t.Failed() {
			ts.Close()
		}
	})
	return ts.URL + "/mcp/desk", ts.Close
}

// dial connects the SDK's client to the block at url until the test ends.
func dial(t *testing.T, url string) *sdk.ClientSession {
	t.Helper()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTool calls a tool through the SDK's client and returns whether it failed and its text.
func callTool(t *testing.T, cs *sdk.ClientSession, name string, args any) (failed bool, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), guard)
	defer cancel()
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return resultOf(t, res)
}

// resultOf returns whether res is a failed call and its text, the one content it has.
func resultOf(t *testing.T, res *sdk.CallToolResult) (failed bool, text string) {
	t.Helper()
	if len(res.Content) != 1 {
		t.Errorf("%d contents, want one text", len(res.Content))
		return res.IsError, ""
	}
	return res.IsError, res.Content[0].(*sdk.TextContent).Text
}

// message returns the POST of a JSON-RPC message, with the members of its params, as a client of
// version sends it.
func message(ctx context.Context, url, version, method, id string, params map[string]any) *http.Request {
	if params == nil {
		params = map[string]any{}
	}
	name, _ := params["name"].(string)
	if version == v2026 {
		params["_meta"] = map[string]any{sdk.MetaKeyProtocolVersion: version, sdk.MetaKeyClientCapabilities: struct{}{}}
	}
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if id != "" {
		msg["id"] = json.RawMessage(id)
	}
	b, err := json.Marshal(msg)
	if err != nil {
		panic(err)
	}
	r := raw(ctx, url, string(b))
	r.Header.Set("Mcp-Protocol-Version", version)
	if version == v2026 {
		r.Header.Set("Mcp-Method", method)
		r.Header.Set("Mcp-Name", name)
	}
	return r
}

// call returns the POST of a tools/call.
func call(ctx context.Context, url, version, name string, args any) *http.Request {
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	return message(ctx, url, version, "tools/call", "1", params)
}

// raw returns a POST of body with the headers every MCP client sends.
func raw(ctx context.Context, url, body string) *http.Request {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	return r
}

// send returns the response to r and its body.
func send(t *testing.T, r *http.Request) (*http.Response, string) {
	t.Helper()
	res, err := (&http.Client{Timeout: guard}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

// sendCall returns whether the tools/call r failed and its text, or the error it is answered with.
func sendCall(t *testing.T, r *http.Request) (failed bool, text string) {
	t.Helper()
	res, body := send(t, r)
	var answer struct {
		Result *sdk.CallToolResult
		Error  *struct{ Code int }
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Result == nil {
		return true, fmt.Sprintf("no result: %d %s", res.StatusCode, cmp.Or(body, "with an empty body"))
	}
	return resultOf(t, answer.Result)
}

// receive returns the next value of c, failing t when none comes.
func receive[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(guard):
		t.Fatalf("%s: nothing after %s", what, guard)
		panic("unreachable")
	}
}

package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// members returns tools as Handler takes them.
func members(tools []Tool) []Member {
	ms := make([]Member, len(tools))
	for i, t := range tools {
		ms[i] = t
	}
	return ms
}

// serveMembers serves a block of ms on srv, beside the empty one of serve, and returns what serve does.
func serveMembers(t *testing.T, srv *server.Server, ms ...Member) (url string, stop func()) {
	t.Helper()
	srv.Handle("POST /mcp/shop", Handler(srv, Info{Name: "shop", Version: "1"}, ms...))
	url, stop = serve(t, srv)
	return strings.TrimSuffix(url, "desk") + "shop", stop
}

// A block announces what it serves and no list that changes: tools when it has one, or no member.
func TestCapabilities(t *testing.T) {
	for name, tc := range map[string]struct {
		members []Member
		want    string
	}{
		"none":  {nil, `{"tools":{}}`},
		"tools": {[]Member{tool("echo", echo), tool("find", echo)}, `{"tools":{}}`},
	} {
		url, _ := serveMembers(t, server.New(nil), tc.members...)
		for _, version := range versions {
			method, params := "initialize", map[string]any{"protocolVersion": version, "capabilities": struct{}{}, "clientInfo": map[string]any{"name": "test", "version": "1"}}
			if version == v2026 {
				method, params = "server/discover", nil
			}
			_, body := send(t, message(t.Context(), url, version, method, "1", params))
			var answer struct {
				Result struct{ Capabilities json.RawMessage }
			}
			if err := json.Unmarshal([]byte(body), &answer); err != nil || string(answer.Result.Capabilities) != tc.want {
				t.Errorf("%s, %s: %s answers %s, want the capabilities %s", name, version, method, body, tc.want)
			}
		}
	}
}

// A member of any kind that cannot be served stops the boot.
func TestHandlerPanicsOnAnUnusableMember(t *testing.T) {
	formed := func(schema string) Tool {
		return Tool{Name: "formed", InputSchema: `{"type":"object"}`, FormSchema: schema, Handler: tool("", echo).Handler}
	}
	for name, tc := range map[string]struct {
		members []Member
		want    string
	}{
		"half a form schema": {[]Member{formed(`{"type":"object"`)}, "mcp: form schema of tool formed: unexpected end of JSON input"},
		"one of text":        {[]Member{formed(`"text"`)}, "mcp: form schema of tool formed: "},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if got := fmt.Sprint(recover()); !strings.HasPrefix(got, tc.want) {
					t.Errorf("panic %q, want %q", got, tc.want)
				}
			}()
			Handler(server.New(nil), Info{Name: "shop", Version: "1"}, tc.members...)
		})
	}
}

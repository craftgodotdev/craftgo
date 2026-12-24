package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/craftgodotdev/craftgo/pkg/log"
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

// kinds has, for each kind of member beside the tools, one that h answers, and the message that has
// it do so.
var kinds = map[string]struct {
	member func(h http.HandlerFunc, timeout time.Duration, chain server.Chain) Member
	ask    func(ctx context.Context, url, version string) *http.Request
}{
	"prompt": {
		func(h http.HandlerFunc, timeout time.Duration, chain server.Chain) Member {
			return Prompt{Name: "one", Timeout: timeout, Middlewares: chain, Handler: h}
		},
		func(ctx context.Context, url, version string) *http.Request {
			return message(ctx, url, version, "prompts/get", "1", map[string]any{"name": "one"})
		},
	},
	"resource": {
		func(h http.HandlerFunc, timeout time.Duration, chain server.Chain) Member {
			return Resource{Name: "one", URI: "shop://one/{id}", MIMEType: "text/plain", Timeout: timeout, Middlewares: chain, Handler: h}
		},
		func(ctx context.Context, url, version string) *http.Request {
			return readOf(ctx, url, version, "shop://one/7")
		},
	},
}

// errorIn returns the code and the text of the protocol error that body is.
func errorIn(t *testing.T, body string) (code int, text string) {
	t.Helper()
	var answer struct {
		Error struct {
			Code    int
			Message string
		}
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Error.Code == 0 {
		t.Errorf("answered %s, want an error", body)
	}
	return answer.Error.Code, answer.Error.Message
}

// A block announces the kinds it has and no list that changes: tools too when it has no member.
func TestCapabilities(t *testing.T) {
	h := http.HandlerFunc(echo)
	find, greet := tool("find", echo), Prompt{Name: "greet", Handler: h}
	catalog, product := Resource{Name: "catalog", URI: "shop://catalog", Handler: h}, Resource{Name: "product", URI: "shop://products/{id}", Handler: h}
	for name, tc := range map[string]struct {
		members []Member
		want    string
	}{
		"none":             {nil, `{"tools":{}}`},
		"tools":            {[]Member{find, tool("echo", echo)}, `{"tools":{}}`},
		"prompts":          {[]Member{greet}, `{"prompts":{}}`},
		"a resource":       {[]Member{catalog}, `{"resources":{}}`},
		"a template":       {[]Member{product}, `{"resources":{}}`},
		"all":              {[]Member{product, greet, find, catalog}, `{"prompts":{},"resources":{},"tools":{}}`},
		"pointers to them": {[]Member{&product, &greet, &find}, `{"prompts":{},"resources":{},"tools":{}}`},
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
	ok := Prompt{Name: "ok", Handler: http.HandlerFunc(echo)}
	at := func(name, uri string) Resource { return Resource{Name: name, URI: uri, Handler: ok.Handler} }
	formed := func(schema string) Tool {
		return Tool{Name: "formed", InputSchema: `{"type":"object"}`, FormSchema: schema, Handler: tool("", echo).Handler}
	}
	for name, tc := range map[string]struct {
		members []Member
		want    string
	}{
		"half a form schema":                   {[]Member{formed(`{"type":"object"`)}, "mcp: form schema of tool formed: unexpected end of JSON input"},
		"one of text":                          {[]Member{formed(`"text"`)}, "mcp: form schema of tool formed: "},
		"two prompts of one name":              {[]Member{ok, ok}, "mcp: two prompts are named ok"},
		"a tool and a prompt of one name":      {[]Member{tool("ok", echo), ok}, "mcp: a tool and a prompt are named ok"},
		"two resources of one URI":             {[]Member{at("a", "shop://a"), at("b", "shop://a")}, `mcp: resource b: pattern "shop/a" `},
		"two that differ in a variable's name": {[]Member{at("a", "shop://a/{x}"), at("b", "shop://a/{y}")}, `mcp: resource b: pattern "shop/a/{y}" `},
		"two that share a URI":                 {[]Member{at("a", "shop://a/{x}"), at("b", "shop://{y}/b")}, `mcp: resource b: pattern "shop/{y}/b" `},
		"a URI without a scheme":               {[]Member{at("a", "products/{id}")}, `mcp: resource a: "products/{id}" is no URI of the form scheme://path/{variable}`},
		"one of a scheme that is none":         {[]Member{at("a", "1shop://a/{x}")}, `mcp: resource a: "1shop://a/{x}" is no URI`},
		"one without a path":                   {[]Member{at("a", "shop://")}, `mcp: resource a: "shop://" is no URI`},
		"one with a slash at its end":          {[]Member{at("a", "shop://a/")}, `mcp: resource a: "shop://a/" is no URI`},
		"one of a path to clean":               {[]Member{at("a", "shop://a/../b")}, `mcp: resource a: "shop://a/../b" is no URI`},
		"one with a query":                     {[]Member{at("a", "shop://a?b={c}")}, `mcp: resource a: "shop://a?b={c}" is no URI`},
		"one of a bad escape":                  {[]Member{at("a", "shop://a/%zz")}, `mcp: resource a: parse "shop://a/%zz": invalid URL escape`},
		"a variable without a name":            {[]Member{at("a", "shop://a/{}")}, `mcp: resource a: parsing "shop/a/{}"`},
		"a variable twice":                     {[]Member{at("a", "shop://{x}/{x}")}, `mcp: resource a: parsing "shop/{x}/{x}"`},
		"a variable in a segment":              {[]Member{at("a", "shop://a-{x}")}, `mcp: resource a: parsing "shop/a-{x}"`},
		"a variable for the rest":              {[]Member{at("a", "shop://a/{x...}")}, `mcp: resource a: URI template "shop://a/{x...}" is invalid`},
		"a prompt with a space in its name":    {[]Member{Prompt{Name: "say hi", Handler: ok.Handler}}, "mcp: a prompt cannot be named say hi"},
		"a resource and a prompt of one name":  {[]Member{at("ok", "shop://ok"), ok}, "mcp: a resource and a prompt are named ok"},
		"a resource without a name":            {[]Member{at("", "shop://ok")}, "mcp: a resource cannot be named "},
		"a resource without a handler":         {[]Member{Resource{Name: "bare", URI: "shop://bare"}}, "mcp: resource bare has no handler"},
		"a prompt without a handler":           {[]Member{Prompt{Name: "bare"}}, "mcp: prompt bare has no handler"},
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

// The lists tell all that a client is given of a member, and leave the hidden ones out.
func TestLists(t *testing.T) {
	hidden := tool("find", echo)
	hidden.Hidden = true
	h := http.HandlerFunc(echo)
	url, _ := serveMembers(t, server.New(nil), hidden,
		Prompt{Name: "greet", Handler: h},
		Prompt{Name: "apology", Title: "Say <sorry>", Description: "A letter for a late order.", Handler: h, Arguments: []Argument{
			{Name: "order", Description: "Order that is late.", Required: true}, {Name: "tone"},
		}},
		Prompt{Name: "draft", Hidden: true, Handler: h},
		Resource{Name: "catalog", Title: "All <products>", Description: "What is for sale.", URI: "shop://catalog", MIMEType: "application/json", Handler: h},
		Resource{Name: "about", URI: "shop://about", Handler: h},
		Resource{Name: "stock", URI: "shop://stock", Hidden: true, Handler: h},
		Resource{Name: "product", Title: "Product", Description: "One product.", URI: "shop://products/{id}", MIMEType: "text/plain", Handler: h},
		Resource{Name: "price", URI: "shop://products/{id}/price", Hidden: true, Handler: h},
	)
	for method, want := range map[string]string{
		"tools/list":               `"tools":[]`,
		"prompts/list":             `"prompts":[{"arguments":[{"name":"order","description":"Order that is late.","required":true},{"name":"tone"}],"description":"A letter for a late order.","name":"apology","title":"Say <sorry>"},{"name":"greet"}]`,
		"resources/list":           `"resources":[{"name":"about","uri":"shop://about"},{"description":"What is for sale.","mimeType":"application/json","name":"catalog","title":"All <products>","uri":"shop://catalog"}]`,
		"resources/templates/list": `"resourceTemplates":[{"description":"One product.","mimeType":"text/plain","name":"product","title":"Product","uriTemplate":"shop://products/{id}"}]`,
	} {
		for _, version := range versions {
			if _, body := send(t, message(t.Context(), url, version, method, "1", nil)); !strings.Contains(body, want) {
				t.Errorf("%s, %s: listed %s, want %s", version, method, body, want)
			}
		}
	}
}

// A message whose member fails is answered with an error of the protocol, which says what the call of
// a tool would: from 500 on it is one of the server's.
func TestFailureOfAMember(t *testing.T) {
	const invalid, internal = -32602, -32603
	for name, tc := range map[string]struct {
		h      http.HandlerFunc
		status int64
		code   int
		text   string
		logged string // beside the access line
	}{
		"an invalid value": {func(w http.ResponseWriter, r *http.Request) {
			server.WriteValidationError(w, r, server.MissingMember("order"))
		}, 400, invalid, "order: required", ""},
		"an error of the design": {failing(slotTaken), 409, invalid, "SLOT_TAKEN: Conflict", ""},
		"one with fields":        {failing(soldOut{map[string]int{"left": 0}}), 409, invalid, "SOLD_OUT: Conflict\n" + `{"left":0}`, ""},
		"what is not there":      {answering(404, "no such order"), 404, invalid, "no such order", ""},
		"a status alone":         {answering(403, ""), 403, invalid, "forbidden", ""},
		"a redirect":             {answering(302, ""), 302, invalid, "found", ""},
		"the last below 500":     {answering(499, "gone"), 499, invalid, "gone", ""},
		"an error of the app":    {failing(errors.New("10.0.0.7 is down")), 500, internal, "internal server error", "unhandled service error"},
		"one it answers itself":  {answering(503, "too busy"), 503, internal, "too busy", ""},
		"a panic":                {func(http.ResponseWriter, *http.Request) { panic("boom") }, 500, internal, "internal server error", "panic recovered"},
		"a question": {func(w http.ResponseWriter, r *http.Request) {
			server.WriteError(w, r, Ask(r.Context(), "Refund order 7?", nil))
		}, 500, internal, "internal server error", "unhandled service error"},
	} {
		for kind, k := range kinds {
			for _, version := range versions {
				t.Run(name+"/"+kind+"/"+version, func(t *testing.T) {
					logs := observeLogs(t)
					srv := server.New(nil).Use(server.AccessLog(log.Follow()))
					srv.Handle("POST /mcp/shop", Handler(srv, Info{Name: "shop", Version: "1"}, k.member(tc.h, 0, nil)))
					rec := httptest.NewRecorder()
					srv.Handler().ServeHTTP(rec, k.ask(t.Context(), "http://x/mcp/shop", version))
					want := tc.text
					if kind == "resource" && tc.status == http.StatusNotFound {
						want = "Resource not found"
					}
					if code, text := errorIn(t, rec.Body.String()); code != tc.code || text != want {
						t.Errorf("error %d %q, want %d %q", code, text, tc.code, want)
					}
					var others []string
					lines := logs.All()
					for _, line := range lines[:max(len(lines)-1, 0)] {
						others = append(others, line.Message)
					}
					if strings.Join(others, ", ") != tc.logged {
						t.Errorf("logged %q, want %q", others, tc.logged)
					}
					if access := lines[len(lines)-1].ContextMap(); access[kind] != "one" || access[kind+"_status"] != tc.status || access["mcp_error"] != int64(tc.code) {
						t.Errorf("access line %v, want %s one with status %d and mcp_error %d", access, kind, tc.status, tc.code)
					}
				})
			}
		}
	}
}

// A member gets the block's request as a GET, with its path values, headers and context, but for what
// it says of the message's own body and answer.
func TestMemberGetsTheBlocksRequest(t *testing.T) {
	type userKey struct{}
	for kind, k := range kinds {
		for _, version := range versions {
			var got *http.Request
			srv := server.New(nil)
			srv.Handle("POST /{shop}/mcp", Handler(srv, Info{Name: "shop", Version: "1"}, k.member(func(w http.ResponseWriter, r *http.Request) {
				got = r
				returning("")(w, r)
			}, 0, nil)), func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, "u1")))
				})
			})
			r := k.ask(t.Context(), "http://x/north/mcp", version)
			for header, value := range map[string]string{
				"Authorization": "Bearer t", "Content-Length": "999", "Content-Encoding": "identity", "Accept-Encoding": "gzip",
			} {
				r.Header.Set(header, value)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, r)
			if got == nil {
				t.Fatalf("%s, %s: it did not run: %d %s", kind, version, rec.Code, rec.Body)
			}
			body, err := io.ReadAll(got.Body)
			if got.Method != http.MethodGet || got.URL.Path != "/north/mcp" || len(body) != 0 || err != nil || got.ContentLength != 0 {
				t.Errorf("%s, %s: %s %s with body %q of length %d", kind, version, got.Method, got.URL, body, got.ContentLength)
			}
			if got.PathValue("shop") != "north" || got.Context().Value(userKey{}) != "u1" {
				t.Errorf("%s, %s: shop %q, user %v", kind, version, got.PathValue("shop"), got.Context().Value(userKey{}))
			}
			if h := got.Header; h.Get("Authorization") != "Bearer t" || h["Content-Type"] != nil || h["Content-Length"] != nil || h["Content-Encoding"] != nil || h["Accept-Encoding"] != nil {
				t.Errorf("%s, %s: headers %v", kind, version, h)
			}
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("%s, %s: the block's own request is a %s of %q now", kind, version, r.Method, r.Header.Get("Content-Type"))
			}
		}
	}
}

// The middlewares of a member run around its handler, outermost first, and may answer in its place.
func TestMiddlewaresOfAMember(t *testing.T) {
	var ran []string
	step := func(name string) server.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ran = append(ran, name)
				if r.Header.Get("Authorization") == "" && name == "inner" {
					answering(http.StatusUnauthorized, "")(w, r)
					return
				}
				next.ServeHTTP(w, r)
			})
		}
	}
	for kind, k := range kinds {
		url, _ := serveMembers(t, server.New(nil), k.member(func(w http.ResponseWriter, r *http.Request) {
			ran = append(ran, "handler")
			returning("")(w, r)
		}, 0, server.NewChain(step("outer"), step("inner"))))
		ran = nil
		_, body := send(t, k.ask(t.Context(), url, v2026))
		if code, text := errorIn(t, body); code != -32602 || text != "unauthorized" || !slices.Equal(ran, []string{"outer", "inner"}) {
			t.Errorf("%s without a token: error %d %q after %v", kind, code, text, ran)
		}
		ran = nil
		r := k.ask(t.Context(), url, v2026)
		r.Header.Set("Authorization", "Bearer t")
		if _, body := send(t, r); strings.Contains(body, `"error"`) || !slices.Equal(ran, []string{"outer", "inner", "handler"}) {
			t.Errorf("%s with a token: answered %s after %v", kind, body, ran)
		}
	}
}

// A member has its own deadline, else the server's default.
func TestDeadlineOfAMember(t *testing.T) {
	waits := func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		server.WriteError(w, r, r.Context().Err())
	}
	for kind, k := range kinds {
		for name, tc := range map[string]struct{ byDefault, own time.Duration }{
			"its own":                           {0, time.Millisecond},
			"its own, shorter than the default": {time.Hour, time.Millisecond},
			"the default":                       {time.Millisecond, 0},
		} {
			srv := server.New(nil)
			srv.SetDefaultHandlerTimeout(tc.byDefault)
			url, _ := serveMembers(t, srv, k.member(waits, tc.own, nil))
			for _, version := range versions {
				_, body := send(t, k.ask(t.Context(), url, version))
				if code, text := errorIn(t, body); code != -32603 || text != "gateway timeout" {
					t.Errorf("%s, %s, %s: error %d %q, want the deadline", kind, name, version, code, text)
				}
			}
		}
	}
}

// A client that leaves cancels what its message runs, and both are logged as left.
func TestClientThatLeavesAMember(t *testing.T) {
	for kind, k := range kinds {
		for _, version := range versions {
			t.Run(kind+"/"+version, func(t *testing.T) {
				logs := observeLogs(t)
				started, ended := make(chan struct{}), make(chan error, 1)
				url, stop := serveMembers(t, server.New(nil).Use(server.AccessLog(log.Follow())), k.member(func(w http.ResponseWriter, r *http.Request) {
					close(started)
					<-r.Context().Done()
					ended <- r.Context().Err()
					server.WriteError(w, r, r.Context().Err())
				}, 0, nil))
				ctx, leave := context.WithCancel(t.Context())
				gone := make(chan error, 1)
				go func() {
					res, err := http.DefaultClient.Do(k.ask(ctx, url, version))
					if err == nil {
						_ = res.Body.Close()
					}
					gone <- err
				}()
				receive(t, started, "the message")
				leave()
				if err := receive(t, ended, "the end of the run"); !errors.Is(err, context.Canceled) {
					t.Errorf("the run's context ended with %v, want it canceled", err)
				}
				if err := receive(t, gone, "the client"); !errors.Is(err, context.Canceled) {
					t.Errorf("the client was answered: %v", err)
				}
				stop()
				lines := logs.All()
				if len(lines) != 1 || lines[0].ContextMap()["status"] != int64(499) || lines[0].ContextMap()[kind+"_status"] != int64(499) {
					t.Errorf("logged %v, want an access line with status and %s_status 499", lines, kind)
				}
			})
		}
	}
}

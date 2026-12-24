// Package mcp serves the members of an `mcp` block over the Model Context Protocol. A member is the
// HTTP handler generated for it: a message reaches the handler as the block's own request with the
// arguments for a JSON body, a query or path values, and what the handler writes is the text of the
// result.
package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// Info is what a block tells its clients of itself.
type Info struct {
	Name, Version string
	// Instructions is the block's @doc, which a client gives the model beside the tools.
	Instructions string
}

// Member is what a block serves: a [Tool], a [Prompt] or a [Resource].
type Member interface {
	// member returns what the member has whatever its kind.
	member() member
	// serve adds the member to b. m is what member returns, with the deadline that holds for it.
	serve(b *block, m member)
}

// member is what the kinds of a block's members share.
type member struct {
	kind, name string
	hidden     bool
	timeout    time.Duration     // the deadline of a run of handler, 0 for none
	errors     map[string]string // what the client is told in place of an error's message, by its code
	handler    http.Handler
}

// block is what Handler adds the members to.
type block struct {
	*sdk.Server
	resources http.ServeMux // a reader for each, by the scheme and the path of its URI
}

// memberName matches the names the protocol allows a tool, which every kind keeps to.
var memberName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// cacheScope has no cache hand a result to anyone but the user it answers.
const cacheScope = "private"

// Handler serves members on a POST route of srv over the Streamable HTTP transport, one JSON answer
// to one message and no session. A default handler timeout srv has at the call holds the route too,
// stretched to the longest Timeout of members. It panics on a member no client can ask for, on two of
// one name, and on two resources that would answer one URI.
//
// A browser page of another origin is refused, 403, unless [server.Server.SetCORS] allows it, with
// Mcp-Protocol-Version, Mcp-Method and Mcp-Name among its AllowedHeaders, which no preset has.
func Handler(srv *server.Server, info Info, members ...Member) http.Handler {
	b := &block{Server: sdk.NewServer(&sdk.Implementation{Name: info.Name, Version: info.Version}, &sdk.ServerOptions{
		Instructions: info.Instructions,
		Capabilities: capabilities(members),
		SetCacheable: func(_ context.Context, _ sdk.Request, c *sdk.Cacheable) { c.CacheScope = cacheScope },
	})}
	timeout := srv.DefaultHandlerTimeout()
	limit := timeout
	named := map[string]member{}
	for _, one := range members {
		m := one.member()
		switch other, taken := named[m.name]; {
		case taken && other.kind != m.kind:
			panic("mcp: a " + other.kind + " and a " + m.kind + " are named " + m.name)
		case taken:
			panic("mcp: two " + m.kind + "s are named " + m.name)
		case !memberName.MatchString(m.name):
			panic("mcp: a " + m.kind + " cannot be named " + m.name)
		case m.handler == nil:
			panic("mcp: " + m.kind + " " + m.name + " has no handler")
		}
		named[m.name] = m
		if timeout > 0 {
			limit = max(limit, m.timeout)
		}
		m.timeout = cmp.Or(m.timeout, timeout)
		one.serve(b, m)
	}
	b.AddReceivingMiddleware(unlist(named), b.read)
	transport := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return b.Server }, &sdk.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The route's body cap and originAllowed stand in for these two guards of the SDK's.
		MaxRequestBodyBytes:        -1,
		DisableLocalhostProtection: true,
		// The SDK has not looked at the method yet: it may be any text of the client's.
		OnRequestSummary: func(ctx context.Context, m sdk.StreamableHTTPRequestSummary) {
			exchangeOf(ctx).w.AddAccessFields(log.String("mcp_method", m.Method[:min(len(m.Method), 64)]))
		},
	})
	return server.WithLimits(messages(transport), server.Limits{Timeout: limit})
}

// capabilities returns what a block of members says it serves: each kind it has, or tools when it has
// no member. Of a kind that is not named here the SDK says that its list may change.
func capabilities(members []Member) *sdk.ServerCapabilities {
	c := &sdk.ServerCapabilities{}
	for _, one := range members {
		switch one.member().kind {
		case "tool":
			c.Tools = &sdk.ToolCapabilities{}
		case "prompt":
			c.Prompts = &sdk.PromptCapabilities{}
		case "resource":
			c.Resources = &sdk.ResourceCapabilities{}
		}
	}
	if len(members) == 0 {
		c.Tools = &sdk.ToolCapabilities{}
	}
	return c
}

// unlist leaves the hidden members, all by their names, out of the lists.
func unlist(members map[string]member) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			res, err := next(ctx, method, req)
			if err != nil {
				return res, err
			}
			switch l := res.(type) {
			case *sdk.ListToolsResult:
				l.Tools = slices.DeleteFunc(l.Tools, func(t *sdk.Tool) bool { return members[t.Name].hidden })
			case *sdk.ListPromptsResult:
				l.Prompts = slices.DeleteFunc(l.Prompts, func(p *sdk.Prompt) bool { return members[p.Name].hidden })
			case *sdk.ListResourcesResult:
				l.Resources = slices.DeleteFunc(l.Resources, func(r *sdk.Resource) bool { return members[r.Name].hidden })
			case *sdk.ListResourceTemplatesResult:
				l.ResourceTemplates = slices.DeleteFunc(l.ResourceTemplates, func(r *sdk.ResourceTemplate) bool { return members[r.Name].hidden })
			}
			return res, nil
		}
	}
}

// exchange is the HTTP request a message came in, with its body, and the transport's answer to it.
type exchange struct {
	w    *response
	r    *http.Request
	body []byte
}

type exchangeKey struct{}

// exchangeOf returns the exchange of the message the SDK handles under ctx.
func exchangeOf(ctx context.Context) exchange { return ctx.Value(exchangeKey{}).(exchange) }

// request returns a copy of the request for a member's handler, without what the headers say of the
// message's own body and answer. Its context ends once the client leaves, which the SDK's does not.
func (x exchange) request() *http.Request {
	r := x.r.Clone(x.r.Context())
	for _, name := range []string{"Content-Length", "Content-Encoding", "Accept-Encoding"} {
		r.Header.Del(name)
	}
	return r
}

// get returns what request does, as a GET with query for the block's own, whose form nobody has
// parsed yet.
func (x exchange) get(query url.Values) *http.Request {
	r := x.request()
	r.Method, r.Body, r.ContentLength, r.Form = http.MethodGet, http.NoBody, 0, nil
	r.URL.RawQuery = query.Encode()
	r.RequestURI = r.URL.RequestURI()
	r.Header.Del("Content-Type")
	return r
}

// messages hands transport each request that is one message and may come from where it does, and
// answers any other itself.
func messages(transport http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !originAllowed(w, r) {
			server.WriteError(w, r, refusal{http.StatusForbidden, "cross-origin request"})
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			server.WriteValidationError(w, r, err)
			return
		}
		// One POST would run any number of members past the route's middlewares.
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			server.WriteError(w, r, refusal{http.StatusBadRequest, "batch requests are not supported"})
			return
		}
		// The transport writes from a goroutine of its own, where a panic of a writer the route's
		// middlewares put around w would end the process.
		out := &response{header: w.Header()}
		// Once its context ends, the transport drops the member's answer for an empty 200. This one
		// ends when that answer is there, and with it what the transport still runs for the request;
		// the member itself runs under the request's context.
		ctx, done := context.WithCancel(context.WithoutCancel(r.Context()))
		defer done()
		in := r.WithContext(context.WithValue(ctx, exchangeKey{}, exchange{w: out, r: r, body: body}))
		in.Body = io.NopCloser(bytes.NewReader(body))
		transport.ServeHTTP(out, in)
		if code := errorCode(out.body.Bytes()); code != 0 {
			out.AddAccessFields(log.Int("mcp_error", code))
		}
		server.AddAccessFields(w, out.access...)
		// Nothing written is how the access line tells that the client left.
		if errors.Is(r.Context().Err(), context.Canceled) {
			return
		}
		w.WriteHeader(out.status)
		_, _ = w.Write(out.body.Bytes())
	})
}

// errorCode returns the code of the protocol error that answers a message, or 0. The error's text is
// not for a log: it repeats what the client sent, at any length. A subscription is answered with an
// event, which holds the same JSON.
func errorCode(answer []byte) int {
	var message struct{ Error struct{ Code int } }
	_ = json.Unmarshal(bytes.TrimPrefix(answer, []byte("event: message\ndata: ")), &message)
	return message.Error.Code
}

// refusal is an error of this package's own that the client is told: of a request the transport does
// not get, or of [Ask].
type refusal struct {
	status  int
	message string
}

func (e refusal) Error() string   { return e.message }
func (e refusal) HTTPStatus() int { return e.status }

var crossOrigin http.CrossOriginProtection

// originAllowed reports whether r comes from no browser page, or from one that may call the block:
// of an origin the CORS middleware allowed, whose header is on w by now, or of the server's own. A
// page that rebinds its name to a loopback address passes for the latter, and is told by that name.
func originAllowed(w http.ResponseWriter, r *http.Request) bool {
	// A middleware may name one origin whichever page asks: it allows that one.
	if o := w.Header().Get("Access-Control-Allow-Origin"); o == "*" || o != "" && o == r.Header.Get("Origin") {
		return true
	}
	if crossOrigin.Check(r) != nil {
		return false
	}
	local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	return r.Header.Get("Origin") == "" || local == nil || !loopback(local.String()) || loopback(r.Host)
}

// loopback reports whether host, with a port or without, is a loopback address.
func loopback(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host == "localhost" || net.ParseIP(strings.Trim(host, "[]")).IsLoopback()
}

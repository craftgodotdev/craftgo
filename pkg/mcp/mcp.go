// Package mcp serves the tools of an `mcp` block over the Model Context Protocol. A tool is the
// HTTP handler generated for it: a call reaches the handler as the block's own request with the
// arguments for a JSON body, and what the handler writes is the text of the result.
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

// Tool is one tool of a block.
type Tool struct {
	// Name is 1 to 128 ASCII letters, digits, '_', '-' or '.'.
	Name, Title, Description string
	// InputSchema is the JSON Schema of the arguments, an object. The model reads all of it; a call is
	// held only to its names, by properties, additionalProperties and items. Handler checks the values.
	InputSchema string
	// What a client may count on: the tool changes nothing, only adds, does no more when repeated,
	// reaches nothing outside the app. Of one left unset it is told the opposite.
	ReadOnly, Additive, Idempotent, ClosedWorld bool
	// Hidden leaves the tool out of the list; a call to it is answered.
	Hidden bool
	// Timeout is the deadline of a call; 0 leaves it the server's default handler timeout. A client
	// that closes the request of a call ends it before that; notifications/cancelled does not, as
	// without a session that message finds no call.
	Timeout time.Duration
	// Errors is the @doc of the errors the tool names, by code. A failed call gives it for the
	// error's message.
	Errors map[string]string
	// Middlewares run around each call, outermost first, one whose arguments are refused included.
	Middlewares server.Chain
	// Handler answers a call, a POST with the arguments for a JSON body. The model gets the text of
	// its body, and none of its headers.
	Handler http.Handler
}

// toolName matches the names the protocol allows a tool.
var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// Handler serves tools on a POST route of srv over the Streamable HTTP transport, one JSON answer
// to one message and no session. A default handler timeout srv has at the call holds the route too,
// stretched to the longest Timeout of tools. It panics on a tool no client can call, and on two of
// one name.
//
// A browser page of another origin is refused, 403, unless [server.Server.SetCORS] allows it, with
// Mcp-Protocol-Version, Mcp-Method and Mcp-Name among its AllowedHeaders, which no preset has.
func Handler(srv *server.Server, info Info, tools ...Tool) http.Handler {
	s := sdk.NewServer(&sdk.Implementation{Name: info.Name, Version: info.Version}, &sdk.ServerOptions{
		Instructions: info.Instructions,
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
		SetCacheable: func(_ context.Context, _ sdk.Request, c *sdk.Cacheable) { c.CacheScope = "private" },
	})
	timeout := srv.DefaultHandlerTimeout()
	limit := timeout
	hidden := map[string]bool{}
	for _, t := range tools {
		switch _, taken := hidden[t.Name]; {
		case taken:
			panic("mcp: two tools are named " + t.Name)
		case !toolName.MatchString(t.Name):
			panic("mcp: a tool cannot be named " + t.Name)
		case t.Handler == nil:
			panic("mcp: tool " + t.Name + " has no handler")
		}
		hidden[t.Name] = t.Hidden
		s.AddTool(t.declaration(), t.call(cmp.Or(t.Timeout, timeout)))
		if timeout > 0 {
			limit = max(limit, t.Timeout)
		}
	}
	s.AddReceivingMiddleware(unlist(hidden))
	transport := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{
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

// declaration returns what the list tells of t.
func (t Tool) declaration() *sdk.Tool {
	destructive, open := !t.ReadOnly && !t.Additive, !t.ClosedWorld
	return &sdk.Tool{
		Name:        t.Name,
		Title:       t.Title,
		Description: t.Description,
		InputSchema: json.RawMessage(t.InputSchema),
		Annotations: &sdk.ToolAnnotations{
			Title:           t.Title,
			ReadOnlyHint:    t.ReadOnly,
			DestructiveHint: &destructive,
			IdempotentHint:  t.Idempotent,
			OpenWorldHint:   &open,
		},
	}
}

// unlist leaves the hidden tools out of the list.
func unlist(hidden map[string]bool) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			res, err := next(ctx, method, req)
			if l, ok := res.(*sdk.ListToolsResult); ok && err == nil {
				l.Tools = slices.DeleteFunc(l.Tools, func(t *sdk.Tool) bool { return hidden[t.Name] })
			}
			return res, err
		}
	}
}

// exchange is the HTTP request a message came in, and the transport's answer to it.
type exchange struct {
	w *response
	r *http.Request
}

type exchangeKey struct{}

// exchangeOf returns the exchange of the message the SDK handles under ctx.
func exchangeOf(ctx context.Context) exchange { return ctx.Value(exchangeKey{}).(exchange) }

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
		// One POST would run any number of tools past the route's middlewares.
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			server.WriteError(w, r, refusal{http.StatusBadRequest, "batch requests are not supported"})
			return
		}
		// The transport writes from a goroutine of its own, where a panic of a writer the route's
		// middlewares put around w would end the process.
		out := &response{header: w.Header()}
		// Once its context ends, the transport drops the tool's answer for an empty 200. This one ends
		// when that answer is there, and with it what the transport still runs for the request; the
		// tool itself runs under the request's context.
		ctx, done := context.WithCancel(context.WithoutCancel(r.Context()))
		defer done()
		in := r.WithContext(context.WithValue(ctx, exchangeKey{}, exchange{w: out, r: r}))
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

// refusal is the error of a request the transport does not get.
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

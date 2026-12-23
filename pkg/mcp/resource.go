package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// Resource is one resource of a block: a text a client reads by its URI.
type Resource struct {
	// Name is as a [Tool]'s.
	Name, Title, Description string
	// URI is a scheme and a path, as in "assistant://products/{id}": a segment in braces is a variable,
	// for one segment that is not empty. The path is matched as a pattern of [http.ServeMux] is, where a
	// segment that is spelled out beats a variable.
	URI string
	// MIMEType is the type of the text.
	MIMEType string
	// Hidden leaves the resource out of the lists; a client that reads its URI gets it.
	Hidden bool
	// Timeout is the deadline of a run of Handler, as a [Tool]'s is.
	Timeout time.Duration
	// Middlewares run around Handler, outermost first.
	Middlewares server.Chain
	// Handler answers a GET with the variables for its path values and the URI as `uri` in the query,
	// for a middleware that goes by the URL to tell one read from another. The JSON it writes is the
	// text, or for a MIMEType of text/… what the JSON string says.
	Handler http.Handler
}

func (r Resource) member() member {
	return member{kind: "resource", name: r.Name, hidden: r.Hidden, timeout: r.Timeout, handler: r.Handler}
}

// resourceURI matches the URI of a resource and gives its scheme and its path.
var resourceURI = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):/(/[^?#]+)$`)

// variable matches a variable of such a URI and gives its name.
var variable = regexp.MustCompile(`\{([^/]*)\}`)

func (r Resource) serve(b *block, m member) {
	defer func() {
		if p := recover(); p != nil {
			panic(fmt.Sprintf("mcp: resource %s: %v", r.Name, p))
		}
	}()
	parts := resourceURI.FindStringSubmatch(r.URI)
	if parts == nil || path.Clean(parts[2]) != parts[2] {
		panic(fmt.Sprintf("%q is no URI of the form scheme://path/{variable}", r.URI))
	}
	variables := variable.FindAllStringSubmatch(r.URI, -1)
	content := (*response).json
	if strings.HasPrefix(r.MIMEType, "text/") {
		content = (*response).plain
	}
	m.handler = r.Middlewares.Then(r.Handler)
	b.resources.Handle(parts[1]+parts[2], reader(func(in exchange, uri string, found *http.Request) (sdk.Result, error) {
		query := in.r.URL.Query()
		query.Set("uri", uri)
		req := in.get(query)
		for _, v := range variables {
			req.SetPathValue(v[1], found.PathValue(v[1]))
		}
		status, text := m.run(in, req, content)
		if status == http.StatusNotFound {
			return nil, sdk.ResourceNotFoundError(uri)
		}
		if err := protocolError(status, text); err != nil {
			return nil, err
		}
		return &sdk.ReadResourceResult{
			Cacheable: sdk.Cacheable{CacheScope: cacheScope},
			Contents:  []*sdk.ResourceContents{{URI: uri, MIMEType: r.MIMEType, Text: text}},
		}, nil
	}))
	// The SDK only lists the resource, as block.read answers the reads.
	if len(variables) > 0 {
		b.AddResourceTemplate(&sdk.ResourceTemplate{Name: r.Name, Title: r.Title, Description: r.Description, URITemplate: r.URI, MIMEType: r.MIMEType}, nil)
	} else {
		b.AddResource(&sdk.Resource{Name: r.Name, Title: r.Title, Description: r.Description, URI: r.URI, MIMEType: r.MIMEType}, nil)
	}
}

// reader answers a read of the URI a resource was found by, whose variables are found's path values. It
// is a handler for a mux to pick, and does nothing as one.
type reader func(in exchange, uri string, found *http.Request) (sdk.Result, error)

func (reader) ServeHTTP(http.ResponseWriter, *http.Request) {}

// read answers a resources/read with the resource the mux picks for its URI. The SDK would go by the
// order of the resources' spelling, and find none for a value with a ':' or an '@' in it.
func (b *block) read(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		r, ok := req.(*sdk.ReadResourceRequest)
		if !ok {
			return next(ctx, method, req)
		}
		if found := requestOf(r.Params.URI); found != nil {
			// For a path that it does not have, or that it would clean, the mux has a handler of its own.
			h, _ := b.resources.Handler(found)
			if read, ok := h.(reader); ok {
				b.resources.ServeHTTP(nil, found) // for the path values
				return read(exchangeOf(ctx), r.Params.URI, found)
			}
		}
		return nil, sdk.ResourceNotFoundError(r.Params.URI)
	}
}

// unescaped matches the characters a path has only as escapes.
var unescaped = regexp.MustCompile("[^!-~]|[\"<>\\\\^`{|}]")

// requestOf returns the request a mux finds the resource of uri by: the scheme is its host. It is nil
// for what is no URI of a resource.
func requestOf(uri string) *http.Request {
	parts := resourceURI.FindStringSubmatch(uri)
	if parts == nil {
		return nil
	}
	// With one of these left the mux would see the path escaped anew, where a %2F is a slash like any
	// other.
	u, err := url.ParseRequestURI(unescaped.ReplaceAllStringFunc(parts[2], url.PathEscape))
	if err != nil {
		return nil
	}
	return &http.Request{Method: http.MethodGet, Host: parts[1], URL: u}
}

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// Prompt is one prompt of a block: a text of the user's that the app writes for them.
type Prompt struct {
	// Name is as a [Tool]'s.
	Name, Title, Description string
	Arguments                []Argument
	// Hidden leaves the prompt out of the list; a client that asks for it by name gets it.
	Hidden bool
	// Timeout is the deadline of a run of Handler, as a [Tool]'s is.
	Timeout time.Duration
	// Middlewares run around Handler, outermost first, once the arguments are ones the prompt has.
	// Their request's URL holds the arguments and not the name: two prompts with one middleware that
	// goes by the URL, as a cache does, get each other's text.
	Middlewares server.Chain
	// Handler answers a GET with the arguments for its query. The JSON string it writes is the text of
	// the prompt.
	Handler http.Handler
}

// Argument is what a [Prompt] takes from the user, a text.
type Argument struct {
	Name, Description string
	// Required has a client that leaves the argument out, or gives null for it, refused.
	Required bool
}

func (p Prompt) member() member {
	return member{kind: "prompt", name: p.Name, hidden: p.Hidden, timeout: p.Timeout, handler: p.Handler}
}

func (p Prompt) serve(s *sdk.Server, m member) {
	m.handler = p.Middlewares.Then(p.Handler)
	s.AddPrompt(p.declaration(), func(ctx context.Context, _ *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
		in := exchangeOf(ctx)
		given, query := in.arguments(), url.Values{}
		for _, name := range slices.Sorted(maps.Keys(given)) {
			i := slices.IndexFunc(p.Arguments, func(a Argument) bool { return a.Name == name })
			switch {
			case i < 0:
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: name + ": unknown argument"}
			case given[name] != nil:
				query.Set(name, *given[name])
			case p.Arguments[i].Required:
				// As the SDK refuses one that is not there.
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("invalid params: missing required argument %q for prompt %q", name, p.Name)}
			}
		}
		status, text := m.run(in, in.get(query), (*response).plain)
		if err := protocolError(status, text); err != nil {
			return nil, err
		}
		return &sdk.GetPromptResult{Messages: []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: text}}}}, nil
	})
}

// arguments returns the arguments of a prompts/get, nil for a null, which the SDK has as an empty text.
// It reads maps, as a struct would take `Arguments` for `arguments` too and the SDK does not.
func (x exchange) arguments() (arguments map[string]*string) {
	var message, params map[string]json.RawMessage
	_ = json.NewDecoder(bytes.NewReader(x.body)).Decode(&message)
	_ = json.Unmarshal(message["params"], &params)
	_ = json.Unmarshal(params["arguments"], &arguments)
	return arguments
}

// declaration returns what the list tells of p.
func (p Prompt) declaration() *sdk.Prompt {
	arguments := make([]*sdk.PromptArgument, len(p.Arguments))
	for i, a := range p.Arguments {
		arguments[i] = &sdk.PromptArgument{Name: a.Name, Description: a.Description, Required: a.Required}
	}
	return &sdk.Prompt{Name: p.Name, Title: p.Title, Description: p.Description, Arguments: arguments}
}

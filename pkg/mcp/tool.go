package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// Tool is one tool of a block.
type Tool struct {
	// Name is 1 to 128 ASCII letters, digits, '_', '-' or '.'.
	Name, Title, Description string
	// InputSchema is the JSON Schema of the arguments, an object. The model reads all of it; a call is
	// held only to its names, by properties, additionalProperties and items. Handler checks the values.
	InputSchema string
	// FormSchema is the JSON Schema of the form [Ask] puts to the user: the type the tool's `ask` names.
	FormSchema string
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

func (t Tool) member() member {
	return member{kind: "tool", name: t.Name, hidden: t.Hidden, timeout: t.Timeout, errors: t.Errors, handler: t.Handler}
}

func (t Tool) serve(s *sdk.Server, m member) {
	var args schema
	if err := json.Unmarshal([]byte(t.InputSchema), &args); err != nil {
		panic("mcp: input schema of tool " + t.Name + ": " + err.Error())
	}
	var form *formSchema
	if t.FormSchema != "" {
		form = &formSchema{text: t.FormSchema}
		if err := json.Unmarshal([]byte(t.FormSchema), form); err != nil {
			panic("mcp: form schema of tool " + t.Name + ": " + err.Error())
		}
	}
	m.handler = t.Middlewares.Then(args.checked(t.Handler))
	s.AddTool(t.declaration(), func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		body := []byte(req.Params.Arguments)
		if len(body) == 0 || string(body) == "null" {
			body = []byte("{}")
		}
		in := exchangeOf(ctx)
		call := &toolCall{tool: t.Name, form: form, req: req, message: in.body}
		r := in.request()
		r = r.WithContext(context.WithValue(r.Context(), toolCallKey{}, call))
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		r.Header.Set("Content-Type", "application/json")
		status, text := m.run(in, r, func(w *response) string { return cmp.Or(w.text(), "OK") })
		// Another status is the answer a middleware gave in the question's place.
		if ask := call.asked.Load(); ask != nil && status == ask.HTTPStatus() {
			return &sdk.CallToolResult{InputRequests: ask.questions}, nil
		}
		return &sdk.CallToolResult{
			IsError: status >= 300,
			Content: []sdk.Content{&sdk.TextContent{Text: text}},
		}, nil
	})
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

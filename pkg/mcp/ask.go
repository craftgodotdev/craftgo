package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

var (
	// ErrDeclined is the error of [Ask] when the user declines the question or dismisses it, a 409.
	ErrDeclined error = refusal{http.StatusConflict, "the user declined"}
	// ErrCannotAsk is the error of [Ask] when the client cannot put a form to its user, a 412: its
	// protocol version is from before 2026-07-28, or it does not offer elicitation.
	ErrCannotAsk error = refusal{http.StatusPreconditionFailed, "this needs the user's answer, and their client cannot ask them"}
)

// Ask puts message to the user behind the tool call whose logic runs under ctx, and returns nil once
// they agree. form points to a value of the type the tool's `ask` names: the user fills it in, and Ask
// sets it to their answer. A nil form asks for a plain yes or no, in any tool.
//
// The logic returns the error of Ask as it is. Without an answer the run ends there: the client asks
// the user and makes the call again, and the logic runs again from its start, now with the answer.
// So whatever must not happen twice comes after Ask. An answer holds for its message and form alone:
// message names what the user agrees to, such as an amount, and nothing that another run would word
// otherwise, such as the time. A call puts one question, from one goroutine at a time. An answer the
// form cannot take has the client ask again, with the reason.
func Ask(ctx context.Context, message string, form any) error {
	c, ok := ctx.Value(toolCallKey{}).(*toolCall)
	if !ok {
		return errors.New("mcp: Ask was called without the context of a tool call")
	}
	schema := yesOrNo
	if form != nil {
		if schema = c.form; schema == nil {
			return fmt.Errorf("mcp: Ask was given a form in tool %s, which has no `ask`", c.tool)
		}
		if err := schema.fits(form); err != nil {
			return fmt.Errorf("mcp: Ask was given a %T in tool %s, not the form its `ask` names: %w", form, c.tool, err)
		}
	}
	if !c.clientAsks() {
		return ErrCannotAsk
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(schema.text+message)))
	if c.answered != "" && c.answered != id {
		return fmt.Errorf("mcp: Ask put two questions in one call of tool %s, and a client sends the answer to the last one alone", c.tool)
	}
	switch action, content := c.answer(id); action {
	case "accept":
		err := schema.fill(form, content)
		if err == nil {
			c.answered = id
			return nil
		}
		message += "\n\n" + err.Error()
	case "decline", "cancel":
		c.answered = id
		return ErrDeclined
	}
	return &asked{c, sdk.InputRequestMap{id: &sdk.ElicitParams{
		Mode:            "form",
		Message:         message,
		RequestedSchema: json.RawMessage(schema.text),
	}}}
}

// asked is the error of a run that ends for the user to be asked.
type asked struct {
	call      *toolCall
	questions sdk.InputRequestMap
}

func (*asked) Error() string   { return "waiting for the user's answer" }
func (*asked) HTTPStatus() int { return http.StatusAccepted }

// WriteResponseHeaders, which [server.WriteError] calls on the error it writes, tells the call that e
// is its answer. A middleware's writer may hide the one whose Failed would tell as much.
func (e *asked) WriteResponseHeaders(http.ResponseWriter) { e.call.asked.Store(e) }

// toolCall is a call of a tool as [Ask] sees it.
type toolCall struct {
	tool     string
	form     *formSchema // nil without `ask`
	req      *sdk.CallToolRequest
	message  []byte                // the JSON of req
	answered string                // the id of the question this run has the answer to
	asked    atomic.Pointer[asked] // the question the handler answers with, maybe after a middleware gave up on it
}

type toolCallKey struct{}

// clientAsks reports whether the client can put a form to its user and call again with the answer.
func (c *toolCall) clientAsks() bool {
	capabilities := c.req.ClientCapabilities()
	if c.req.ProtocolVersion() < "2026-07-28" || capabilities == nil || capabilities.Elicitation == nil {
		return false
	}
	// A client that names no mode offers forms.
	return capabilities.Elicitation.Form != nil || capabilities.Elicitation.URL == nil
}

// answer returns what the client sent back for question id: accept with the content of the form,
// decline, cancel, or nothing. It reads the message, as req holds each number as a float64.
func (c *toolCall) answer(id string) (action string, content map[string]json.RawMessage) {
	var message struct {
		Params struct{ InputResponses map[string]json.RawMessage }
	}
	// Like the SDK, a Decoder takes the first value of a body.
	_ = json.NewDecoder(bytes.NewReader(c.message)).Decode(&message)
	var response struct {
		Action  string
		Content map[string]json.RawMessage
	}
	_ = json.Unmarshal(message.Params.InputResponses[id], &response)
	return response.Action, response.Content
}

// formSchema is the JSON Schema of a form, an object of single values.
type formSchema struct {
	text       string
	Properties map[string]struct{ Default json.RawMessage }
	Required   []string
}

// yesOrNo is the form of a question with nothing to fill in.
var yesOrNo = &formSchema{text: `{"type":"object","properties":{}}`}

// fits returns why form is not what the names of s can be read into, or nil.
func (s *formSchema) fits(form any) error {
	v := reflect.ValueOf(form)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return errors.New("want a pointer to a struct, not nil")
	}
	names := map[string]any{}
	for name := range s.Properties {
		names[name] = nil
	}
	object, err := json.Marshal(names)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(object))
	dec.DisallowUnknownFields()
	return dec.Decode(reflect.New(v.Elem().Type()).Interface())
}

// fill sets form to content, or returns what is wrong with content and leaves form as it is. A name
// the user left out has its default; one that s has not is the client's own.
func (s *formSchema) fill(form any, content map[string]json.RawMessage) error {
	if form == nil {
		return nil
	}
	object := map[string]json.RawMessage{}
	for name, property := range s.Properties {
		for _, value := range []json.RawMessage{property.Default, content[name]} {
			if value != nil && string(value) != "null" {
				object[name] = value
			}
		}
	}
	for _, name := range s.Required {
		if object[name] == nil {
			return server.MissingMember(name)
		}
	}
	body, err := json.Marshal(object)
	if err != nil {
		return err
	}
	filled := reflect.New(reflect.TypeOf(form).Elem())
	if err := server.JSON().Decode(bytes.NewReader(body), filled.Interface()); err != nil {
		return err
	}
	if v, ok := filled.Interface().(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return err
		}
	}
	reflect.ValueOf(form).Elem().Set(filled.Elem())
	return nil
}

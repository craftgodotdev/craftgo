package lsp

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/semantic"
)

const eventsDSL = `package orders

type OrderPlacedPayload {
	orderId string
}

@doc("Emitted once an order is accepted.")
event OrderPlaced {
	payload OrderPlacedPayload
}

service OrderService {
	get Fetch /orders { response OrderPlacedPayload }

	post Place /orders {
		request  OrderPlacedPayload
		response OrderPlacedPayload
	}
}
`

func TestHoverOnMemberKeywords(t *testing.T) {
	cases := map[string]string{
		"event":    "a contract this design declares",
		"payload":  "the type an event contract carries",
		"request":  "binds and validates",
		"response": "the framework encodes it",
	}
	for needle, want := range cases {
		t.Run(needle, func(t *testing.T) {
			got := mustHoverAt(t, "t.craftgo", eventsDSL, needle)
			if !strings.Contains(got, want) {
				t.Errorf("hover on %q = %q, want it to mention %q", needle, got, want)
			}
		})
	}
}

// A decorator zone takes the level of the event or method below it.
func TestDecoratorSiteLevelFollowsTheDeclaration(t *testing.T) {
	view := parseSnapshot("t.craftgo", eventsDSL)
	for _, c := range []struct {
		needle string
		want   semantic.Level
	}{
		{"event", semantic.LvlEvent},
		{"post", semantic.LvlMethod},
	} {
		pos := findToken(t, view, c.needle)
		above := protocol.Position{Line: pos.Line - 1, Character: 0}
		if got := guessLevel(view, view.cursorAt(above)); got != c.want {
			t.Errorf("level above %q = %s, want %s", c.needle, got.Name(), c.want.Name())
		}
	}
}

// The outline lists an event with its payload type, beside the service.
func TestDocumentSymbolsListContracts(t *testing.T) {
	view := parseSnapshot("t.craftgo", eventsDSL)
	details := map[string]string{}
	for _, sym := range documentSymbols(view) {
		details[sym.Name] = sym.Detail
	}
	if got := details["OrderPlaced"]; got != "event OrderPlaced (OrderPlacedPayload)" {
		t.Errorf("event symbol detail = %q", got)
	}
	if _, ok := details["OrderService"]; !ok {
		t.Error("the service symbol is missing")
	}
}

// An event's decorator zone offers @contract and no method-only decorator.
func TestEventDecoratorCompletions(t *testing.T) {
	src := `package orders

type P { id string }

@
event OrderPlaced {
	payload P
}
`
	view := parseSnapshot("t.craftgo", src)
	pos := findToken(t, view, "@")
	pos.Character++
	have := map[string]bool{}
	for _, item := range (&request{parsed: &view}).decoratorCompletions(view.cursorAt(pos), "") {
		have[item.Label] = true
	}
	for _, want := range []string{"contract", "doc"} {
		if !have[want] {
			t.Errorf("event completions missing @%s: %v", want, have)
		}
	}
	if have["timeout"] {
		t.Error("event completions must not offer the method-only @timeout")
	}
	for _, gone := range []string{"consumerGroup", "consumeMiddlewares"} {
		if have[gone] {
			t.Errorf("event completions still offer @%s", gone)
		}
	}
}

// Inside the body of an event, a method or a tool, whose members take no
// decorators, `@` offers none.
func TestNoDecoratorCompletionsInsideABodyOfClauses(t *testing.T) {
	for label, src := range map[string]string{
		"event body":  "package x\nevent Created {\n\t@|\n\tpayload P\n}\ntype P { a string }\n",
		"method body": "package x\ntype P { a string }\nservice S {\n\tget G /g {\n\t\t@|\n\t\trequest P\n\t}\n}\n",
		"tool body":   "package x\ntype P { a string }\nmcp M {\n\ttool G {\n\t\t@|\n\t\trequest P\n\t}\n}\n",
	} {
		t.Run(label, func(t *testing.T) {
			if items := mustCompletionsAtCursor(t, src); len(items) != 0 {
				t.Errorf("decorators offered: %v", labelSet(items))
			}
		})
	}
}

// A field named `event` gets no keyword hover, and its type is still a type
// position.
func TestMemberKeywordsStayFieldNamesInsideATypeBody(t *testing.T) {
	src := `package p

type MyType { id string }

type Holder {
	event   MyType
	payload string
}
`
	view := parseSnapshot("t.craftgo", src)

	// Hover on the field named `event` must not show the keyword doc.
	pos := findToken(t, view, "event")
	idx, tok := tokenUnder(view, pos)
	if hov := hoverForToken(view, idx, tok); hov != nil && strings.Contains(hov.Contents.Value, "a contract this design declares") {
		t.Errorf("a field named `event` showed the event keyword doc: %q", hov.Contents.Value)
	}

	// The field's type is a type position.
	var typeIdx int
	for i, tk := range view.tokens {
		if tk.Text == "MyType" && i > idx {
			typeIdx = i
			break
		}
	}
	if typeIdx == 0 {
		t.Fatal("no MyType token after the field name")
	}
	if lookupKindAt(view, typeIdx) != semantic.TypeRefDecls {
		t.Error("the type of a field named `event` must resolve as a type reference")
	}
}

// An event's payload is a type position; the event's own name names the event.
func TestPayloadRefIsATypePosition(t *testing.T) {
	view := parseSnapshot("t.craftgo", eventsDSL)
	at := func(text string, nth int) int {
		t.Helper()
		var seen int
		for i, tok := range view.tokens {
			if tok.Text != text {
				continue
			}
			seen++
			if seen == nth {
				return i
			}
		}
		t.Fatalf("token %q #%d not found", text, nth)
		return 0
	}
	if lookupKindAt(view, at("OrderPlacedPayload", 2)) != semantic.TypeRefDecls { // the event's payload
		t.Error("a payload reference must resolve as a type reference")
	}
	if lookupKindAt(view, at("OrderPlaced", 1)) != semantic.EventDecls {
		t.Error("an event's own name must resolve as the event")
	}
}

// Hovering a removed decorator shows its migration note.
func TestHoverOnARemovedDecorator(t *testing.T) {
	src := `package orders

type P { id string }

@key(id)
event OrderPlaced {
	payload P
}
`
	v := mustHoverAt(t, "t.craftgo", src, "key")
	for _, want := range []string{"removed", "WithKey"} {
		if !strings.Contains(v, want) {
			t.Errorf("hover does not mention %q: %s", want, v)
		}
	}
}

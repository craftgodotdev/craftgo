package format

import (
	"bytes"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
)

// An mcp block and its extend format to themselves, comments included.
func TestFormatMCPBlockIsStable(t *testing.T) {
	src := `package assistant

// About the block.
@prefix("/mcp")
@doc("d") // why
mcp Assistant { // after the brace
	// first

	// Finds a free slot.
	@doc("x")
	@readOnly
	tool FindSlots { // after the tool
		// above request
		request  FindSlotsReq // after request
		response FindSlotsRes
		// last in the tool
	}

	// between

	tool Ping {} // after Ping
	// last in the block
}

// About the extend.
@closedWorld
// above the keyword
extend mcp Assistant {
	tool BookSlot {
		request  BookSlotReq
	}
}
`
	formatExact(t, src, src)
}

// A one-line tool expands to canonical form.
func TestFormatExpandsCompactTool(t *testing.T) {
	src := "package p\nmcp   A { tool   X { request R response S } }\n"
	formatExact(t, src, "package p\n\nmcp A {\n\ttool X {\n\t\trequest  R\n\t\tresponse S\n\t}\n}\n")
}

// The form of a tool stands between its request and its response, its type in
// their column, and the comments between the clauses stay where they are.
func TestFormatAsk(t *testing.T) {
	src := `package p

mcp A {
	tool X { // after the tool
		// above request
		request  R // after request
		// above ask

		ask      forms.Refund<Reason, map<string, int>[]> // after ask

		// above response
		response S
		// last
	}

	tool Y {
		ask      F
	}
}
`
	formatExact(t, src, src)
	formatExact(t, "package p\nmcp A { tool X { response S ask   F request R } tool Y { ask\nF } }\n",
		"package p\n\nmcp A {\n\ttool X {\n\t\trequest  R\n\t\task      F\n\t\tresponse S\n\t}\n\ttool Y {\n\t\task      F\n\t}\n}\n")
}

// A prompt prints as a tool does, beside one.
func TestFormatPrompt(t *testing.T) {
	src := `package p

mcp A {
	tool X {}

	// Finds a gift.
	@doc("d") // why
	prompt GiftIdeas { // after the prompt
		request  GiftIdeasReq // after request
		// above response
		response shared.Markdown
	}
	prompt Empty {} // after Empty
}

extend mcp A {
	prompt More {
		response shared.Markdown
	}
}
`
	formatExact(t, src, src)
	formatExact(t, "package p\nmcp A { prompt  G { response S request R } @hidden prompt H {} }\n",
		"package p\n\nmcp A {\n\tprompt G {\n\t\trequest  R\n\t\tresponse S\n\t}\n\t@hidden\n\tprompt H {}\n}\n")
}

// A resource prints as a method does, its path after its name.
func TestFormatResource(t *testing.T) {
	src := `package p

mcp A {
	tool X {}

	// One product.
	@doc("d") // why
	resource Product /products/{id} { // after the resource
		request  ProductKey // after request
		// above response
		response catalog.Product
	}
	resource Policy {} // after Policy
}

extend mcp A {
	resource Root / {
		response catalog.Product
	}
}
`
	formatExact(t, src, src)
	formatExact(t, "package p\nmcp A { resource  P   /p/{id}/x\n{ response S request R } @hidden resource Q {} }\n",
		"package p\n\nmcp A {\n\tresource P /p/{id}/x {\n\t\trequest  R\n\t\tresponse S\n\t}\n\t@hidden\n\tresource Q {}\n}\n")
}

// A comment beside a clause that would print elsewhere keeps the file as it is.
func TestFormatRefusesToReorderACommentedAsk(t *testing.T) {
	for clauses, want := range map[string]string{
		"ask F // c\n\t\trequest R":                      `t.craftgo:5:9: formatting would move the comment "c"`,
		"response R\n\t\task F // c":                     `t.craftgo:6:9: formatting would move the comment "c"`,
		"// c\n\t\task F\n\t\trequest R":                 `t.craftgo:5:3: formatting would move the comment "c"`,
		"ask F\n\t\t// c\n\t\trequest R":                 `t.craftgo:6:3: formatting would move the comment "c"`,
		"response R\n\t\t// c\n\t\task F":                `t.craftgo:6:3: formatting would move the comment "c"`,
		"request Q\n\t\t// c\n\t\tresponse R\n\t\task F": `t.craftgo:6:3: formatting would move the comment "c"`,
	} {
		src := "package p\n\nmcp A {\n\ttool X {\n\t\t" + clauses + "\n\t}\n}\n"
		if out, diags := Format("t.craftgo", src); out != src || len(diags) != 1 || diags[0].Error() != want {
			t.Errorf("%q: got %q, %v, want it unchanged with %s", clauses, out, diags, want)
		}
	}
}

// Without an ask, a comment above both clauses stays there, whichever is first.
func TestFormatReordersClausesBelowAComment(t *testing.T) {
	for _, member := range []string{"service A {\n\tget X /x {", "mcp A {\n\ttool X {"} {
		formatExact(t, "package p\n\n"+member+"\n\t\t// c\n\t\tresponse S\n\t\trequest R\n\t}\n}\n",
			"package p\n\n"+member+"\n\t\t// c\n\n\t\trequest  R\n\t\tresponse S\n\t}\n}\n")
	}
}

// The words of an mcp block print as any other name where they are one.
func TestFormatNamesSpeltLikeBlockWords(t *testing.T) {
	const src = `package WORD

@tags(WORD)
@WORD
service WORD { get WORD /WORD/{WORD} { request WORD response WORD.WORD } }
mcp WORD { @WORD(WORD: WORD) tool WORD { request WORD ask WORD response WORD.WORD }
prompt WORD { request WORD response WORD.WORD }
resource WORD /WORD/{WORD} { request WORD response WORD.WORD } }
extend mcp WORD { tool X { request
WORD<WORD, WORD.WORD> ask
WORD.WORD } prompt Y { response
WORD } resource Z { response
WORD } }
enum WORD { WORD
WORD = 1 }
type WORD<WORD, X> { WORD WORD
WORD
WORD.WORD
long_name WORD[]? @default(WORD) }
error NotFound WORD { WORD map<string, WORD.WORD> }
event WORD { payload WORD[] }
scalar WORD string
middleware WORD
`
	named := func(name string) string { return strings.ReplaceAll(src, "WORD", name) }
	for _, word := range []string{"mcp", "tool", "prompt", "resource", "ask"} {
		other := "stuvwxyz"[:len(word)]
		want := strings.ReplaceAll(formatStable(t, named(other)), other, word)
		formatExact(t, named(word), want)
	}
}

// A block prints the word it was declared with; an empty one gives
// [checkOutput] no member to notice another by.
func TestPrintBlockKeyword(t *testing.T) {
	for want, d := range map[string]*ast.ServiceDecl{
		"service A {\n}":        {Name: "A"},
		"extend service A {\n}": {Name: "A", Extend: true},
		"mcp A {\n}":            {Name: "A", MCP: true},
		"extend mcp A {\n}":     {Name: "A", MCP: true, Extend: true},
	} {
		var buf bytes.Buffer
		(&Printer{w: &buf}).Decl(d)
		if got := buf.String(); got != want {
			t.Errorf("printed %q, want %q", got, want)
		}
	}
}

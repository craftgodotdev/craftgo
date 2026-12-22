package format

import (
	"bytes"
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

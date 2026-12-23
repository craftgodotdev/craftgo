package lsp

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// blockForms spell a design once with a service and once with an mcp block:
// BLOCK is the word of the block, MEMBER what declares a member of it, WORD that
// member's word, UPPER the word in upper case and OTHER the other block's.
var blockForms = []*strings.Replacer{
	strings.NewReplacer("BLOCK", "service", "MEMBER", "post", "WORD", "post", "UPPER", "POST", "OTHER", "tool"),
	strings.NewReplacer("BLOCK", "mcp", "MEMBER", `@doc("d") tool`, "WORD", "tool", "UPPER", "TOOL", "OTHER", "post"),
}

// renameAt answers `textDocument/rename` at the cursor mark of marked, as
// [openMarked] opens it, with the new text of each file it edits, by base name.
func renameAt(t *testing.T, path, marked, name string) (map[string]string, error) {
	t.Helper()
	s, u, pos := openMarked(t, path, marked)
	res, err := callHandler(t, s, protocol.MethodTextDocumentRename, protocol.RenameParams{TextDocumentPositionParams: docAt(u, pos), NewName: name})
	edit, _ := res.(*protocol.WorkspaceEdit)
	if edit == nil {
		return nil, err
	}
	after := map[string]string{}
	for file, edits := range edit.Changes {
		p := uriToPath(string(file))
		after[filepath.Base(p)] = edited(readFileT(t, p), edits)
	}
	return after, err
}

// edited returns src with edits made, which stand in source order.
func edited(src string, edits []protocol.TextEdit) string {
	for _, e := range slices.Backward(edits) {
		start, end := e.Range.Start, e.Range.End
		src = src[:offsetFromLSP(src, start.Line, start.Character)] + e.NewText + src[offsetFromLSP(src, end.Line, end.Character):]
	}
	return src
}

// A block, and a type its members name, is found and renamed in every file that
// names it, from an extend header too.
func TestABlockAcrossFiles(t *testing.T) {
	for _, form := range blockForms {
		files := map[string]string{
			"types.craftgo": "package shop\n\ntype Req { id string }\n",
			"desk.craftgo":  form.Replace("package shop\n\nBLOCK Desk {\n\tMEMBER Track { request Req }\n}\n"),
			"late.craftgo":  form.Replace("package shop\n\nextend BLOCK Desk {\n\tMEMBER Late { request Req }\n}\n"),
		}
		design := designProject(t, files)
		for _, c := range []struct{ file, name, declared string }{
			{"desk.craftgo", "Desk", "desk.craftgo"},
			{"late.craftgo", "Desk", "desk.craftgo"},
			{"types.craftgo", "Req", "types.craftgo"},
			{"desk.craftgo", "Req", "types.craftgo"},
		} {
			path, marked := filepath.Join(design, c.file), strings.Replace(files[c.file], c.name, cursorMark+c.name, 1)
			locs := definitionAt(t, path, marked)
			if len(locs) != 1 || filepath.Base(uriToPath(string(locs[0].URI))) != c.declared {
				t.Errorf("%q: definition = %+v, want one in %s", marked, locs, c.declared)
			}
			want := map[string]string{}
			for file, src := range files {
				if strings.Contains(src, c.name) {
					want[file] = strings.ReplaceAll(src, c.name, "Renamed")
				}
			}
			if got, err := renameAt(t, path, marked, "Renamed"); err != nil || !maps.Equal(got, want) {
				t.Errorf("%q: renamed to %q, %v, want %q", marked, got, err, want)
			}
		}
	}
}

// A word of an mcp block says what it means there, in an `extend mcp` too; a
// service's clauses keep their own text, under an `extend` without its word too.
func TestHoverOnTheWordsOfAnMCPBlock(t *testing.T) {
	const src = "package x\n\ntype Req { id string }\n\nservice S { get A /a { request Req } }\n\n" +
		"mcp M {\n\ttool T {\n\t\trequest Req\n\t\tresponse Req\n\t}\n}\n\nextend mcp M { tool U { response Req } }\n\n" +
		"extend S { get B /b { response Req } }\n"
	for at, want := range map[string]string{
		"|mcp M {\n":       "Model Context Protocol",
		"|tool T":          "by its snake_case name",
		"|request Req\n":   "the arguments the AI gives the tool",
		"|response Req\n":  "the AI gets its JSON as text",
		"extend |mcp":      "Model Context Protocol",
		"U { |response":    "the AI gets its JSON as text",
		"A /a { |request":  "the type a method binds and validates",
		"B /b { |response": "the type a method returns",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); !strings.Contains(got, want) {
			t.Errorf("hover at %q = %q, want it to mention %q", at, got, want)
		}
	}
}

// A tool's name shows the name, the `@doc` and the deprecation an AI client is
// told, never a comment, whatever else is spelt like it; a method's name shows
// nothing.
func TestHoverOnATool(t *testing.T) {
	const src = "package x\n\ntype Req { id string }\n\nservice S { get Fetch /f {} }\n\n" +
		"mcp M {\n\t// Not told.\n\t@doc(\"Lists them.\")\n\ttool ListSKUs { request Req }\n\n\t// Not told.\n\ttool string {}\n}\n\n" +
		"@deprecated(\"Call list_skus.\")\nextend mcp M {\n\t@doc(\"Another.\")\n\ttool Req {}\n\n\ttool {}\n}\n"
	for at, want := range map[string]string{
		"tool List|SKUs": "**`list_skus`** - Lists them.",
		"tool str|ing":   "**`string`**",
		"tool R|eq":      "**`req`** - Another.\n\nDeprecated: Call list_skus.",
		"request R|eq":   "```craftgo\ntype Req\n```",
		"get Fe|tch":     "",
		"tool |{":        "",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); got != want {
			t.Errorf("hover at %q = %q, want %q", at, got, want)
		}
	}
}

// The outline spells a block with its own word and lists its tools.
func TestOutlineOfAnMCPBlock(t *testing.T) {
	view := parseSnapshot("t.craftgo", "package x\n\nmcp Desk {\n\ttool Track { request Req response Resp }\n\ttool Ask {}\n}\n\nextend mcp Desk {}\n")
	var got []string
	for _, sym := range documentSymbols(view) {
		got = append(got, fmt.Sprintf("%s: %s", sym.Kind, sym.Detail))
		for _, tool := range sym.Children {
			got = append(got, fmt.Sprintf("%s: %s", tool.Kind, tool.Detail))
		}
	}
	want := []string{"Interface: mcp Desk", "Method: tool Track (Req → Resp)", "Method: tool Ask", "Interface: extend mcp Desk"}
	if !slices.Equal(got, want) {
		t.Errorf("outline = %q, want %q", got, want)
	}
}

// The outline of a tool shows its form between its request and its response,
// and nothing for a clause without its type.
func TestOutlineOfAnAsk(t *testing.T) {
	view := parseSnapshot("t.craftgo", "package x\n\nmcp Desk {\n\ttool Refund { request Req response Order ask forms.Refund }\n"+
		"\ttool Close { ask Sure }\n\ttool Open { ask Sure response Resp }\n\ttool Half { request Req ask }\n}\n")
	var got []string
	for _, tool := range documentSymbols(view)[0].Children {
		got = append(got, tool.Detail)
	}
	want := []string{"tool Refund (Req ask forms.Refund → Order)", "tool Close (ask Sure)", "tool Open (ask Sure → Resp)", "tool Half (Req)"}
	if !slices.Equal(got, want) {
		t.Errorf("outline = %q, want %q", got, want)
	}
}

// A buffer being typed has as many syntax errors, the same outline and the same
// references with an mcp block as with a service in its place.
func TestHalfTypedBlocksReadAlike(t *testing.T) {
	const (
		head  = "package x\n\ntype Req {\n\tid string\n}\n\n"
		block = "BLOCK B {\n\tMEMBER T { request Req }\n}\n"
	)
	for label, src := range map[string]string{
		"stray brace above":           "}\n\n" + block,
		"type open above":             "type Open {\n\ta string\n\n" + block,
		"event open above":            "event Ev {\n\tpayload Req\n\n" + block,
		"service open above":          "service S {\n\tget A /z {}\n\n" + block,
		"method open above":           "service S {\n\tget A /z {\n\n}\n\n" + block,
		"no name":                     "BLOCK {\n}\n",
		"word alone":                  "BLOCK",
		"word above a type":           "BLOCK\n\ntype Z { a Req }\n",
		"extend alone":                "extend BLOCK\n",
		"extend above a type":         "extend BLOCK\n\ntype Z { a Req }\n",
		"extend without a name":       "extend BLOCK {\n}\n",
		"member alone":                "BLOCK B {\n\tWORD\n}\n",
		"member without a name":       "BLOCK B {\n\tMEMBER {\n\t\trequest Req\n\t}\n}\n",
		"member half typed":           "BLOCK B {\n\tpo\n}\n",
		"member above a member":       "BLOCK B {\n\tWORD\n\tMEMBER T { request Req }\n}\n",
		"member open above a member":  "BLOCK B {\n\tMEMBER A {\n\t\trequest Req\n\tMEMBER T { request Req }\n}\n",
		"block open above a type":     "BLOCK B {\n\tMEMBER T { request Req }\n\ntype Z { a Req }\n",
		"upper-case member":           "BLOCK B {\n\tUPPER T { request Req }\n}\n",
		"member of the other block":   "BLOCK B {\n\tOTHER T { request Req }\n}\n",
		"request without its type":    "BLOCK B {\n\tMEMBER T {\n\t\trequest\n\t}\n\tMEMBER U { request Req }\n}\n",
		"clause cut in the middle":    "BLOCK B {\n\tMEMBER T {\n\t\trequ\n\t}\n\tMEMBER U { request Req }\n}\n",
		"decorator without arguments": "@middlewares(\nBLOCK B {\n\tMEMBER T { request Req }\n}\n",
	} {
		t.Run(label, func(t *testing.T) {
			var got []string
			for _, form := range blockForms {
				src := form.Replace(head + src)
				broken := 0
				for _, d := range bufferDiagnostics(src) {
					if code, _ := d.Code.(string); strings.HasPrefix(code, "syntax/") {
						broken++
					}
				}
				var names []string
				for _, sym := range documentSymbols(parseSnapshot("t.craftgo", src)) {
					names = append(names, sym.Name)
					for _, member := range sym.Children {
						names = append(names, sym.Name+"."+member.Name)
					}
				}
				s, u, pos := openMarked(t, "", strings.Replace(src, "Req", cursorMark+"Req", 1))
				uses, err := callHandler(t, s, protocol.MethodTextDocumentReferences, protocol.ReferenceParams{TextDocumentPositionParams: docAt(u, pos)})
				if err != nil {
					t.Fatal(err)
				}
				if broken == 0 {
					t.Errorf("%q has no syntax error", src)
				}
				got = append(got, fmt.Sprintf("%d syntax errors, symbols %q, Req named %d times", broken, names, len(uses.([]protocol.Location))))
			}
			if got[0] != got[1] {
				t.Errorf("with a service: %s\nwith an mcp block: %s", got[0], got[1])
			}
		})
	}
}

// `mcp` and `tool` still name what a design names: a package, a field, an enum
// value, a service, beside an mcp block too.
func TestMCPWordsStayNames(t *testing.T) {
	const desk = "package mcp\n\nmcp Desk {\n\t@doc(\"d\")\n\ttool Track {\n\t\trequest tool.Item\n\t\tresponse\n\t\ttool.Item\n\t}\n}\n\n" +
		"service mcp { get A /mcp/{tool} { request Q } }\n\nextend service mcp { get B /tool {} }\n\n" +
		"type Q {\n\ttool string\n\tmcp tool.Item @query\n}\n\nenum E {\n\tmcp\n\ttool\n}\n"
	view := parseSnapshot("t.craftgo", desk)
	for _, c := range []struct {
		text string
		nth  int
		want semantic.DeclKind
	}{
		{"mcp", 1, 0}, {"Desk", 1, semantic.MCPDecls}, {"tool", 2, semantic.TypeRefDecls}, {"tool", 3, semantic.TypeRefDecls},
		{"mcp", 3, semantic.ServiceDecls}, {"tool", 4, 0}, {"mcp", 5, semantic.ServiceDecls},
		{"tool", 6, 0}, {"mcp", 6, 0}, {"tool", 7, semantic.TypeRefDecls}, {"mcp", 7, 0}, {"tool", 8, 0},
	} {
		if got := lookupKindAt(view, nthToken(t, view, c.text, c.nth)); got != c.want {
			t.Errorf("%s #%d resolves among %v, want %v", c.text, c.nth, got, c.want)
		}
	}
	if diags := bufferDiagnostics("package x\n\nscalar mcp string\n"); len(diags) != 1 || !strings.Contains(diags[0].Message, `"Mcp"`) {
		t.Errorf("diagnostics of a scalar mcp = %+v, want one that asks for Mcp", diags)
	}
}

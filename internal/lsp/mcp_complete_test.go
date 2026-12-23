package lsp

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// labelsAt returns the labels completion offers at the cursor mark of marked, in
// order, as [openMarked] opens it.
func labelsAt(t *testing.T, path, marked string) []string {
	t.Helper()
	s, u, pos := openMarked(t, path, marked)
	var out []string
	for _, it := range completionItems(t, s, u, pos) {
		out = append(out, it.Label)
	}
	return out
}

// nameable returns, sorted, the types, enums and scalars of decls, the text of
// package shared with one declaration on a line, that src, the file at path, can
// name at NAME: those analysis has no diagnostic of code for.
func nameable(t *testing.T, path, src, decls, code string) []string {
	t.Helper()
	var names []string
	for line := range strings.Lines(decls) {
		word := strings.Fields(line)
		if len(word) == 0 || !slices.Contains([]string{"type", "enum", "scalar"}, word[0]) {
			continue
		}
		name, _, generic := strings.Cut(word[1], "<")
		ref := "shared." + name
		if generic {
			ref += "<string>"
		}
		diags := newTestServer().loadProject(path, strings.Replace(src, "NAME", ref, 1)).diags
		if !slices.ContainsFunc(diags, func(d lexer.Diagnostic) bool { return d.Code == code }) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// inShared returns names, of package shared, as another package spells them.
func inShared(names []string) []string {
	var out []string
	for _, name := range names {
		out = append(out, "shared."+name)
	}
	return out
}

// Where a clause starts each body offers the clauses it takes: `ask` in a tool
// alone, whatever stands around the cursor.
func TestCompletionOfTheClausesOfAMember(t *testing.T) {
	method, tool := []string{"request", "response"}, []string{"request", "ask", "response"}
	for body, want := range map[string][]string{
		"mcp M {\n\ttool T {|}\n}\n":                                                       tool,
		"mcp M {\n\ttool T { |":                                                            tool,
		"mcp M {\n\ttool T {\n\t\trequest Address\n\t\t|\n\t}\n}\n":                        tool,
		"mcp M {\n\ttool T {\n\t\trequest Address\n\t\ta|\n\t\tresponse Address\n\t}\n}\n": tool,
		"mcp M {\n\ttool T { ask Address | }\n}\n":                                         tool,
		"mcp M {\n\ttool T { ask| }\n}\n":                                                  tool,
		"extend mcp M {\n\tprompt P {}\n\ttool T {\n\t\t|":                                 tool,
		"mcp M {\n\ttool A {\n\t\trequest Address\n\ttool T {\n\t\t|\n\t}\n}\n":            tool,
		"mcp M {\n\tTOOL T { | }\n}\n":                                                     tool,
		"service S {\n\tget A /a { | }\n}\n\nmcp M { tool T {} }\n":                        method,
		"mcp M {\n\ttool T {}\n\tprompt P { | }\n}\n":                                      method,
		"mcp M {\n\ttool T {}\n}\n\nmcp N {\n\tnone T { | }\n}\n":                          method,
	} {
		if got := labelsAt(t, "", typeSlotFixtures+body); !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", body, got, want)
		}
	}
}

// formTypes are types a form can be and types it cannot, in package shared.
const formTypes = `package shared

enum Why { Broken  Late }
enum Level { One = 1 }
scalar Note string
scalar Blob bytes
type Empty {}
type Values { text string  many int?  ok bool  at datetime  why Why  note Note? @json("n") }
type Mixed { Values  id int64 @body }
type Box<T> { v T }
type Boxed { Box<Note> }
type Twice { Box<Note[]> }
type Deep { box Values }
type Many { ids int[] }
type Lookup { by map<string, int> }
type Raw { blob Blob }
type Sum { hash bytes }
type Baked { session cookie }
type Ghost { of Nothing }
type Free { v any }
type Numbered { level Level }
type Secret { Values  pin string @sensitive }
type Bound { q string @query }
type Upload { doc file }
error NotFound Gone
`

// `ask |` offers a type exactly when the analyser takes it for a form, bare in
// its package and after its package's name, and no declaration of another kind.
func TestCompletionAfterAskOffersForms(t *testing.T) {
	design := designProject(t, map[string]string{"shared/s.craftgo": formTypes})
	path := filepath.Join(design, "shop", "a.craftgo")
	const head, tail = "package shop\n\nmcp M {\n\t@doc(\"d\")\n\ttool T { ask ", " }\n}\n"
	local := nameable(t, path, head+"NAME"+tail, formTypes, semantic.CodeToolForm)
	if len(local) != 6 {
		t.Fatalf("forms = %q, want six of them", local)
	}
	for _, slot := range []string{"|", "|Val", "Val|", "shared|"} {
		if got, want := labelsAt(t, path, head+slot+tail), append(inShared(local), "shared"); !slices.Equal(got, want) {
			t.Errorf("ask %s offers %q, want %q", slot, got, want)
		}
	}
	for _, slot := range []string{"shared.|", "shared.V|", "shared.|Values"} {
		if got := labelsAt(t, path, head+slot+tail); !slices.Equal(got, local) {
			t.Errorf("ask %s offers %q, want %q", slot, got, local)
		}
	}
}

// The slot after `ask` is one in a body being typed too, below a clause without
// its type as well, which alone takes any type.
func TestCompletionAfterAskInABrokenBody(t *testing.T) {
	const decls = "package x\n\ntype Many { ids int[] }\ntype Form { id string }\n\n"
	forms, types := []string{"Form"}, []string{"Form", "Many"}
	for body, want := range map[string][]string{
		"mcp M {\n\ttool T {\n\t\task |":                                       forms,
		"mcp M {\n\ttool T {\n\t\task |\n\t\tresponse Many\n\t}\n}\n":          forms,
		"mcp M {\n\ttool T {\n\t\trequest\n\t\task |\n\t}\n}\n":                forms,
		"mcp M {\n\ttool T {\n\t\trequest shared.\n\t\task |\n\t}\n}\n":        forms,
		"mcp M {\n\ttool T {\n\t\trequest\n\t\task Fo|\n\t}\n}\n":              forms,
		"mcp M {\n\ttool T {\n\t\trequest Many\n\t\task |\n\ttool U {}\n}\n":   forms,
		"mcp M {\n\ttool T {\n\t\trequest |\n\t\task Form\n\t}\n}\n":           types,
		"mcp M {\n\ttool T {\n\t\task Form\n\t\tresponse |\n\t}\n}\n":          types,
		"service S {\n\tget A /a {\n\t\trequest\n\t\task |\n\t}\n}\n":          {"request", "response"},
		"mcp M {\n\tprompt P {\n\t\trequest\n\t\task |\n\t}\n}\n":              {"request", "response"},
		"mcp M {\n\ttool T {\n\t\trequest ask |\n\t}\n}\n":                     {"request", "ask", "response"},
		"mcp M {\n\ttool T {\n\t\trequest\n\t\tform |\n\t}\n}\n":               {"request", "ask", "response"},
		"mcp M {\n\ttool T {\n\t\trequest Form\n\t\tresponse Form |\n\t}\n}\n": {"request", "ask", "response"},
	} {
		if got := labelsAt(t, "", decls+body); !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", body, got, want)
		}
	}
}

// placeholders matches a placeholder of a snippet, and in its group the text.
var placeholders = regexp.MustCompile(`\$\{\d+:([^{}]*)\}`)

// The snippets of the words of an mcp block and of its clauses, their
// placeholders left as they are, are a member and a clause the parser takes.
func TestSnippetsOfAnMCPBlockParse(t *testing.T) {
	block := func(member string) string { return "package x\n\nmcp M {\n" + member + "\n}\n" }
	tool := func(clause string) string { return block("\ttool T {\n" + clause + "\n\t}") }
	for _, c := range []struct {
		words []string
		in    func(string) string
	}{
		{mcpKeywords, block},
		{toolKeywords, tool},
	} {
		items := keywordCompletions(c.words...)
		if len(items) != len(c.words) {
			t.Errorf("snippets for %q: %+v", c.words, items)
		}
		for _, it := range items {
			if it.InsertTextFormat != protocol.InsertTextFormatSnippet {
				t.Errorf("%s has no snippet", it.Label)
			}
			for _, d := range bufferDiagnostics(c.in(placeholders.ReplaceAllString(it.InsertText, "$1"))) {
				if code, _ := d.Code.(string); strings.HasPrefix(code, "syntax/") {
					t.Errorf("snippet of %s: %s", it.Label, d.Message)
				}
			}
		}
	}
}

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

// Where a member starts an mcp block offers the words of its members, and no
// other place offers one.
func TestCompletionOfTheMembersOfABlock(t *testing.T) {
	words := []string{"tool", "prompt", "resource"}
	for _, body := range []string{
		"mcp M {|}\n",
		"mcp M {\n\t|\n",
		"extend mcp M { | }\n",
		"mcp M {\n\ttool A {}\n\t|\n\ttool B {}\n}\n",
		"mcp M {\n\tprompt A { response Address }\n\t|",
		"mcp M {\n\tpro|\n}\n",
		"mcp M {\n\tprompt|\n}\n",
		"mcp M {\n\tprompt A {}\n\tres|\n}\n\ntype T {}\n",
	} {
		if got := labelsAt(t, "", typeSlotFixtures+body); !slices.Equal(got, words) {
			t.Errorf("%q offers %q, want %q", body, got, words)
		}
	}
	for _, body := range []string{
		"|\n",
		"mcp M {}\n\n|",
		"service S {\n\t|\n}\n",
		"service S {\n\tget A /a {\n\t\t|\n\t}\n}\n",
		"type T {\n\ta string\n\t|\n}\n",
		"type T {\n\ta |\n}\n",
		"type T {\n\tprompt |\n}\n",
		"enum E {\n\tA\n\t|\n}\n",
		"event E {\n\t|\n}\n",
		"mcp M {\n\ttool A {\n\t\t|\n\t}\n}\n",
		"mcp M {\n\tprompt A {\n\t\trequest |\n\t}\n}\n",
		"mcp M {\n\tresource A /|a {}\n}\n",
		"mcp M {\n\tresource A /a/| {}\n}\n",
		"mcp M {\n\tresource A /a/{id}/r|\n}\n",
		"mcp M {\n\tresource A /a/{|} {}\n}\n",
	} {
		for _, word := range words {
			if slices.Contains(labelsAt(t, "", typeSlotFixtures+body), word) {
				t.Errorf("%q offers %s", body, word)
			}
		}
	}
}

// Behind the word of a member nothing is offered up to its body: what stands
// there is the author's. The next member may start below a word without its name
// and beside a finished one; no other block has such a member.
func TestNoCompletionInTheHeaderOfAMember(t *testing.T) {
	for body, want := range map[string][]string{
		"mcp M {\n\ttool |\n}\n":                                       nil,
		"mcp M {\n\ttool Pro|\n}\n":                                    nil,
		"mcp M {\n\ttool Pro|mote {}\n}\n":                             nil,
		"mcp M {\n\tprompt A | {}\n}\n":                                nil,
		"mcp M {\n\tprompt A |{}\n}\n":                                 nil,
		"mcp M {\n\ttool A {\n\t\trequest Address\n\tprompt Pro|\n}\n": nil,
		"mcp M {\n\tresource |\n}\n":                                   nil,
		"mcp M {\n\tresource T | {}\n}\n":                              nil,
		"mcp M {\n\tresource T /a/{id} |\n}\n":                         nil,
		"extend mcp M { tool A {} @hidden prompt |":                    nil,
		"mcp M {\n\ttool\n\t|\n}\n":                                    mcpKeywords,
		"mcp M {\n\ttool\n\tpro|\n}\n":                                 mcpKeywords,
		"mcp M { tool A {} | }\n":                                      mcpKeywords,
		"mcp M { resource A /a/{id} {} | }\n":                          mcpKeywords,
		"mcp M { tool A { request Address } pro| }\n":                  mcpKeywords,
		"service S {\n\ttool T | {}\n}\n":                              serviceKeywords,
		"mcp M {}\n\ntool |\n":                                         fileKeywords,
	} {
		if got := labelsAt(t, "", typeSlotFixtures+body); !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", body, got, want)
		}
	}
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
		"mcp M {\n\ttool T {}\n\tprompt P {|}\n}\n":                                        method,
		"mcp M {\n\ttool T {}\n\tprompt P {\n\t\trequest Address\n\t\t|\n\ttool U {}\n}\n": method,
		"mcp M {\n\ttool T {}\n\tresource R { | }\n}\n":                                    method,
		"mcp M {\n\ttool T {}\n\tresource R /r/{id} { | }\n}\n":                            method,
		"mcp M {\n\ttool T {}\n\tresource R /r/{id} { |":                                   method,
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

// `response |` in a prompt offers a declaration exactly when the analyser takes it
// for a text, in its package and after another's name.
func TestCompletionAfterTheResponseOfAPrompt(t *testing.T) {
	const shared = "package shared\n\nscalar Markdown string\nscalar Rate float64\nscalar Blob bytes\nscalar When datetime\n" +
		"enum Tone { Warm }\nenum Level { One = 1 }\ntype Page { text string }\n"
	design := designProject(t, map[string]string{"shared/s.craftgo": shared})
	path := filepath.Join(design, "shop", "a.craftgo")
	const head = "package shop\n\nscalar Text string @maxLength(80)\nscalar Blob bytes\ntype Req { q string }\n\nmcp M {\n\tprompt P {\n\t\t"
	texts := nameable(t, path, head+"response NAME\n\t}\n}\n", shared, semantic.CodePromptResponse)
	if len(texts) == 0 {
		t.Fatal("no declaration of package shared is a text")
	}
	for clause, want := range map[string][]string{
		"response |":             append(inShared(texts), "Text", "shared"),
		"response Te|\n\t}\n}\n": append(inShared(texts), "Text", "shared"),
		"request Req\n\t\tresponse shared.|\n\t}\n}\n": texts,
		"request |\n\t\tresponse Text\n\t}\n}\n":       {"shared.Page", "Req", "shared"},
	} {
		if got := labelsAt(t, path, head+clause); !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", clause, got, want)
		}
	}
}

// `response |` in a resource offers the types, enums and scalars.
func TestCompletionAfterTheResponseOfAResource(t *testing.T) {
	design := designProject(t, map[string]string{
		"shared/s.craftgo": "package shared\n\nscalar Markdown string\nenum Tone { Warm }\ntype Page { text string }\nerror NotFound Gone\n",
	})
	path := filepath.Join(design, "shop", "a.craftgo")
	const head = "package shop\n\nscalar Text string\nenum Kind { A }\ntype Req { id string }\nevent Moved { payload Req }\n\nmcp M {\n\tresource R /r/{id} {\n\t\t"
	for clause, want := range map[string][]string{
		"response |":                             {"shared.Markdown", "shared.Page", "shared.Tone", "Kind", "Req", "Text", "shared"},
		"response shared.|\n\t}\n}\n":            {"Markdown", "Page", "Tone"},
		"request |\n\t\tresponse Text\n\t}\n}\n": {"shared.Page", "Req", "shared"},
	} {
		got := labelsAt(t, path, head+clause)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", clause, got, want)
		}
	}
}

// `/{|}` in the path of a resource offers the fields of its request that can be
// a variable of it and are not one yet, and none of the member's below.
func TestCompletionOfTheVariablesOfAResource(t *testing.T) {
	for body, want := range map[string][]string{
		"mcp M {\n\tresource R /r/{|} { request Req }\n}\n":                         {"id", "sku"},
		"mcp M {\n\tresource R /r/{s|} {\n\t\trequest Req\n\t}\n}\n":                {"id", "sku"},
		"mcp M {\n\tresource R /r/{id/|\n}\n":                                       nil,
		"mcp M {\n\tresource R /r/{id}/{|} { request Req }\n}\n":                    {"sku"},
		"extend mcp M {\n\tprompt P {}\n\tresource R /r/{|}/x {\n\t\trequest Req\n": {"id", "sku"},
		"mcp M {\n\tresource R /r/{|}\n\ttool T { request Req }\n}\n":               nil,
		"mcp M {\n\tresource R /r/{|} {}\n\tprompt P { request Req }\n}\n":          nil,
		"mcp M {\n\tresource R /r/{|} {}\n\tresource Q /q { request Req }\n}\n":     nil,
	} {
		if got := labelsAt(t, "", pathParamFixture+body); !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", body, got, want)
		}
	}
}

// `@` on a member of an mcp block, in an extend block too, offers exactly the
// decorators analysis accepts on it, by its kind.
func TestDecoratorsOfAMemberFollowItsKind(t *testing.T) {
	for _, member := range []string{"tool X {}", "prompt X { response Text }", "resource X { response Text }", "resource X /x/{id} {}"} {
		for _, form := range []string{
			"mcp M {\n\t@D\n\tMEMBER\n\ttool Next {}\n}\n",
			"mcp M {\n\t@doc(\"b\")\n\tprompt Before {}\n\n\t@D @timeout(5s)\n\t@doc(\"d\")\n\tMEMBER\n}\n",
			"mcp M {\n\t@doc(\"d\")\n\t@D\n\tMEMBER\n}\n",
			"mcp M { @doc(\"b\") tool Before {} @D MEMBER }\n",
			"mcp M {}\n\nextend mcp M {\n\ttool Before {}\n\t@D\n\tMEMBER\n\tprompt Next {}\n}\n",
			"mcp M {\n\t@D\n\t// a note\n\n\tMEMBER\n}\n",
			"mcp M {\n\t@D MEMBER\n\n}\n",
		} {
			src := "scalar Text string\n" + strings.Replace(form, "MEMBER", member, 1)
			offered := labelSet(mustCompletionsAtCursor(t, "package x\n"+strings.Replace(src, "@D", "@|", 1)))
			for _, name := range semantic.Names() {
				accepted := !parseDesign(t, strings.Replace(src, "@D", "@"+name, 1)).misplaced
				if offered[name] != accepted {
					t.Errorf("@%s in %q: offered = %v, accepted by analysis = %v", name, src, offered[name], accepted)
				}
			}
		}
	}
}

// `@` in an mcp block with no member typed right below it offers what some
// member takes.
func TestDecoratorsAboveAMemberNotTypedYet(t *testing.T) {
	var want []string
	for _, name := range semantic.Names() {
		if spec, _ := semantic.DecoratorSpec(name); spec.Levels&semantic.LvlMCPMember != 0 {
			want = append(want, name)
		}
	}
	for _, body := range []string{
		"mcp M {\n\t@|\n}\n",
		"mcp M {\n\tprompt P {}\n\n\t@|",
		"mcp M {\n\tprompt P {}\n\n\t@doc(\"d\")\n\t@|\n\tto\n}\n",
		"mcp M {\n\tresource R /r {}\n\n\t@|\n\tres\n}\n",
		"extend mcp M {\n\tprompt P {}\n\t@|\n\n\ntype T {}\n",
		"mcp M {\n\t@|\n\n\tprompt P {}\n}\n",
		"mcp M {\r\n\t@doc(\"d\")\r\n\t@|\r\n\t\r\n\t@doc(\"r\")\r\n\tresource R /r {}\r\n}\r\n",
	} {
		if got := labelsAt(t, "", "package x\n\n"+body); !slices.Equal(got, want) {
			t.Errorf("%q offers %q, want %q", body, got, want)
		}
	}
}

// `@` above an `extend mcp` block offers what analysis accepts there, by the
// kinds of the members it holds.
func TestDecoratorsOfAnExtendBlockFollowItsMembers(t *testing.T) {
	for _, members := range []string{
		"", "tool A {}", "prompt B {}", "resource C /c {}", "resource C {}\n\tprompt B {}", "tool A {}\n\tresource C /c {}",
		"prompt B {\n\t\tresponse Text\n\t}\n\n\t@readOnly\n\ttool A {}",
	} {
		src := "scalar Text string\nmcp M { tool Of {} prompt Its {} }\n\n@D\nextend mcp M {\n\t" + members + "\n}\n"
		offered := labelSet(mustCompletionsAtCursor(t, "package x\n"+strings.Replace(src, "@D", "@|", 1)))
		for _, name := range semantic.Names() {
			accepted := !parseDesign(t, strings.Replace(src, "@D", "@"+name, 1)).misplaced
			if offered[name] != accepted {
				t.Errorf("@%s above a block of %q: offered = %v, accepted by analysis = %v", name, members, offered[name], accepted)
			}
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
	resource := func(clause string) string { return block("\tresource R /r {\n" + clause + "\n\t}") }
	prompt := func(clause string) string { return block("\tprompt P {\n" + clause + "\n\t}") }
	for _, c := range []struct {
		words []string
		in    func(string) string
	}{
		{mcpKeywords, block},
		{toolKeywords, tool},
		{methodKeywords, prompt},
		{methodKeywords, resource},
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

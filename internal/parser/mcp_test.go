package parser

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/route"
)

func TestParseMCPBlock(t *testing.T) {
	f := mustParse(t, `package assistant

// The clinic's assistant.
@prefix("/mcp")
mcp Assistant {
	// Finds a free slot.
	@readOnly
	tool FindSlots {
		request  FindSlotsReq
		response FindSlotsRes
	}
	tool Ping {}
}

extend mcp Assistant {
	tool BookSlot { request BookSlotReq }
}`)
	if len(f.Decls) != 2 {
		t.Fatalf("parsed %d declarations, want 2", len(f.Decls))
	}
	primary, extend := f.Decls[0].(*ast.ServiceDecl), f.Decls[1].(*ast.ServiceDecl)
	if !primary.MCP || primary.Extend || primary.Name != "Assistant" || len(primary.Doc) != 1 || len(primary.Decorators) != 1 {
		t.Errorf("primary = %+v", primary)
	}
	if !extend.MCP || !extend.Extend || extend.Name != "Assistant" {
		t.Errorf("extend = %+v", extend)
	}
	if o := outline(f); !slices.Equal(o, []string{"Assistant{tool FindSlots,tool Ping}", "Assistant{tool BookSlot}"}) {
		t.Errorf("declarations = %q", o)
	}
	find := primary.Methods()[0]
	if find.Path != nil || find.Request.Name.String() != "FindSlotsReq" || find.Response.Type.Name.String() != "FindSlotsRes" ||
		len(find.Doc) != 1 || len(find.Decorators) != 1 {
		t.Errorf("tool = %+v", find)
	}
}

func TestToolRejectsDuplicateClauses(t *testing.T) {
	_, msgs := parseWithErrors(t, "mcp A {\n\ttool X {\n\t\trequest R\n\t\trequest R\n\t\tresponse R\n\t\tresponse R\n\t}\n}\n")
	want := []string{`duplicate request clause in tool "X"`, `duplicate response clause in tool "X"`}
	if !slices.Equal(msgs, want) {
		t.Errorf("diagnostics = %q, want %q", msgs, want)
	}
}

// A prompt stands beside the tools of a block and has their clauses but the
// ask.
func TestParsePrompt(t *testing.T) {
	f := mustParse(t, `package assistant

mcp Assistant {
	tool FindGift {}
	// Finds a gift.
	@hidden
	prompt GiftIdeas {
		response shared.Markdown
		request  Page<GiftIdeasReq>
	}
}

extend mcp Assistant { prompt prompt { request prompt.R response prompt } prompt Empty {} }`)
	if o := outline(f); !slices.Equal(o, []string{"Assistant{tool FindGift,prompt GiftIdeas}", "Assistant{prompt prompt,prompt Empty}"}) {
		t.Errorf("declarations = %q", o)
	}
	gift := f.Decls[0].(*ast.ServiceDecl).Methods()[1]
	if gift.Path != nil || gift.Ask != nil || gift.Request.String() != "Page<GiftIdeasReq>" || gift.Response.Type.String() != "shared.Markdown" ||
		len(gift.Doc) != 1 || len(gift.Decorators) != 1 {
		t.Errorf("prompt = %+v", gift)
	}
}

// A resource stands beside the other members of a block, with a path as a
// method has or without one.
func TestParseResource(t *testing.T) {
	f := mustParse(t, `package assistant

mcp Assistant {
	tool FindGift {}
	// One product.
	@hidden
	resource Product /products/{id}/{type} {
		response catalog.Product
		request  ProductKey
	}
	prompt GiftIdeas {}
}

extend mcp Assistant { resource resource { request resource.R response resource } resource Root / {} resource Rest /resource/{resource}
{} }`)
	if o := outline(f); !slices.Equal(o, []string{
		"Assistant{tool FindGift,resource Product,prompt GiftIdeas}", "Assistant{resource resource,resource Root,resource Rest}",
	}) {
		t.Errorf("declarations = %q", o)
	}
	product := f.Decls[0].(*ast.ServiceDecl).Methods()[1]
	if product.Ask != nil || product.Request.String() != "ProductKey" || product.Response.Type.String() != "catalog.Product" ||
		len(product.Doc) != 1 || len(product.Decorators) != 1 {
		t.Errorf("resource = %+v", product)
	}
	var paths []string
	for _, d := range f.Decls {
		for _, m := range d.(*ast.ServiceDecl).Methods() {
			if m.Path != nil {
				paths = append(paths, m.Name+" "+route.PathString(m.Path))
			}
		}
	}
	if want := []string{"Product /products/{id}/{type}", "Root /", "Rest /resource/{resource}"}; !slices.Equal(paths, want) {
		t.Errorf("paths = %q, want %q", paths, want)
	}
}

// Only a tool can ask the user: the clause of another member is reported and
// left out, and the ones after it stay.
func TestAskOfAnotherMemberIsLeftOut(t *testing.T) {
	for _, member := range []string{"prompt X", "resource X", "resource X /x"} {
		for _, ask := range []string{"ask F", "Ask F", "ask forms.F<int>"} {
			f, msgs := parseWithErrors(t, "mcp A { "+member+" { request Q "+ask+" response R } }")
			if want := []string{"`ask` is a clause of a tool - only a tool can ask the user"}; !slices.Equal(msgs, want) {
				t.Errorf("%s of %s: diagnostics = %q, want %q", ask, member, msgs, want)
			}
			if m := f.Decls[0].(*ast.ServiceDecl).Methods()[0]; m.Ask != nil || m.Request == nil || m.Response == nil {
				t.Errorf("%s of %s: got %+v, want its request and response alone", ask, member, m)
			}
		}
	}
}

// The path a tool or a prompt was given is reported and left out.
func TestPathOfAToolOrPromptIsLeftOut(t *testing.T) {
	for _, member := range []string{"tool", "prompt"} {
		f, msgs := parseWithErrors(t, "mcp A { "+member+" X /x/{id} { request R } }")
		if m := f.Decls[0].(*ast.ServiceDecl).Methods()[0]; len(msgs) != 1 || m.Path != nil || m.Request == nil {
			t.Errorf("%s: %+v with diagnostics %q, want one and no path", member, m, msgs)
		}
	}
}

// A tool's ask stands anywhere among its clauses and names its form as a
// request names its type.
func TestParseAsk(t *testing.T) {
	const request, ask, response = "request R", "ask forms.Refund<Reason, map<string, int>[]>", "response S"
	for _, body := range [][]string{
		{request, ask, response}, {request, response, ask}, {ask, request, response},
		{ask, response, request}, {response, request, ask}, {response, ask, request},
	} {
		for _, sep := range []string{" ", "\n", "\n// c\n"} {
			src := "mcp A { tool X { " + strings.Join(body, sep) + " } tool Y {} }"
			f := mustParse(t, src)
			tools := f.Decls[0].(*ast.ServiceDecl).Methods()
			if len(tools) != 2 || tools[1].Ask != nil {
				t.Fatalf("%q: tools = %+v", src, tools)
			}
			var got []string
			for _, c := range tools[0].Clauses() {
				got = append(got, c.Keyword+" "+c.Type.String())
			}
			if want := []string{request, ask, response}; !slices.Equal(got, want) {
				t.Errorf("%q: clauses = %q, want %q", src, got, want)
			}
		}
	}
}

// An ask is one named type, as a request is, and lower case.
func TestAskRejected(t *testing.T) {
	const (
		array    = "ask type cannot be a bare array - wrap it in a type (e.g. `type Items { items Order[] }`) and reference that type instead"
		optional = "ask type cannot be optional - omit the `?` (use a struct field with `?` if a nullable payload is needed)"
		upper    = "`ask` is lower case - write `ask`"
		repeated = `duplicate ask clause in tool "X"`
	)
	for clauses, want := range map[string][]string{
		"ask F ask F":              {repeated},
		"ask F request R ask F":    {repeated},
		"ask F[]":                  {array},
		"ask F?":                   {optional},
		"Ask F":                    {upper},
		"request R ASK F":          {upper},
		"Ask F\nask F\nresponse S": {upper, repeated},
		"ask map<string, F>":       {"expected Ident, got map"},
		"request ask Ask F":        {upper},
		"request ask F":            {"expected Ident, got ask"},
		"response forms.\nask F":   {"expected Ident, got ask"},
		"ask\nask F":               {"expected Ident, got ask"},
	} {
		f, msgs := parseWithErrors(t, "mcp A { tool X {\n"+clauses+"\n} }")
		if !slices.Equal(msgs, want) {
			t.Errorf("%q: diagnostics = %q, want %q", clauses, msgs, want)
		}
		if m := f.Decls[0].(*ast.ServiceDecl).Methods()[0]; m.Ask == nil {
			t.Errorf("%q: the tool has no ask", clauses)
		}
	}
}

// blockWords are the words of an mcp block but `mcp`.
var blockWords = []string{"tool", "prompt", "resource", "ask"}

// `mcp` and the words of its block are keywords only where a block, a member
// or a clause starts; anywhere else they are names.
func TestMCPWordsStayNames(t *testing.T) {
	for _, src := range []string{
		"package mcp\n\ntype T { a string }\n",
		"package tool\n\ntype T { a string }\n",
		"scalar mcp string\nscalar tool string\n\ntype T {\n\ttool string\n}\n",
		"middleware mcp\nmiddleware tool\nerror NotFound mcp\nerror NotFound tool { mcp string }\n",
		"service mcp {\n\tget Tool /mcp/{tool} {}\n}\n\nextend service mcp {\n\tpost Mcp /tool {}\n}\n\nservice tool {}\n",
		"event mcp { payload mcp.Tool }\nevent tool { payload tool.Mcp[] }\n",
		"enum mcp {\n\tmcp\n\ttool\n}\nenum tool { mcp = 1 tool = 2 }\n",
		"@requiresOneOf(mcp, tool)\n@example({mcp: 1, tool: [mcp, tool]})\n@mcp @tool(tool: mcp)\ntype T<mcp, tool> {\n\tmcp string?\n\ttool\n\ttool.Item\n\tmcp.Base\n\ttool.Page<mcp.Base>\n\tmcp mcp.Item[]\n\ttool map<string, tool.Item>\n}\n",
		"service S {\n\tpost A /mcp/tool {\n\t\trequest\n\t\ttool.Item\n\t\tresponse mcp.Page<tool.Item>\n\t}\n}\n",
		"type T { mcp Item tool Item }\n",
	} {
		for _, word := range blockWords {
			src := strings.ReplaceAll(src, "tool", word)
			p := New("t.craftgo", src)
			p.Parse()
			if d := p.Diagnostics(); len(d) > 0 {
				t.Errorf("%q: %v", src, d)
			}
			if words := mcpKeywords(p); len(words) > 0 {
				t.Errorf("%q: the names at %v read as keywords", src, words)
			}
		}
	}
}

// A mistake beside a name spelt like a word of an mcp block is reported as
// beside any other name.
func TestMistakeBesideMCPWords(t *testing.T) {
	report := func(src, name string) string {
		p := New("t.craftgo", strings.ReplaceAll(src, "NAME", name))
		p.Parse()
		return fmt.Sprint(p.Diagnostics())
	}
	for _, src := range []string{
		"package NAME\n\nOrder {\n\tid string\n}\n",
		"package p\n\ntype T {\n\tNAME Address {\n\t\tstreet string\n\t}\n}\n",
		"package p\n\nservice S {\n\tget NAME items {}\n}\n",
		"package p\n\nservice S {\n\tget A /a {\n\t\tNAME F\n\t}\n}\n",
		"package p\n\nservice S {\n\tget A /a {\n\t\trequest\n\t\tNAME F\n\t}\n}\n",
		"package p\n\nmcp S {\n\ttool A {\n\t\trequest NAME\n\t\treturns R\n\t}\n}\n",
	} {
		for _, word := range append([]string{"mcp"}, blockWords...) {
			if got, want := report(src, word), report(src, "abcdefgh"[:len(word)]); got != want || want == "[]" {
				t.Errorf("%q with %s: %s, want %s", src, word, got, want)
			}
		}
	}
}

// The token stream marks the words of an mcp block where they are keywords,
// names spelt like them excepted, a declaration not finished yet included.
func TestTokensMarkMCPKeywords(t *testing.T) {
	for src, want := range map[string][]string{
		"mcp mcp {\n\ttool tool {}\n}\nextend mcp A {}\n": {"1:1", "2:2", "4:8"},
		"mcp ":                              {"1:1"},
		"extend mcp ":                       {"1:8"},
		"mcp A {\n\t@readOnly\n\ttool\n}\n": {"1:1", "3:2"},
		"type T {\n\ta string\n\nmcp A {\n\ttool X {}\n}\n":                                                                {"4:1", "5:2"},
		"mcp ask {\n\ttool ask {\n\t\trequest ask\n\t\task ask\n\t\tresponse ask.ask\n\t}\n}\n":                            {"1:1", "2:2", "4:3"},
		"mcp A {\n\ttool X {\n\t\trequest\n\t\task\n\t\task Page<ask, ask.F>\n\t\tresponse\n\t\task.F\n\t}\n}\n":           {"1:1", "2:2", "5:3"},
		"mcp A { tool X { request ask ask ask response ask } }":                                                            {"1:1", "1:9", "1:30"},
		"mcp A {\n\ttool X {\n\t\trequest ask.\n\t\task F\n\t}\n}\n":                                                       {"1:1", "2:2", "4:3"},
		"mcp A {\n\ttool {\n\t\task\n\t}\n\ttool X /ask/{ask} {\n\t\task":                                                  {"1:1", "2:2", "3:3", "5:2", "6:3"},
		"mcp prompt {\n\tprompt prompt {\n\t\trequest\n\t\tprompt\n\t}\n\ttool prompt {}\n\tprompt tool {}\n}\n":           {"1:1", "2:2", "6:2", "7:2"},
		"mcp A {\n\t@doc(\"d\")\n\tprompt\n}\nprompt X {}\n":                                                               {"1:1", "3:2", "5:1"},
		"mcp resource {\n\tresource resource /resource/{resource} {\n\t\trequest\n\t\tresource\n\t}\n\tresource X {}\n}\n": {"1:1", "2:2", "6:2"},
		"mcp A {}\nresource X /x {}\nprompt X /x {}\n":                                                                     {"1:1", "2:1"},
	} {
		p := New("t.craftgo", src)
		p.Parse()
		if got := mcpKeywords(p); !slices.Equal(got, want) {
			t.Errorf("%q: keywords at %v, want %v", src, got, want)
		}
	}
}

// mcpKeywords returns where the tokens of p read as words of an mcp block.
func mcpKeywords(p *Parser) []string {
	var at []string
	for _, tok := range p.Tokens() {
		if tok.Kind >= lexer.KwMCP && tok.Kind <= lexer.KwAsk {
			at = append(at, fmt.Sprintf("%d:%d", tok.Pos.Line, tok.Pos.Column))
		}
	}
	return at
}

// Decorators on the line a tool ends on belong to the tool after them there.
func TestDecoratorsBetweenToolsOnOneLine(t *testing.T) {
	sd := firstDecl[*ast.ServiceDecl](t, "mcp A { tool X {} @readOnly tool Y {} }")
	if m := sd.Methods(); len(m) != 2 || len(m[0].Decorators) != 0 || len(m[1].Decorators) != 1 {
		t.Errorf("tools = %+v", m)
	}
}

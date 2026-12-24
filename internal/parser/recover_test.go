package parser

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
)

// outline renders the declarations of f with their members: a type's fields,
// an enum's values, a service's methods as `verb Name`.
func outline(f *ast.File) []string {
	var out []string
	for _, d := range f.Decls {
		var members []string
		switch v := d.(type) {
		case *ast.TypeDecl:
			for _, fl := range ast.Fields(v.Body) {
				members = append(members, fl.Name)
			}
		case *ast.EnumDecl:
			for _, ev := range v.EnumValues() {
				members = append(members, ev.Name)
			}
		case *ast.ServiceDecl:
			for _, m := range v.Methods() {
				members = append(members, m.Verb+" "+m.Name)
			}
		}
		out = append(out, d.DeclName()+"{"+strings.Join(members, ",")+"}")
	}
	return out
}

// One mistake is one diagnostic: the parser resumes at the next declaration,
// member or line, and reports an unclosed bracket at its opener.
func TestOneMistakeOneDiagnostic(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      string
		outline   []string
	}{
		{
			"misspelt keyword",
			"tpye A {\n\ta string\n\tb int\n\tc bool\n}\n\ntype B { b string }\n",
			"3:1: unknown keyword `tpye` - did you mean `type`?",
			[]string{"B{b}"},
		},
		{
			"unknown word",
			"Foo bar\n\ntype B { b string }\n",
			"3:1: unknown keyword `Foo` - a declaration starts with type, enum, error, scalar, service, mcp, extend, middleware, event",
			[]string{"B{b}"},
		},
		{
			"upper-case verb",
			"service S {\n\tGET A /a {}\n\tpost B /b {}\n}\n",
			"4:2: HTTP verbs are lower case - write `get`",
			[]string{"S{get A,post B}"},
		},
		{
			"unclosed decorator arguments",
			"type A {\n\ta string @length(1, 5\n\tb string\n\tc string\n}\n",
			"4:18: unclosed `(` - add the `)` that closes it",
			[]string{"A{a,b,c}"},
		},
		{
			"top-level consume",
			"consume middleware X\n\ntype B { b string }\n",
			"3:1: there is no `consume` declaration - which events a deployable listens to is Go code, written where its bus is built",
			[]string{"X{}", "B{b}"},
		},
		{
			"consume in a service",
			"service S {\n\tconsume SendReceipt {\n\t\tpayload X\n\t}\n\tget A /a {}\n}\n",
			"4:2: a service has no `consume` member - which events a deployable listens to is Go code, written where its bus is built",
			[]string{"S{get A}"},
		},
		{
			"verb outside a service",
			"get A /a {}\n\ntype B { b string }\n",
			"3:1: expected declaration, got get",
			[]string{"B{b}"},
		},
		{
			"stray closing brace",
			"type A { a string }\n}\ntype B { b string }\n",
			"4:1: expected declaration, got }",
			[]string{"A{a}", "B{b}"},
		},
		{
			"junk in a type body",
			"type A {\n\ta string\n\t= 5 @x\n\tb string\n}\n",
			"5:2: expected field or mixin, got =",
			[]string{"A{a,b}"},
		},
		{
			"junk in an enum body",
			"enum E {\n\tA\n\t, 5\n\tB\n}\n",
			"5:2: expected enum value name, got ,",
			[]string{"E{A,B}"},
		},
		{
			"junk in a method body",
			"service S {\n\tget A /a {\n\t\treturns X\n\t\tresponse R\n\t}\n\tget B /b {}\n}\n",
			"5:3: expected request or response in method body, got Ident",
			[]string{"S{get A,get B}"},
		},
		{
			"type body left open",
			"type A {\n\ta string\n\ntype B {\n\tb int\n}\n",
			"3:8: unclosed `{` - add the `}` that closes it",
			[]string{"A{a}", "B{b}"},
		},
		{
			"method body left open",
			"service S {\n\tget A /a {\n\t\trequest R\n\n\tget B /b {}\n}\n",
			"4:11: unclosed `{` - add the `}` that closes it",
			[]string{"S{get A,get B}"},
		},
		{
			"body left open to the end",
			"type A {\n\ta string\n",
			"3:8: unclosed `{` - add the `}` that closes it",
			[]string{"A{a}"},
		},
		{
			"extend without service",
			"extend Foo {\n\tget A /a {}\n}\n\ntype B { b string }\n",
			"3:8: expected 'service' or 'mcp' after 'extend'",
			[]string{"B{b}"},
		},
		{
			"no name",
			"mcp {\n\ttool X {}\n}\n",
			"3:5: expected Ident, got {",
			[]string{"{tool X}"},
		},
		{
			"reserved name",
			"mcp service {\n\ttool X {}\n}\n",
			"3:5: expected Ident, got service",
			[]string{"{}"},
		},
		{
			"no opening brace",
			"mcp A\n\ttool X {}\n}\n",
			"4:2: expected {, got tool",
			[]string{"A{tool X}"},
		},
		{
			"extend without a name",
			"extend mcp {\n\ttool X {}\n}\n",
			"3:12: expected Ident, got {",
			[]string{"{tool X}"},
		},
		{
			"misspelt mcp",
			"mcpp A {\n\ttool X {}\n}\n",
			"3:1: unknown keyword `mcpp` - did you mean `mcp`?",
			nil,
		},
		{
			"a word with one letter of mcp",
			"app A {}\n",
			"3:1: unknown keyword `app` - a declaration starts with type, enum, error, scalar, service, mcp, extend, middleware, event",
			nil,
		},
		{
			"block left open above a type",
			"mcp A {\n\ttool X {}\n\ntype T {\n\ta string\n}\n",
			"3:7: unclosed `{` - add the `}` that closes it",
			[]string{"A{tool X}", "T{a}"},
		},
		{
			"type left open above an extend",
			"type T {\n\ta string\n\nextend mcp A {\n\ttool X {}\n}\n",
			"3:8: unclosed `{` - add the `}` that closes it",
			[]string{"T{a}", "A{tool X}"},
		},
		{
			"service left open above a block",
			"service S {\n\tget G /g {}\n\nmcp A {\n\ttool X {}\n}\n",
			"3:11: unclosed `{` - add the `}` that closes it",
			[]string{"S{get G}", "A{tool X}"},
		},
		{
			"enum left open above a block",
			"enum E {\n\tV\n\nmcp A {\n\ttool X {}\n}\n",
			"3:8: unclosed `{` - add the `}` that closes it",
			[]string{"E{V}", "A{tool X}"},
		},
		{
			"tool left open above a tool",
			"mcp A {\n\ttool X {\n\t\trequest R\n\n\ttool Y {}\n}\n",
			"4:9: unclosed `{` - add the `}` that closes it",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"tool without its brace",
			"mcp A {\n\ttool X\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected {, got request",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"tool without a name",
			"mcp A {\n\ttool {\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"4:7: expected Ident, got {",
			[]string{"A{tool ,tool Y}"},
		},
		{
			"upper-case tool",
			"mcp A {\n\tTOOL X {}\n\ttool Y {}\n}\n",
			"4:2: `tool` is lower case - write `tool`",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"path on a tool",
			"mcp A {\n\ttool X /x/{id} {\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"4:9: a tool has no path - a client calls it by its name",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"method in a block",
			"mcp A {\n\tget G /g {\n\t\trequest R\n\t}\n\ttool X {}\n}\n",
			"4:2: an mcp block holds tools, prompts and resources - move the HTTP method to a `service`",
			[]string{"A{tool X}"},
		},
		{
			"unknown word in a block",
			"mcp A {\n\tquery G {\n\t\trequest R\n\t}\n\ttool X {}\n}\n",
			"4:2: expected `tool`, `prompt` or `resource`, got Ident",
			[]string{"A{tool X}"},
		},
		{
			"tool in a service",
			"service S {\n\ttool X {\n\t\trequest R\n\t}\n\tget G /g {}\n}\n",
			"4:2: `tool` is a member of an `mcp` block; a service holds HTTP methods only",
			[]string{"S{get G}"},
		},
		{
			"tool in a method body",
			"service S {\n\tget G /g {\n\t\ttool X {}\n\t}\n\tget H /h {}\n}\n",
			"5:3: expected request or response in method body, got tool",
			[]string{"S{get G,get H}"},
		},
		{
			"tool at file level",
			"tool X {\n\trequest R\n}\n\ntype T { a string }\n",
			"3:1: `tool` is a member of an `mcp` block - write it inside `mcp Name { ... }`",
			[]string{"T{a}"},
		},
		{
			"unknown clause",
			"mcp A {\n\ttool X {\n\t\treturns R\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request, ask or response in tool body, got Ident",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"tool left open above a prompt",
			"mcp A {\n\ttool X {\n\t\trequest R\n\n\tprompt G {}\n}\n",
			"4:9: unclosed `{` - add the `}` that closes it",
			[]string{"A{tool X,prompt G}"},
		},
		{
			"prompt left open above a prompt",
			"mcp A {\n\tprompt G {\n\t\trequest R\n\n\tprompt H {}\n}\n",
			"4:11: unclosed `{` - add the `}` that closes it",
			[]string{"A{prompt G,prompt H}"},
		},
		{
			"block without its brace above a prompt",
			"mcp A\n\tprompt G {}\n}\n",
			"4:2: expected {, got prompt",
			[]string{"A{prompt G}"},
		},
		{
			"prompt without its brace",
			"mcp A {\n\tprompt G\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected {, got request",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"prompt without a name",
			"mcp A {\n\tprompt {\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"4:9: expected Ident, got {",
			[]string{"A{prompt ,tool Y}"},
		},
		{
			"upper-case prompt",
			"mcp A {\n\tPrompt G {}\n\ttool Y {}\n}\n",
			"4:2: `prompt` is lower case - write `prompt`",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"path on a prompt",
			"mcp A {\n\tprompt G /g/{id} {\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"4:11: a prompt has no path - a client gets it by its name",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"junk above a prompt",
			"mcp A {\n\t= 5 { a }\n\tprompt G {}\n}\n",
			"4:2: expected `tool`, `prompt` or `resource`, got =",
			[]string{"A{prompt G}"},
		},
		{
			"prompt in a service",
			"service S {\n\tprompt G {\n\t\trequest R\n\t}\n\tget H /h {}\n}\n",
			"4:2: `prompt` is a member of an `mcp` block; a service holds HTTP methods only",
			[]string{"S{get H}"},
		},
		{
			"prompt at file level",
			"prompt G {\n\trequest R\n}\n\ntype T { a string }\n",
			"3:1: `prompt` is a member of an `mcp` block - write it inside `mcp Name { ... }`",
			[]string{"T{a}"},
		},
		{
			"junk in a prompt body",
			"mcp A {\n\tprompt G {\n\t\treturns R\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request or response in prompt body, got Ident",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"ask in a prompt",
			"mcp A {\n\tprompt G {\n\t\task F\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: `ask` is a clause of a tool - only a tool can ask the user",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"prompt for a clause",
			"mcp A {\n\ttool X {\n\t\tprompt F\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request, ask or response in tool body, got Ident",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"prompt in a tool",
			"mcp A {\n\ttool X {\n\t\tprompt G {\n\t\t\trequest R\n\t\t}\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request, ask or response in tool body, got prompt",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"tool in a prompt",
			"mcp A {\n\tprompt G {\n\t\ttool X {}\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request or response in prompt body, got tool",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"decorator in a prompt",
			"mcp A {\n\tprompt G {\n\t\t@doc(\"d\")\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request or response in prompt body, got @",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"tool without its body above a prompt",
			"mcp A {\n\ttool X\n\n\tprompt G {}\n}\n",
			"6:2: expected {, got prompt",
			[]string{"A{tool X,prompt G}"},
		},
		{
			"decorator after a prompt",
			"mcp A {\n\tprompt G {} @hidden\n\n\ttool Y {}\n}\n",
			"4:14: decorator @hidden follows a prompt on its line; a decorator goes before what it decorates",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"tool left open above a resource",
			"mcp A {\n\ttool X {\n\t\trequest R\n\n\tresource P /p/{id} {}\n}\n",
			"4:9: unclosed `{` - add the `}` that closes it",
			[]string{"A{tool X,resource P}"},
		},
		{
			"resource left open above a tool",
			"mcp A {\n\tresource P /p/{id} {\n\t\trequest R\n\n\ttool X {}\n}\n",
			"4:21: unclosed `{` - add the `}` that closes it",
			[]string{"A{resource P,tool X}"},
		},
		{
			"block without its brace above a resource",
			"mcp A\n\tresource P /p {}\n}\n",
			"4:2: expected {, got resource",
			[]string{"A{resource P}"},
		},
		{
			"resource without its brace",
			"mcp A {\n\tresource P /p/{id}\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected {, got request",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"resource without a name",
			"mcp A {\n\tresource /p/{id} {\n\t\trequest R\n\t}\n\ttool Y {}\n}\n",
			"4:11: expected Ident, got /",
			[]string{"A{resource ,tool Y}"},
		},
		{
			"path of a resource that ends with a slash",
			"mcp A {\n\tresource P /p/ {}\n\ttool Y {}\n}\n",
			"4:17: path ends with '/'",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"upper-case resource",
			"mcp A {\n\tRESOURCE P /p/{id} {}\n\ttool Y {}\n}\n",
			"4:2: `resource` is lower case - write `resource`",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"resource in a service",
			"service S {\n\tresource P /p/{id} {\n\t\trequest R\n\t}\n\tget H /h {}\n}\n",
			"4:2: `resource` is a member of an `mcp` block; a service holds HTTP methods only",
			[]string{"S{get H}"},
		},
		{
			"resource at file level",
			"resource P /p/{id} {\n\trequest R\n}\n\ntype T { a string }\n",
			"3:1: `resource` is a member of an `mcp` block - write it inside `mcp Name { ... }`",
			[]string{"T{a}"},
		},
		{
			"junk in a resource body",
			"mcp A {\n\tresource P {\n\t\treturns R\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request or response in resource body, got Ident",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"ask in a resource",
			"mcp A {\n\tresource P /p {\n\t\task F\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: `ask` is a clause of a tool - only a tool can ask the user",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"resource for a response",
			"mcp A {\n\tprompt G {\n\t\trequest R\n\t\tResource T\n\t}\n\ttool Y {}\n}\n",
			"6:3: expected request or response in prompt body, got Ident",
			[]string{"A{prompt G,tool Y}"},
		},
		{
			"resource in a resource",
			"mcp A {\n\tresource P {\n\t\tresource Q /q/{id} {\n\t\t\trequest R\n\t\t}\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request or response in resource body, got resource",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"resource without its body above a tool",
			"mcp A {\n\tresource P /p/{id}\n\n\ttool Y {}\n}\n",
			"6:2: expected {, got tool",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"decorator after a resource",
			"mcp A {\n\tresource P /p {} @hidden\n\n\ttool Y {}\n}\n",
			"4:19: decorator @hidden follows a resource on its line; a decorator goes before what it decorates",
			[]string{"A{resource P,tool Y}"},
		},
		{
			"upper-case ask",
			"mcp A {\n\ttool X {\n\t\tAsk F\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"5:3: `ask` is lower case - write `ask`",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask without its type",
			"mcp A {\n\ttool X {\n\t\task\n\t\tresponse R\n\t}\n\ttool Y {}\n}\n",
			"6:3: expected Ident, got response",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"request without its type above an ask",
			"mcp A {\n\ttool X {\n\t\trequest\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"6:3: expected Ident, got ask",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"response with half its type above an ask",
			"mcp A {\n\ttool X {\n\t\tresponse shared.\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"6:3: expected Ident, got ask",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask below junk",
			"mcp A {\n\ttool X {\n\t\t= 5 R\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected request, ask or response in tool body, got =",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask in a tool left open above a tool",
			"mcp A {\n\ttool X {\n\t\task F\n\n\ttool Y {}\n}\n",
			"4:9: unclosed `{` - add the `}` that closes it",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask in a tool without its brace",
			"mcp A {\n\ttool X\n\t\trequest R\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"5:3: expected {, got request",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask in a tool without a name",
			"mcp A {\n\ttool {\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"4:7: expected Ident, got {",
			[]string{"A{tool ,tool Y}"},
		},
		{
			"ask in an upper-case tool",
			"mcp A {\n\tTOOL X {\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"4:2: `tool` is lower case - write `tool`",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask in a tool with a path",
			"mcp A {\n\ttool X /x {\n\t\task F\n\t}\n\ttool Y {}\n}\n",
			"4:9: a tool has no path - a client calls it by its name",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"ask in a method",
			"service S {\n\tget A /a {\n\t\task F\n\t\tresponse R\n\t}\n\tget B /b {}\n}\n",
			"5:3: expected request or response in method body, got Ident",
			[]string{"S{get A,get B}"},
		},
		{
			"decorator after a tool",
			"mcp A {\n\ttool X {} @readOnly\n\n\ttool Y {}\n}\n",
			"4:12: decorator @readOnly follows a tool on its line; a decorator goes before what it decorates",
			[]string{"A{tool X,tool Y}"},
		},
		{
			"decorator after a block",
			"mcp A {\n\ttool X {}\n} @closedWorld\n\ntype T { a string }\n",
			"5:3: decorator @closedWorld follows a declaration on its line; a decorator goes before what it decorates",
			[]string{"A{tool X}", "T{a}"},
		},
		{
			"scalar without its primitive above a block",
			"scalar Email\n\nmcp A {\n\ttool X {}\n}\n",
			"5:1: expected Ident, got mcp",
			[]string{"Email{}", "A{tool X}"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := New("t.craftgo", "package p\n\n"+c.src)
			f := p.Parse()
			var got []string
			for _, d := range p.Diagnostics() {
				got = append(got, fmt.Sprintf("%d:%d: %s", d.Pos.Line, d.Pos.Column, d.Msg))
			}
			if len(got) != 1 || got[0] != c.want {
				t.Errorf("diagnostics = %q, want [%s]", got, c.want)
			}
			if o := outline(f); !slices.Equal(o, c.outline) {
				t.Errorf("declarations = %q, want %q", o, c.outline)
			}
		})
	}
}

// A line that starts with a verb ends a body its braces do not, and so does the
// next member below a body whose `}` was skipped with an open parenthesis.
func TestNextMemberEndsABody(t *testing.T) {
	for src, want := range map[string]string{
		"service S {\n\tget A /a {\n\t\trequest R\n\t\tget B /b {}\n\t}\n}\n":         "S{get A,get B}",
		"mcp A {\n\ttool X {\n\t\trequest (R\n\t}\n\n\tprompt G {}\n\ttool Y {}\n}\n": "A{tool X,prompt G,tool Y}",
	} {
		f, _ := parseWithErrors(t, src)
		if o := outline(f); !slices.Equal(o, []string{want}) {
			t.Errorf("%q: declarations = %q, want %s", src, o, want)
		}
	}
}

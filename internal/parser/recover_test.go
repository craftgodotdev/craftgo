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
			"4:2: an mcp block holds tools only - move the HTTP method to a `service`",
			[]string{"A{tool X}"},
		},
		{
			"unknown word in a block",
			"mcp A {\n\tprompt G {\n\t\trequest R\n\t}\n\ttool X {}\n}\n",
			"4:2: expected `tool`, got Ident",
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

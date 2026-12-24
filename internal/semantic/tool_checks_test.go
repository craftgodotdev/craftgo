package semantic

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/parser"
)

// errorsOf returns the errors among diags.
func errorsOf(diags []Diagnostic) []Diagnostic {
	return slices.DeleteFunc(slices.Clone(diags), func(d Diagnostic) bool { return d.Severity != lexer.SeverityError })
}

// A tool needs a @doc of its own with text in it, a hidden one too: a comment
// is not told to an AI. One without a name, or whose @doc holds no string, is
// left to the report of that.
func TestToolWithoutDocRejected(t *testing.T) {
	for _, src := range []string{
		"mcp A {\n\n\ttool One {} }",
		"mcp A {\n\t// Lists the orders.\n\ttool One {} }",
		"mcp A {\n\t@doc(\"\")\n\ttool One {} }",
		"mcp A {\n\t@doc(\" \\n \")\n\ttool One {} }",
		"mcp A {\n\t@hidden\n\ttool One {} }",
		"mcp A {}\nextend mcp A {\n\ttool One {} }",
	} {
		_, diags := Analyze(parseFiles(t, src))
		if len(diags) != 1 || !diags[0].IsError() || diags[0].Code != CodeToolDocMissing || diags[0].Pos.Line != 3 ||
			diags[0].Msg != "tool A.One has no @doc - an AI picks a tool by its description, so say what it does and when to use it" {
			t.Errorf("%s: diagnostics = %+v, want one error %s at the tool", src, diags, CodeToolDocMissing)
		}
	}
	expectCodeCount(t, "mcp A { @doc tool One {} @doc(5) tool Two {} }", CodeToolDocMissing, 0)
	unnamed := parser.New("a.craftgo", "package a\nmcp A { tool {} }").Parse()
	if _, diags := Analyze([]*ast.File{unnamed}); findCode(diags, CodeToolDocMissing) != nil {
		t.Errorf("a tool without a name: diagnostics = %v, want none of its @doc", diags)
	}
}

// An event's payload, a tool's request and a tool's response are each one JSON
// message: a field bound off the body, or a `file`, anywhere in one is refused
// once, at the clause.
func TestJSONMessageRejected(t *testing.T) {
	for name, c := range map[string]struct{ types, ref, at, binding string }{
		"path":             {"type R { id string @path }", "R", "R.id", "path"},
		"query":            {"type R { page int @query }", "R", "R.page", "query"},
		"header":           {`type R { loc string @header("Location") }`, "R", "R.loc", "header"},
		"cookie":           {`type R { sid cookie @cookie("sid") }`, "R", "R.sid", "cookie"},
		"form":             {"type R { note string @form }", "R", "R.note", "form"},
		"nested binding":   {"type In { page int @query } type R { in In[] }", "R", "R.in.page", "query"},
		"mixin binding":    {"type In { page int @query } type R { In  id string }", "R", "R.page", "query"},
		"argument binding": {"type In { page int @query } type Box<T> { v T }", "Box<In>", "Box<In>.v.page", "query"},
		"file":             {"type R { f file }", "R", "R.f", ""},
		"file array":       {"type R { f file[] }", "R", "R.f", ""},
		"nested file":      {"type In { f file } type R { in map<string, In> }", "R", "R.in.f", ""},
		"argument file":    {"type Box<T> { v T }", "Box<file>", "Box<file>.v", ""},
	} {
		for _, m := range []struct{ clause, of, noun, owner, noFile, code string }{
			{"payload", "event E", "a payload", "event", "only a request carries an upload", CodeEventPayloadBinding},
			{"request", "tool A.One", "a tool's request", "tool", "a tool's request is one JSON message", CodeToolBinding},
			{"response", "tool A.One", "a tool's response", "tool", "a tool's response is one JSON message", CodeToolBinding},
		} {
			t.Run(name+" "+m.clause, func(t *testing.T) {
				open, end := "event E {", " }"
				if m.owner == "tool" {
					open, end = `mcp A { @doc("x") tool One {`, " } }"
				}
				_, diags := Analyze(parseFiles(t, c.types+"\n"+open+"\n"+m.clause+" "+c.ref+end))
				code, msg := CodeFilePosition, " holds a `file` at "+c.at+", but "+m.noFile+" - send the content as `bytes`"
				if c.binding != "" {
					code, msg = m.code, " binds "+c.at+" with @"+c.binding+", but "+m.noun+
						" is one JSON message with no path, query, header, cookie or form part - drop the binding, or give the "+m.owner+" a type without it"
				}
				msg = m.clause + " " + c.ref + " of " + m.of + msg
				got := errorsOf(diags)
				if len(got) != 1 || got[0].Code != code || got[0].Msg != msg || got[0].Pos.Line != 3 || got[0].Pos.Column != len(m.clause)+2 {
					t.Errorf("errors = %+v, want one %s at the clause: %s", got, code, msg)
				}
			})
		}
	}
}

// A `cookie` given as a type argument in a tool's request is refused at the
// clause when a field holds it.
func TestToolRequestCookieRejected(t *testing.T) {
	const box = "type Box<T> { v T }"
	for name, c := range map[string]struct{ types, ref, at string }{
		"argument":        {box, "Box<cookie>", "Box<cookie>.v"},
		"nested argument": {box, "Box<Box<cookie>>", "Box<Box<cookie>>.v"},
		"array argument":  {box, "Box<cookie[]>", "Box<cookie[]>.v"},
		"map argument":    {box, "Box<map<string, cookie>>", "Box<map<string, cookie>>.v"},
		"mixin argument":  {box + " type R { Box<cookie> }", "R", "R.v"},
		"no field of it":  {"type Box<T> { v int }", "Box<cookie>", ""},
	} {
		_, diags := Analyze(parseFiles(t, c.types+"\nmcp A { @doc(\"x\") tool One {\nrequest "+c.ref+" } }"))
		var got, want []string
		for _, d := range errorsOf(diags) {
			got = append(got, d.Code+" "+d.Error())
		}
		if c.at != "" {
			want = []string{CodeCookiePosition + " test0.craftgo:3:9: request " + c.ref + " of tool A.One holds a `cookie` at " + c.at +
				", but a tool's request is one JSON message - type the field `string`"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: errors = %q, want %q", name, got, want)
		}
	}
}

// Each argument of a tool with a name the Claude API does not take is refused at
// the clause. The names of nested and of @sensitive fields, and of those of a
// response, a method's request and a payload, are not checked.
func TestToolArgumentNameRejected(t *testing.T) {
	long := strings.Repeat("x", 64)
	const one = " mcp A { @doc(\"x\") tool One {\nrequest R } }"
	for src, want := range map[string][]string{
		`type R { state string @json("filter[state]") }` + one:                       {`R.state of tool A.One is "filter[state]"`},
		`type R { a int @json("$a")  b int @json("a b")  c int @json("a/b") }` + one: {`R.a of tool A.One is "$a"`, `R.b of tool A.One is "a b"`, `R.c of tool A.One is "a/b"`},
		`type B { size int @json("größe") } type R { B }` + one:                      {`R.size of tool A.One is "größe"`},
		`type R { x` + long + ` int }` + one:                                         {`R.x` + long + ` of tool A.One is "x` + long + `"`},
		`type R { ` + long + ` int  a int @json("x.y-z_1") }` + one:                  nil,
		`type N { a int @json("$a") } type R { n N }` + one:                          nil,
		`type R { x` + long + ` int @sensitive }` + one:                              nil,
		`type R { a int @json("$a") } mcp A { @doc("x") tool One { response R } }`:   nil,
		`type R { a int @json("$a") } service S { post One /one { request R } }`:     nil,
		`type R { a int @json("$a") } event E { payload R }`:                         nil,
	} {
		_, diags := Analyze(parseFiles(t, src))
		var got []string
		for _, d := range errorsOf(diags) {
			if d.Code != CodeToolArgumentName || d.Pos.Line != 2 || d.Pos.Column != 9 {
				t.Errorf("%s: unexpected %+v", src, d)
			}
			msg := strings.TrimSuffix(d.Msg, " to an AI client, which takes only ASCII letters, digits, `_`, `.` and `-`, 64 at most - name it with @json, or give the tool a type without it")
			got = append(got, strings.TrimPrefix(msg, "argument "))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: errors = %q, want %q", src, got, want)
		}
	}
	// A bound field is reported as one alone.
	expectNoCode(t, "type R { x"+long+" string @query }"+one, CodeToolArgumentName)
}

// The type of a tool's request may not contain itself, as an AI reads one
// schema with every type in place: the clause names the way back. A type used
// twice ends, one a @sensitive field holds is no argument, and a response has
// no schema.
func TestToolRequestRecursionRejected(t *testing.T) {
	ladder := "type L0 { v int }"
	for i := range 64 {
		ladder += fmt.Sprintf(" type L%d { a L%d  b L%[2]d }", i+1, i)
	}
	for name, c := range map[string]struct{ types, clauses, way string }{
		"array":         {"type R { kids R[] }", "request R", "request R of tool A.One: R.kids holds R again"},
		"optional":      {"type R { next R? }", "request R", "request R of tool A.One: R.next holds R again"},
		"map":           {"type R { byName map<string, R> }", "request R", "request R of tool A.One: R.byName holds R again"},
		"mutual":        {"type R { b B } type B { r R[] }", "request R", "request R of tool A.One: R.b.r holds R again"},
		"below":         {"type R { a int  n N } type N { kids N[] }", "request R", "request R of tool A.One: R.n.kids holds N again"},
		"second branch": {"type R { x X  n N } type X { v int } type N { x X  kids N[] }", "request R", "request R of tool A.One: R.n.kids holds N again"},
		"generic":       {"type Tree<T> { v T  kids Tree<T>[] }", "request Tree<string>", "request Tree<string> of tool A.One: Tree<string>.kids holds Tree again"},
		"argument":      {"type Box<T> { v T } type R { box Box<R>? }", "request R", "request R of tool A.One: R.box.v holds R again"},
		"mixin":         {"type Base { kids R[] } type R { Base }", "request R", "request R of tool A.One: R.kids holds R again"},
		"used twice":    {types: "type R { a N  b N  m map<string, N> } type N { v int }", clauses: "request R"},
		"two instances": {types: "type Box<T> { v T } type R { b Box<Box<int>> }", clauses: "request R"},
		"sensitive":     {types: "type R { id string  parent R? @sensitive }", clauses: "request R"},
		"many paths":    {types: ladder, clauses: "request L64"},
		"response":      {types: "type Q { id string } type R { kids R[] }", clauses: "request Q  response R"},
	} {
		t.Run(name, func(t *testing.T) {
			_, diags := Analyze(parseFiles(t, c.types+"\nmcp A { @doc(\"x\") tool One {\n"+c.clauses+" } }"))
			got := errorsOf(diags)
			if c.way == "" {
				expectNoDiags(t, got)
				return
			}
			want := c.way + ", but the schema an AI reads writes every type out in place, so it would never end - give the tool a type that does not contain itself"
			if len(got) != 1 || got[0].Code != CodeToolRecursiveRequest || got[0].Msg != want || got[0].Pos.Line != 3 {
				t.Errorf("errors = %+v, want one %s at the request: %s", got, CodeToolRecursiveRequest, want)
			}
		})
	}
}

// A type of another package is followed as its own package spells it, and the
// recursion is reported where the tool names it.
func TestToolRequestRecursionAcrossPackages(t *testing.T) {
	root, files := projectFixture(t, map[string]string{
		"shared/s.craftgo": "package shared\ntype Node { kids Node[]  leaf Leaf }\ntype Leaf { v int }",
		"api.craftgo":      "package api\ntype R { root shared.Node }\nmcp A { @doc(\"x\") tool One { request R } @doc(\"x\") tool Two { request shared.Leaf } }",
	})
	_, diags := AnalyzeProject(files, Options{DesignRoot: root})
	got := errorsOf(diags)
	if len(got) != 1 || got[0].Pos.Filename != filepath.Join(root, "api.craftgo") || !strings.Contains(got[0].Msg, "R.root.kids holds Node again") {
		t.Errorf("errors = %+v, want the recursion of shared.Node at api's request", got)
	}
}

// Each field a user cannot fill in is refused at the ask, whether the form, a
// mixin of it or a type argument spells it.
func TestToolFormFieldRejected(t *testing.T) {
	const (
		value  = ", but a field of a form is one value: a string, a bool, a number, a datetime, an enum of strings or a scalar over one of these"
		number = ", an enum of numbers, but a form offers strings to pick from - give the enum string values"
		secret = " is @sensitive, but a form must not ask for a secret, as the answer passes through the user's AI client - leave the field out"
		bound  = ", but an answer is one JSON message with no path, query, header, cookie or form part - drop the binding, or ask with a type without it"
	)
	for name, c := range map[string]struct {
		types, ref string
		want       []string
	}{
		"array":             {"type F { v string[] }", "F", []string{"F.v is `string[]`" + value}},
		"optional array":    {"type F { v int[]? }", "F", []string{"F.v is `int[]?`" + value}},
		"map":               {"type F { v map<string, int> }", "F", []string{"F.v is `map<string, int>`" + value}},
		"struct":            {"type N { v int } type F { n N }", "F", []string{"F.n is `N`" + value}},
		"generic struct":    {"type Box<T> { v T } type F { b Box<int>? }", "F", []string{"F.b is `Box<int>?`" + value}},
		"any":               {"type F { v any }", "F", []string{"F.v is `any`" + value}},
		"bytes":             {"type F { v bytes }", "F", []string{"F.v is `bytes`" + value}},
		"raw bytes":         {"type F { v bytes @format(raw) }", "F", []string{"F.v is `bytes`" + value}},
		"scalar over bytes": {"scalar B bytes type F { v B }", "F", []string{"F.v is `B`" + value}},
		"file":              {"type F { v file }", "F", []string{"F.v is `file`" + value}},
		"enum of numbers":   {"enum E { One = 1 } type F { v E? }", "F", []string{"F.v is `E?`" + number}},
		"enum array":        {"enum E { One = 1 } type F { v E[] }", "F", []string{"F.v is `E[]`" + value}},
		"empty enum value":  {`enum E { One = "one"  None = "" } type F { v E? }`, "F", []string{"F.v is `E?`, whose value None is empty, but a form has no empty value to pick - give None a text, or ask with an enum without it"}},
		"sensitive":         {"type F { pin string @sensitive }", "F", []string{"F.pin" + secret}},
		"path":              {"type F { v string @path }", "F", []string{"F.v binds @path" + bound}},
		"query":             {"type F { v string @query }", "F", []string{"F.v binds @query" + bound}},
		"header":            {`type F { v string @header("X-V") }`, "F", []string{"F.v binds @header" + bound}},
		"cookie":            {`type F { v cookie @cookie("v") }`, "F", []string{"F.v binds @cookie" + bound}},
		"form":              {"type F { v file @form }", "F", []string{"F.v binds @form" + bound}},
		"mixin":             {"type In { pin string @sensitive } type F { In  id string }", "F", []string{"F.pin" + secret}},
		"argument":          {"type Box<T> { v T  w T }", "Box<int[]>", []string{"Box<int[]>.v is `int[]`" + value, "Box<int[]>.w is `int[]`" + value}},
		"cookie argument":   {"type Box<T> { v T }", "Box<cookie>", []string{"Box<cookie>.v is `cookie`" + value}},
		"mixin argument":    {"type N {} type Box<T> { v T } type F { Box<N> }", "F", []string{"F.v is `N`" + value}},
		"two fields":        {"type F { pin string @sensitive  id string  tags string[] }", "F", []string{"F.pin" + secret, "F.tags is `string[]`" + value}},
	} {
		t.Run(name, func(t *testing.T) {
			_, diags := Analyze(parseFiles(t, c.types+"\nmcp A { @doc(\"x\") tool One {\nask "+c.ref+" } }"))
			var got []string
			for _, d := range errorsOf(diags) {
				if d.Code != CodeToolForm || d.Pos.Line != 3 || d.Pos.Column != 5 {
					t.Errorf("unexpected %+v", d)
				}
				got = append(got, strings.TrimPrefix(d.Msg, "ask "+c.ref+" of tool A.One: "))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("errors = %q, want %q", got, c.want)
			}
		})
	}
}

// Only a `type` has fields to ask for; the type that would hold the value of
// another is told, or a string for one that no form takes.
func TestToolFormMustBeAType(t *testing.T) {
	const decls = "scalar Note string scalar Blob bytes enum Why { Broken } enum Level { One = 1 } enum Blank { No = \"\" }\n"
	for ref, c := range map[string]struct{ kind, value string }{
		"string": {"built-in primitive", "string"}, "datetime": {"built-in primitive", "datetime"}, "file": {"built-in primitive", "string"},
		"Note": {"scalar", "Note"}, "Blob": {"scalar", "string"}, "Why": {"enum", "Why"}, "Level": {"enum", "string"}, "Blank": {"enum", "string"},
	} {
		_, diags := Analyze(parseFiles(t, decls+"mcp A { @doc(\"x\") tool One { ask "+ref+" } }"))
		want := "the ask of tool A.One names the " + c.kind + " " + ref + ", which has no fields to fill in - wrap it in a type (`type Form { value " + c.value + " }`)"
		if len(diags) != 1 || diags[0].Code != CodeToolForm || diags[0].Msg != want || diags[0].Pos.Line != 2 {
			t.Errorf("ask %s: diagnostics = %v, want one %s: %s", ref, diags, CodeToolForm, want)
		}
	}
}

// A form takes every single value, optional or not, and none at all, and its
// fields need no @doc. A tool may ask with the type another one reads.
func TestToolFormAccepted(t *testing.T) {
	mustClean(t, `scalar Note string @maxLength(80)
scalar Cents int64
enum Why { Broken  Late }
enum Size { small = "S"  large = "L" }
type Base { sure bool  at datetime? }
type Refund<T> {
	Base
	note Note?
	cents Cents? @default(100)
	ratio float32 @gte(0)
	count uint8 @nullable
	size Size
	extra T
}
type None {}
type Given { @doc("The note.") note Note }
mcp A {
	@doc("x") tool One { ask Refund<Why> }
	@doc("x") tool Two { ask None }
	@doc("x") tool Three { request Given  ask Given  response Given }
}`)
}

// The fields of a form are resolved where they are declared, and what is wrong
// with them is told where the tool asks.
func TestToolFormAcrossPackages(t *testing.T) {
	got := projectReport(t, map[string]string{
		"shared/s.craftgo": `package shared
scalar Note string
enum Why { Broken }
enum Level { One = 1 }
type Base<T> { note Note  why Why  extra T }
type Bad { Base<Level>  pin Note @sensitive }`,
		"a.craftgo": `package a
type Form { shared.Base<shared.Note> }
enum Level { One }
mcp A {
	@doc("x") tool One { ask Form }
	@doc("x") tool Two { ask shared.Base<Level> }
	@doc("x") tool Three { ask shared.Bad }
	@doc("x") tool Four { ask shared.Note }
}`,
	})
	want := []string{
		"a.craftgo:7 tool/form ask shared.Bad of tool A.Three: shared.Bad.extra is `Level`",
		"a.craftgo:7 tool/form ask shared.Bad of tool A.Three: shared.Bad.pin is @sensitive",
		"a.craftgo:8 tool/form the ask of tool A.Four names the scalar shared.Note",
	}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %q, want %q", got, want)
	}
}

// A form, or a field of one, of a type nothing declares is reported as that.
func TestToolFormOfAnUnknownType(t *testing.T) {
	for _, src := range []string{
		`mcp A { @doc("x") tool One { ask Nope } }`,
		`mcp A { @doc("x") tool One { ask F } } type F { v Nope }`,
		`mcp A { @doc("x") tool One { ask Box<Nope> } } type Box<T> { v T }`,
	} {
		if _, diags := Analyze(parseFiles(t, src)); len(diags) != 1 || diags[0].Code != CodeRefUnknownSymbol {
			t.Errorf("%s: diagnostics = %v, want one %s", src, diags, CodeRefUnknownSymbol)
		}
	}
}

// Two tools of one mcp block with one name for an AI client are refused once:
// of one file by the file rule, of two at the later tool, and of one DSL name as
// a duplicate.
func TestToolNameClash(t *testing.T) {
	const clash = `tools "GetURL" and "GetUrl" of mcp OrderDesk are both get_url to an AI client - rename one`
	for name, c := range map[string]struct {
		src, fileCase string
		codes         []string
		clash         string // the text of the clash
	}{
		"two groups": {src: `@group("a") mcp OrderDesk { @doc("x") tool GetURL {} } @group("b") extend mcp OrderDesk {
@doc("x") tool GetUrl {} }`, codes: []string{CodeToolNameClash}, clash: clash},
		"own directory beside a group": {src: `mcp OrderDesk { @doc("x") tool GetURL {} } @group("b") extend mcp OrderDesk {
@doc("x") tool GetUrl {} }`, codes: []string{CodeToolNameClash}, clash: clash},
		"one block, two files": {src: `mcp OrderDesk { @doc("x") tool ListSKUs {}
@doc("x") tool ListSkus {} }`, codes: []string{CodeToolNameClash},
			clash: `tools "ListSKUs" and "ListSkus" of mcp OrderDesk are both list_skus to an AI client - rename one`},
		"one block":                   {src: `mcp OrderDesk { @doc("x") tool GetURL {} @doc("x") tool GetUrl {} }`, codes: []string{CodeMethodNameClash, CodeMethodNameClash}},
		"a group of the block's name": {src: `mcp OrderDesk { @doc("x") tool GetURL {} } @group("order_desk") extend mcp OrderDesk { @doc("x") tool GetUrl {} }`, codes: []string{CodeMethodNameClash, CodeMethodNameClash}},
		"a group of its name in another case": {src: `mcp OrderDesk { @doc("x") tool GetURL {} } @group("order_desk") extend mcp OrderDesk {
@doc("x") tool GetUrl {} }`, fileCase: idents.FileCaseKebab, codes: []string{CodeToolNameClash}, clash: clash},
		"one DSL name": {src: `mcp OrderDesk { @doc("x") tool GetURL {} } @group("b") extend mcp OrderDesk { @doc("x") tool GetURL {} }`, codes: []string{CodeServiceDuplicateMethod}},
		"two blocks":   {src: `mcp OrderDesk { @doc("x") tool GetURL {} } mcp Other { @doc("x") tool GetUrl {} }`},
		"two methods":  {src: `service OrderDesk { get GetURL /a {} } @group("b") extend service OrderDesk { get GetUrl /b {} }`},
	} {
		t.Run(name, func(t *testing.T) {
			_, diags := AnalyzeProject(parseFiles(t, c.src), Options{FileCase: c.fileCase})
			if got := codes(diags); !slices.Equal(got, c.codes) {
				t.Fatalf("diagnostics = %v, want codes %v", diags, c.codes)
			}
			if d := findCode(diags, CodeToolNameClash); d != nil && (!d.IsError() || d.Msg != c.clash || d.Pos.Line != 2 || len(d.Related) != 1 || d.Related[0].Pos.Line != 1) {
				t.Errorf("got %+v, want the error %q at the second tool, related to the first", d, c.clash)
			}
		})
	}
}

// An AI client takes a tool's name of 128 characters, the underscores between
// its words included, and no longer one.
func TestToolNameLength(t *testing.T) {
	name := "Get" + strings.Repeat("x", 12) + strings.Repeat("Abcdefg", 14)
	if n := len(idents.ToolName(name)); n != 127 {
		t.Fatalf("ToolName has %d characters, want 127", n)
	}
	mustClean(t, `mcp A { @doc("x") tool `+name+`h {} }`)
	d := expectError(t, `mcp A { @doc("x") tool `+name+`hi {} }`, CodeToolNameLength)
	expectMessage(t, d, `hi" of mcp A has a name of 129 characters for an AI client, which takes at most 128`)
}

// @additive and @idempotent say how a call changes things, which @readOnly
// denies: the later of the two is reported, one an extend block gives its tools
// against the tool's own, and a pair the block writes at the block alone.
func TestToolHintConflicts(t *testing.T) {
	const tail = " says how a call changes things, but @readOnly says it changes nothing - drop one of the two"
	type report struct {
		line         int
		msg, related string
	}
	for src, want := range map[string][]report{
		"mcp A {\n@readOnly\n@additive\n@doc(\"x\") tool One {} }":   {{3, "@additive on tool A.One", "@readOnly declared here"}},
		"mcp A {\n@idempotent\n@readOnly\n@doc(\"x\") tool One {} }": {{3, "@idempotent on tool A.One", "@idempotent declared here"}},
		"mcp A {\n@readOnly\n@additive\n@idempotent\n@doc(\"x\") tool One {} }": {
			{3, "@additive on tool A.One", "@readOnly declared here"}, {4, "@idempotent on tool A.One", "@readOnly declared here"}},
		"mcp A {}\n@readOnly\nextend mcp A {\n@additive\n@doc(\"x\") tool One {} @doc(\"x\") tool Two {} }":                   {{4, "@additive on tool A.One", "@readOnly declared here"}},
		"mcp A {}\n@additive\nextend mcp A {\n@readOnly\n@doc(\"x\") tool One {} @doc(\"x\") tool Two {} }":                   {{4, "@additive on tool A.One", "@additive declared here"}},
		"mcp A {}\n@readOnly\n@additive\nextend mcp A { @doc(\"x\") tool One {} @doc(\"x\") tool Two {} }":                    {{3, "@additive on extend mcp A", "@readOnly declared here"}},
		"mcp A { @additive @idempotent @closedWorld @doc(\"x\") tool One {} @readOnly @closedWorld @doc(\"x\") tool Two {} }": nil,
	} {
		_, diags := Analyze(parseFiles(t, src))
		var got []report
		for _, d := range diags {
			if d.Code != CodeDecoratorConflict || d.Severity != lexer.SeverityError || len(d.Related) != 1 {
				t.Errorf("%s: unexpected %+v", src, d)
				continue
			}
			got = append(got, report{d.Pos.Line, strings.TrimSuffix(d.Msg, tail), d.Related[0].Msg})
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %+v, want %+v", src, got, want)
		}
	}
	expectNoCode(t, "service S { @readOnly @additive get One /o {} }", CodeDecoratorConflict)
}

// warned returns the line and text of each warning of code among diags.
func warned(diags []Diagnostic, code string) []string {
	var out []string
	for _, d := range diags {
		if d.Code == code && d.Severity == lexer.SeverityWarning {
			out = append(out, fmt.Sprintf("%d %s", d.Pos.Line, d.Msg))
		}
	}
	return out
}

// An argument of a tool, a nested one too, that neither has a @doc nor is of a
// type with one is warned of at its field, once however many tools take it. A
// @sensitive field is no argument, and a @hidden tool tells an AI of none.
func TestToolArgumentWithoutDocWarned(t *testing.T) {
	const tool = "\nmcp A { @doc(\"x\") tool One { request R } }"
	for name, c := range map[string]struct {
		src  string
		want []string
	}{
		"none":            {"type R {\nid string }" + tool, []string{"2 R.id of tool A.One"}},
		"comment":         {"type R {\n// The number.\nid string }" + tool, []string{"3 R.id of tool A.One"}},
		"blank":           {"type R {\n@doc(\" \") id string }" + tool, []string{"2 R.id of tool A.One"}},
		"own":             {"type R { @doc(\"x\") id string }" + tool, nil},
		"type":            {`@doc("x") type N { @doc("x") v int } type R { n N  o N?  l N[]  m map<string, N> }` + tool, nil},
		"enum":            {`@doc("x") enum E { V } type R { e E }` + tool, nil},
		"scalar":          {`@doc("x") scalar S string type R { s S }` + tool, nil},
		"type without":    {"type N { @doc(\"x\") v int } scalar S string enum E { @doc(\"x\") V } type R {\nn N\ns S\ne E }" + tool, []string{"2 R.n of tool A.One", "3 R.s of tool A.One", "4 R.e of tool A.One"}},
		"map key":         {"@doc(\"x\") scalar K string type R {\nm map<K, int> }" + tool, []string{"2 R.m of tool A.One"}},
		"nested":          {"@doc(\"x\") type N {\nv int } type R { ns N[] }" + tool, []string{"2 R.ns.v of tool A.One"}},
		"mixin":           {"type Base {\nid string } type R { Base }" + tool, []string{"2 R.id of tool A.One"}},
		"two instances":   {"@doc(\"x\") type Box<T> {\nv T } type R { a Box<int>  b Box<string> }" + tool, []string{"2 R.a.v of tool A.One"}},
		"generic of type": {`@doc("x") scalar S string type Box<T> { v T } mcp A { @doc("x") tool One { request Box<S> } }`, nil},
		"sensitive":       {`type N { v int } type R { id string @sensitive  n N @sensitive }` + tool, nil},
		"response":        {`type R { id string } mcp A { @doc("x") tool One { response R } }`, nil},
		"method":          {`type R { id string } service S { post One /one { request R } }`, nil},
		"hidden":          {`type R { id string } mcp A { @doc("x") @hidden tool One { request R } }`, nil},
		"hidden extend":   {`type R { id string } mcp A {} @hidden extend mcp A { @doc("x") tool One { request R } }`, nil},
		"three tools": {"type R {\nid string } mcp A { @doc(\"x\") @hidden tool Zero { request R } @doc(\"x\") tool One { request R } @doc(\"x\") tool Two { request R } }" +
			" mcp B { @doc(\"x\") tool Six { request R } }", []string{"2 R.id of tool A.One"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, diags := Analyze(parseFiles(t, c.src))
			expectNoDiags(t, errorsOf(diags))
			got := warned(diags, CodeToolArgumentDocMissing)
			for i, w := range got {
				got[i] = strings.Replace(strings.TrimSuffix(w, " has no @doc, so an AI sees only its name and type - say what to send"), "argument ", "", 1)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("warnings = %q, want %q; all: %v", got, c.want, diags)
			}
		})
	}
}

// A field a binding takes out of the arguments, or of a type no package
// declares, is refused, and no warning about arguments stands beside that.
func TestRefusedArgumentDrawsNoWarning(t *testing.T) {
	for types, code := range map[string]string{
		"type In { page int @query } type R { id string @header  in In @doc(\"x\") }": CodeToolBinding,
		"type R { @doc(\"x\") id nope.T }":                                            CodeRefUnknownPackage,
	} {
		_, diags := Analyze(parseFiles(t, types+` mcp A { @doc("x") tool One { request R } }`))
		if len(diags) != 1 || diags[0].Code != code {
			t.Errorf("%s: diagnostics = %v, want one %s", types, diags, code)
		}
	}
}

// A field of another package is warned of in its own file, once for the blocks
// of every package that take it.
func TestToolArgumentAcrossPackagesWarnedOnce(t *testing.T) {
	root, files := projectFixture(t, map[string]string{
		"shared/s.craftgo": "package shared\n@doc(\"x\") scalar ID string\ntype Page<T> { id ID  item T\nsize int }",
		"b.craftgo":        "package b\nmcp B { @doc(\"x\") tool Two { request shared.Page<shared.ID> } }",
		"a.craftgo":        "package a\nmcp A { @doc(\"x\") tool One { request shared.Page<shared.ID> } }",
	})
	_, diags := AnalyzeProject(files, Options{DesignRoot: root})
	got := warned(diags, CodeToolArgumentDocMissing)
	if len(got) != 1 || !strings.HasPrefix(got[0], "4 argument shared.Page<shared.ID>.size of tool A.One ") ||
		findCode(diags, CodeToolArgumentDocMissing).Pos.Filename != filepath.Join(root, "shared/s.craftgo") {
		t.Errorf("warnings = %q, want one of size, in shared's file; all: %v", got, diags)
	}
}

// @errors on a tool, or on a block that gives it to its tools, warns at the name
// of an error without a @doc, the text an AI reads of a failed call. The errors
// of a method are for people.
func TestToolErrorWithoutDocWarned(t *testing.T) {
	const gone = `@errors: error Gone has no @doc, so naming it here tells an AI nothing - add one that says what to do when a call fails with it`
	for src, want := range map[string][]string{
		"error NotFound Gone mcp A { @doc(\"x\")\n@errors(Gone) tool One {} }":                                         {"2 " + gone},
		"// Gone.\nerror NotFound Gone mcp A { @doc(\"x\")\n@errors(Gone) tool One {} }":                               {"3 " + gone},
		"@doc(\" \") error NotFound Gone mcp A { @doc(\"x\")\n@errors(Gone) tool One {} }":                             {"2 " + gone},
		"error NotFound Gone mcp A { @doc(\"x\") @hidden\n@errors(Gone) tool One {} }":                                 {"2 " + gone},
		"error NotFound Gone mcp A {}\n@errors(Gone) extend mcp A { @doc(\"x\") tool One {} @doc(\"x\") tool Two {} }": {"2 " + gone},
		`@doc("x") error NotFound Gone mcp A { @doc("x") @errors(Gone) tool One {} }`:                                  nil,
		`error NotFound Gone service S { @errors(Gone) get One /one {} }`:                                              nil,
		`error NotFound Gone service S {} @errors(Gone) extend service S { get One /one {} }`:                          nil,
		`mcp A { @doc("x") @errors(Missing) tool One {} }`:                                                             nil,
	} {
		_, diags := Analyze(parseFiles(t, src))
		if got := warned(diags, CodeToolErrorDocMissing); !slices.Equal(got, want) {
			t.Errorf("%s: warnings = %q, want %q; all: %v", src, got, want, diags)
		}
	}
}

// Each @doc and @deprecated an AI reads of a block is searched, once, for the
// tools it names, and no other text.
func TestToolTextsRead(t *testing.T) {
	const tool = ` mcp A { @doc("x") tool One { request R } }`
	for name, c := range map[string]struct {
		src  string
		read bool
	}{
		"block":            {"\n@doc(TEXT)\nmcp A { @doc(\"x\") tool One {} }", true},
		"tool":             {"mcp A {\n@doc(TEXT)\ntool One {} }", true},
		"deprecated tool":  {"mcp A { @doc(\"x\")\n@deprecated(TEXT)\ntool One {} }", true},
		"argument":         {"type R {\n@doc(TEXT)\nid string }" + tool, true},
		"old argument":     {"type R { @doc(\"x\")\n@deprecated(TEXT)\nid string }" + tool, true},
		"nested argument":  {"type N {\n@doc(TEXT)\nid string } type R { @doc(\"x\") n N[] }" + tool, true},
		"two instances":    {"@doc(\"x\") type Box<T> {\n@doc(TEXT)\nv T } type R { a Box<int>  b Box<string> }" + tool, true},
		"request":          {"type I { @doc(\"x\") id string }\n@doc(TEXT)\ntype R { I }" + tool, true},
		"argument's type":  {"type I { @doc(\"x\") id string }\n@doc(TEXT)\ntype N { I } type R { @doc(\"x\") n map<string, N> }" + tool, true},
		"scalar":           {"\n@doc(TEXT)\nscalar S string type R { s S?  t S[] }" + tool, true},
		"enum":             {"\n@doc(TEXT)\nenum E { V } type R { e E }" + tool, true},
		"enum value":       {"enum E { V\n@doc(TEXT)\nW } type R { @doc(\"x\") e E }" + tool, true},
		"error":            {"\n@doc(TEXT)\nerror NotFound Gone mcp A { @doc(\"x\") @errors(Gone) tool One {} @doc(\"x\") @errors(Gone) tool Two {} }", true},
		"summary":          {"mcp A { @doc(\"x\")\n@summary(TEXT)\ntool One {} }", false},
		"empty block":      {"\n@doc(TEXT)\nmcp A {}", false},
		"hidden tool":      {"mcp A {\n@doc(TEXT)\n@hidden tool One {} }", false},
		"hidden argument":  {"type R {\n@doc(TEXT)\nid string } mcp A { @doc(\"x\") @hidden tool One { request R } }", false},
		"sensitive":        {"type N {\n@doc(TEXT)\nid string } type R { @sensitive n N }" + tool, false},
		"sensitive itself": {"type R {\n@doc(TEXT)\nid string @sensitive }" + tool, false},
		"response":         {"type R {\n@doc(TEXT)\nid string } mcp A { @doc(\"x\") tool One { response R } }", false},
		"ask":              {"type R {\n@doc(TEXT)\nid string } mcp A { @doc(\"x\") tool One { ask R } }", false},
		"map key":          {"\n@doc(TEXT)\nscalar K string type R { @doc(\"x\") m map<K, int> }" + tool, true},
		"error's field":    {"@doc(\"x\") error NotFound Gone {\n@doc(TEXT)\nid string } mcp A { @doc(\"x\") @errors(Gone) tool One {} }", false},
		"method":           {"service S {\n@doc(TEXT)\nget One /one {} }", false},
		"another's design": {"type R {\n@doc(TEXT)\nid string } service S { post One /one { request R } }", false},
	} {
		t.Run(name, func(t *testing.T) {
			src := strings.Replace(c.src, "TEXT", `"Call open_ticket."`, 1) + ` mcp Desk { @doc("x") tool OpenTicket {} }`
			_, diags := Analyze(parseFiles(t, src))
			expectNoDiags(t, errorsOf(diags))
			var want []string
			if c.read {
				kind := "doc"
				if strings.Contains(c.src, "@deprecated(TEXT)") {
					kind = "deprecated"
				}
				want = []string{"2 @" + kind + " names open_ticket, but mcp A lists no tool of that name - an AI that reads it would try to call it"}
			}
			if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) {
				t.Errorf("warnings = %q, want %q; all: %v", got, want, diags)
			}
			if d := findCode(diags, CodeToolUnknownName); d != nil && (d.End.Line != 2 || d.End.Column <= d.Pos.Column) {
				t.Errorf("the warning ends at %v, want the end of the decorator", d.End)
			}
		})
	}
}

// A text names a tool the AI cannot call with the name of a hidden one, of
// another block's, or one a slip or a rename left, and with a listed one's DSL
// name. A name the block's types and errors declare is none of these, and
// neither is a word of prose or a part of a URL, a path, an address, a file
// name, a flag or an assignment.
func TestToolTextNamesUnlistedTool(t *testing.T) {
	const design = `
enum State { sold_out  PlaceOrder }
enum Bill { Paid = "paid_out"  paid_late = "late" }
type Wait { retry_after int }
error Conflict Late { Wait }
type R { unitPrice int @json("unit_price")  unit_count int @json("count")  state State  bill Bill }
type Page<T> { page_items T[]  page_size int }
type Item { item_name string  _item_no int  code string @json("return[item_code]") }
@doc(TEXT)
mcp A {
	@doc("x") @errors(Late) tool ListOrders { request R }
	@doc("x") @hidden tool GetSecret {}
}
extend mcp A { @doc("x") tool PlaceOrder { response Page<Item> } @doc("x") tool ReturnV2 {} }
mcp B { @doc("x") tool SoldItems {} @doc("x") tool MoveMyStock {} @doc("x") tool Cancel {}
	@doc("x") tool CheckOut {} @doc("x") tool ComeLate {} @doc("x") tool LookAfter {} @doc("x") tool SetPrice {} @doc("x") tool SetCount {}
	@doc("x") tool SetSize {} @doc("x") tool SetName {} @doc("x") tool SetNo {} @doc("x") tool SetCode {} }`
	unlisted := func(word string) string {
		return "9 @doc names " + word + ", but mcp A lists no tool of that name - an AI that reads it would try to call it"
	}
	for text, want := range map[string][]string{
		"Call list_orders, then place_order or return_v2.":                         nil,
		"Call `get_secret` first.":                                                 {unlisted("get_secret")},
		"A get_secret-only token.":                                                 {unlisted("get_secret")},
		"Gọi get_secret trước, rồi (sold_items).":                                  {unlisted("get_secret"), unlisted("sold_items")},
		"See list_order, as list_order is newer.":                                  {unlisted("list_order")},
		"Call list_ordesr.":                                                        {unlisted("list_ordesr")},
		"Call find_orders or move_my_goods.":                                       {unlisted("find_orders"), unlisted("move_my_goods")},
		"A place_id, a check_in, a list_total and move_on.":                        nil,
		"The order_line_id of a line.":                                             nil,
		"list_ordersで取得。 list_orders를 호출.":                                         nil,
		"先调用list_order。":                                                           {unlisted("list_order")},
		"Call ListOrders first.":                                                   {"9 @doc names the tool ListOrders, which an AI knows as list_orders - write that"},
		"One of sold_out, paid_out, paid_late, PlaceOrder.":                        nil,
		"The unit_price times unit_count.":                                         nil,
		"Stop for retry_after seconds.":                                            nil,
		"The page_items have page_size item_name.":                                 nil,
		"Sort by created_at, in en_us or utf_8.":                                   nil,
		"Ask before you cancel.":                                                   nil,
		"LIST_ORDERS, list-orders and listOrders.":                                 nil,
		"The return[item_code] and the _item_no.":                                  nil,
		"Help: http://localhost/get_secret or (shop.com/get_secret).":              nil,
		"Logs: /var/get_secret, `~/get_secret`, ../get_secret and C:\\get_secret.": nil,
		"Upload get_secret.csv, read page.get_secret, ask get_secret@shop.com.":    nil,
		"Pass --get_secret, `--get_secret` or get_secret=1.":                       nil,
		"Call _get_secret_, or __get_secret__.":                                    {unlisted("get_secret")},
		"Call _ListOrders_.":                                                       {"9 @doc names the tool ListOrders, which an AI knows as list_orders - write that"},
		"Call *get_secret*, \"list_order()\" or sold_items(id=5).":                 {unlisted("get_secret"), unlisted("list_order"), unlisted("sold_items")},
		"Call list_order/get_orders.":                                              {unlisted("get_orders"), unlisted("list_order")},
		"詳細はhttps://shop.com/get_secret。先にget_secretを呼ぶ。":                          {unlisted("get_secret")},
	} {
		_, diags := Analyze(parseFiles(t, strings.Replace(design, "TEXT", fmt.Sprintf("%q", text), 1)))
		expectNoDiags(t, errorsOf(diags))
		if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) {
			t.Errorf("%s: warnings = %q, want %q; all: %v", text, got, want, diags)
		}
		if d := findCode(diags, CodeToolUnknownName); d != nil && d.End.Column <= d.Pos.Column {
			t.Errorf("%s: the warning ends at %v, want the end of the decorator", text, d.End)
		}
	}
}

// The header an error answers with is nothing an AI reads, so a text with its name
// names a tool.
func TestToolTextNamesAHeader(t *testing.T) {
	_, diags := Analyze(parseFiles(t, `@doc("x") error TooManyRequests Busy { wait int @header("retry_after") }
@doc("When it is busy, call retry_after.")
mcp A { @doc("x") @errors(Busy) tool One {} }
mcp B { @doc("x") tool RetryAfter {} }`))
	want := []string{"2 @doc names retry_after, but mcp A lists no tool of that name - an AI that reads it would try to call it"}
	if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) || len(diags) != 1 {
		t.Errorf("diagnostics = %v, want %q", diags, want)
	}
}

// Names are looked up as each package spells them, and a text of a type two
// blocks share is warned of for each that does not list the tool.
func TestToolTextsAcrossPackages(t *testing.T) {
	root, files := projectFixture(t, map[string]string{
		"shared/s.craftgo": "package shared\ntype Wait { retry_after int }\n@doc(\"Stop for retry_after, then call retry_job.\")\nerror Conflict Late { Wait }\ntype Plan { step Step }\ntype Step { retry_count int }",
		"a.craftgo":        "package a\nmcp A { @doc(\"Give a retry_count.\") @errors(shared.Late) tool One { request shared.Plan } }\nmcp Jobs { @doc(\"x\") @errors(Late) tool RetryJob {} @doc(\"x\") tool LookAfter {} @doc(\"x\") tool SetCount {} }",
		"b.craftgo":        "package b\nmcp B { @doc(\"x\") @errors(Late) tool One {} }",
	})
	_, diags := AnalyzeProject(files, Options{DesignRoot: root})
	got := warned(diags, CodeToolUnknownName)
	if len(got) != 2 || !strings.HasPrefix(got[0], "3 @doc names retry_job, but mcp A ") || !strings.HasPrefix(got[1], "3 @doc names retry_job, but mcp B ") {
		t.Errorf("warnings = %q, want retry_job for A and B, at shared's error; all: %v", got, diags)
	}
}

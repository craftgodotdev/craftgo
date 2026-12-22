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

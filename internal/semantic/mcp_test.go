package semantic

import (
	"slices"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
)

// An mcp block is looked up as its own kind, and [ServiceInfo.MCP] tells it
// from a service.
func TestMCPIsItsOwnKind(t *testing.T) {
	pkg := mustClean(t, `service S { get List /l {} }
mcp A { @doc("x") tool One {} }
extend mcp A { @doc("x") tool Two {} }`)
	if n := len(pkg.Services["A"].Methods); n != 2 {
		t.Errorf("mcp A has %d tools, want the primary's and the extend block's", n)
	}
	for kinds, want := range map[DeclKind][]string{
		ServiceDecls: {"S"},
		MCPDecls:     {"A"},
		AnyDecl:      {"A", "S"},
	} {
		var got []string
		for _, d := range pkg.Decls(kinds) {
			got = append(got, d.DeclName())
		}
		if !slices.Equal(got, want) {
			t.Errorf("Decls(%b) = %v, want %v", kinds, got, want)
		}
		for _, name := range []string{"A", "S"} {
			if found := pkg.Decl(name, kinds) != nil; found != slices.Contains(want, name) {
				t.Errorf("Decl(%s, %b) found = %v, want %v", name, kinds, found, !found)
			}
		}
	}
	for _, c := range []struct {
		svc  *ServiceInfo
		want bool
	}{
		{pkg.Services["A"], true},
		{pkg.Services["S"], false},
		{nil, false},
		{&ServiceInfo{Extends: []*ast.ServiceDecl{{Name: "X", Extend: true, MCP: true}}}, false},
	} {
		if got := c.svc.MCP(); got != c.want {
			t.Errorf("(%+v).MCP() = %v, want %v", c.svc, got, c.want)
		}
	}
}

// An `extend` written with the other keyword than its primary is refused where
// it stands, whichever file is read first, and none of its members is merged.
func TestExtendOfTheOtherKindRefused(t *testing.T) {
	for _, c := range []struct{ primary, extend, msg string }{
		{"service A { get List /l {} }", `extend mcp A { @doc("x") tool Two {} }`, "extend mcp \"A\": \"A\" is declared with `service`"},
		{`mcp A { @doc("x") tool List {} }`, "extend service A { get Two /t {} }", "extend service \"A\": \"A\" is declared with `mcp`"},
	} {
		for primaryAt, sources := range [][]string{{c.primary, c.extend}, {c.extend, c.primary}} {
			files := parseFiles(t, sources...)
			pkg, diags := Analyze(files)
			if len(diags) != 1 || !diags[0].IsError() || diags[0].Code != CodeServiceExtendOrphan || diags[0].Msg != c.msg {
				t.Errorf("%q: diagnostics = %+v, want one error %s: %s", sources, diags, CodeServiceExtendOrphan, c.msg)
				continue
			}
			if rel := diags[0].Related; len(rel) != 1 || rel[0].Pos != files[primaryAt].Decls[0].DeclPos() {
				t.Errorf("%q: related = %+v, want the primary", sources, rel)
			}
			if n := len(pkg.Services["A"].Methods); n != 1 {
				t.Errorf("%q: A has %d members, want the primary's alone", sources, n)
			}
		}
	}
}

// Services and mcp blocks of a package share their names; the duplicate says
// what each of the two is.
func TestServiceAndMCPOfOneName(t *testing.T) {
	for _, c := range []struct{ first, second, msg string }{
		{"service A {}", "service A {}", `duplicate primary service "A"`},
		{"mcp A {}", "mcp A {}", `duplicate primary mcp "A"`},
		{"service A {}", "mcp A {}", "mcp \"A\": \"A\" is already declared with `service` - give the two different names"},
		{"mcp A {}", "service A {}", "service \"A\": \"A\" is already declared with `mcp` - give the two different names"},
	} {
		d := expectError(t, c.first+"\n"+c.second, CodeServiceDuplicate)
		if d.Msg != c.msg || d.Pos.Line != 2 || len(d.Related) != 1 || d.Related[0].Pos.Line != 1 {
			t.Errorf("%s, %s: got %+v, want %q at line 2 related to line 1", c.first, c.second, d, c.msg)
		}
	}
}

// An `extend mcp` without a primary in its package is told where the mcp block
// of its name stands, and nothing about a service of that name.
func TestExtendMCPOrphans(t *testing.T) {
	for primary, want := range map[string]struct{ msg, related string }{
		`mcp A { @doc("x") tool One {} }`: {`extend mcp "A": primary lives in package "a" - extend declarations are per-package, move this block into that package or rename the mcp`, "primary mcp declared here"},
		"service A { get One /o {} }":     {msg: `extend mcp "A" has no primary declaration`},
		"type R { id string }":            {msg: `extend mcp "A" has no primary declaration`},
	} {
		_, diags := AnalyzeProject(parseFiles(t, "package a\n"+primary, "package b\nextend mcp A { @doc(\"x\") tool Two {} }"), Options{})
		if len(diags) != 1 || !diags[0].IsError() || diags[0].Code != CodeServiceExtendOrphan || diags[0].Msg != want.msg {
			t.Errorf("%s: diagnostics = %v, want one error %s: %s", primary, diags, CodeServiceExtendOrphan, want.msg)
			continue
		}
		related := ""
		for _, r := range diags[0].Related {
			related += r.Msg
		}
		if related != want.related {
			t.Errorf("%s: related = %q, want %q", primary, related, want.related)
		}
	}
}

// The rules on a method's HTTP bindings, status and raw modes say nothing about
// the same design written as a tool.
func TestHTTPRulesSkipTools(t *testing.T) {
	for name, c := range map[string]struct{ types, decs, clauses, msg string }{
		"type argument":     {"type In { a string }\ntype Box<T> { v T @query }", "", "request Box<In>", "@query requires string/bool"},
		"request file":      {"type In { f file }\ntype R { in In }", "", "request R", "move the `file` there"},
		"response file":     {"type R { f file }", "", "response R", "only a request carries an upload"},
		"nested binding":    {"type In { q string @query }\ntype R { in In }", "", "request R", "holds it as a nested value"},
		"request cookie":    {`type R { c cookie @cookie("c") }`, "", "request R", "a request reads a cookie's value alone"},
		"form field":        {"type R { q string @form }", "", "request R", "the request has no `file`"},
		"no-content status": {"type R { q string }", "@status(204)", "response R", "is a no-content status"},
		"raw flags":         {"", "@rawRequest @rawResponse", "", "write @passthrough instead"},
	} {
		t.Run(name, func(t *testing.T) {
			expectMsg(t, c.msg, c.types+"\nservice S { "+c.decs+" post Do /do { "+c.clauses+" } }")
			expectNoMsg(t, c.msg, c.types+"\nmcp S { "+c.decs+` @doc("x") tool Do { `+c.clauses+" } }")
		})
	}
}

// Tools of one block share its route, so none is a duplicate route; two of one
// name are duplicates, across extend blocks too.
func TestDuplicateTools(t *testing.T) {
	expectNoCode(t, `mcp A { @doc("x") tool GetURL {} @doc("x") tool GetUrl {} }`, CodeServiceDuplicateRoute)
	d := expectError(t, `mcp A { @doc("x") tool One {} }
@group("g")
extend mcp A { @doc("x") tool One {} }`, CodeServiceDuplicateMethod)
	if d.Msg != `duplicate tool "One"` || d.Pos.Line != 3 {
		t.Errorf("got %+v, want the extend block's tool reported as a duplicate tool", d)
	}
}

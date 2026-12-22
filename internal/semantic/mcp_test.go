package semantic

import (
	"slices"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/wire"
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
		"path field":        {"type R { id string @path }", "", "request R", "has @path binding but route"},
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

// What is wrong with the one route of an mcp block is reported once, at the
// block; a block without tools registers no route.
func TestMCPRouteReportedOnce(t *testing.T) {
	for block, want := range map[string]struct{ code, msg string }{
		"mcp Healthz": {CodePathHealthConflict, "mcp Healthz resolves to /healthz, which is a reserved health path"},
		`@prefix("/mcp/{rest...}/x") mcp A`: {CodeRoutePattern, "mcp A resolves to /mcp/{rest...}/x, where {rest...} is not the last segment: " +
			"net/http's ServeMux takes `{name...}` and `{$}` only at the end of a route, so registering it panics"},
	} {
		files := parseFiles(t, block+` { @doc("x") tool One {} @doc("x") tool Two {} }`)
		_, diags := Analyze(files)
		if len(diags) != 1 || !diags[0].IsError() || diags[0].Code != want.code || diags[0].Msg != want.msg || diags[0].Pos != files[0].Decls[0].DeclPos() {
			t.Errorf("%s: diagnostics = %+v, want one error %s at the block: %s", block, diags, want.code, want.msg)
		}
		mustClean(t, block+" {}")
	}
}

// The route of an mcp block collides with the routes a real ServeMux refuses
// beside it, and each pair is reported at the block, whatever its name.
func TestMCPRouteCollisions(t *testing.T) {
	const tools = `{ @doc("x") tool One {} @doc("x") tool Two {} }`
	for name, c := range map[string]struct {
		basePath string
		sources  []string
		msg      string // "" for routes the mux takes together
	}{
		"a method's route": {"/api", []string{`@prefix("/mcp") mcp A ` + tools + ` service S { post Hook /mcp {} }`},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook"},
		"a block of one tool": {"/api", []string{`@prefix("/mcp") mcp A { @doc("x") tool One {} } service S { post Hook /mcp {} }`},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook"},
		"a method's route, of a name before the block's": {"/api", []string{`@prefix("/mcp") mcp Z ` + tools + ` service S { post Hook /mcp {} }`},
			"mcp Z resolves to POST /api/mcp, which already binds S.Hook"},
		"a route two methods share": {"/api", []string{`@prefix("/mcp") mcp A ` + tools + ` service S { post Hook /mcp {} post Again /mcp {} }`},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook"},
		"a method's route in another package": {"/api", []string{`package a @prefix("/mcp") mcp A ` + tools, "package b service S { post Hook /mcp {} }"},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook (package b)"},
		"another block's route": {"/api", []string{`@prefix("/mcp") mcp A ` + tools + ` @prefix("/mcp") mcp B ` + tools},
			"mcp B resolves to POST /api/mcp, which already binds mcp A"},
		"a block of one name in another package": {"/api", []string{`package a @group("a") mcp A ` + tools, `package b @group("b") mcp A ` + tools},
			"mcp A resolves to POST /api/a, which already binds mcp A (package a)"},
		"an overlap": {"/api", []string{`@prefix("/{tenant}/mcp") mcp A ` + tools + ` type R { y string } service S { post Hook /x/{y} { request R } }`},
			"mcp A resolves to POST /api/{tenant}/mcp, which overlaps POST /api/x/{y} of S.Hook: both match the same paths and neither is more specific, " +
				"so net/http rejects the pair at startup; give one route a distinct literal segment or move the variable to @query"},
		"the root route": {"", []string{`@prefix("/") mcp A ` + tools + " service S { post Root / {} }"},
			"mcp A resolves to POST /{$}, which already binds S.Root"},
		"the root route of a base path": {"/api", []string{`@prefix("/{$}") mcp A ` + tools + " service S { post Root / {} }"},
			"mcp A resolves to POST /api/{$}, which already binds S.Root"},
		"a base path beside its root route": {"/api", []string{`@prefix("/") mcp A ` + tools + " service S { post Root / {} }"}, ""},
		"the root route beside the others":  {"", []string{`@prefix("/") mcp A ` + tools + " type R { id string } service S { get Root / {} post Hook /hook {} post Other /{id} { request R } }"}, ""},
		"another verb":                      {"/api", []string{`@prefix("/mcp") mcp A ` + tools + " service S { get Hook /mcp {} }"}, ""},
		"blocks without tools":              {"/api", []string{`@prefix("/mcp") mcp A {} @prefix("/mcp") mcp B {} service S { post Hook /mcp {} }`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			files := parseFiles(t, c.sources...)
			proj, diags := AnalyzeProject(files, Options{BasePath: c.basePath})
			var patterns []string
			for _, pkg := range proj.Packages {
				for _, si := range pkg.Services {
					for _, r := range si.routes() {
						patterns = append(patterns, r.verb+" "+r.pattern)
					}
				}
			}
			if refused := muxRefuses(patterns...); refused != (c.msg != "") {
				t.Fatalf("net/http refuses %q: %v, want %v", patterns, refused, c.msg != "")
			}
			if c.msg == "" {
				expectNoDiags(t, diags)
				return
			}
			var last *ast.ServiceDecl
			for _, f := range files {
				for _, d := range f.Decls {
					if sd, ok := d.(*ast.ServiceDecl); ok && sd.MCP {
						last = sd
					}
				}
			}
			diags = slices.DeleteFunc(diags, func(d Diagnostic) bool { return d.Code != CodePathCollision })
			if len(diags) != 1 || !diags[0].IsError() || diags[0].Msg != c.msg || diags[0].Pos != last.Pos {
				t.Errorf("diagnostics = %+v, want one error %s at the last block: %s", diags, CodePathCollision, c.msg)
			}
		})
	}
}

// A path variable of an mcp block's @prefix binds no argument: no tool needs a
// field for it, and an argument of its name stays in the arguments.
func TestMCPPrefixVariableBindsNoArgument(t *testing.T) {
	pkg := mustClean(t, `type R { store string @doc("x")  id string @doc("x") }
@prefix("/stores/{store}") mcp A { @doc("x") tool One { request R } @doc("x") tool Two {} }`)
	fields := RequestFields(pkg.Services["A"].Methods[0], pkg, PackageResolver(pkg), nil)
	if len(fields) != 2 {
		t.Fatalf("tool One has %d arguments, want 2", len(fields))
	}
	for _, rf := range fields {
		if rf.Binding != wire.BindBody || !rf.OnWireBody || rf.AutoBound {
			t.Errorf("argument %s = %+v, want it in the arguments", rf.Field.Name, rf)
		}
	}
}

package semantic

import (
	"cmp"
	"fmt"
	"iter"
	"slices"
	"strings"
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

// A loop over the blocks of one kind stops where its body does.
func TestBlockLoopsStop(t *testing.T) {
	proj, diags := AnalyzeProject(parseFiles(t, "package a service S {} service T {} mcp A {} mcp B {}", "package b mcp C {}"), Options{})
	expectNoDiags(t, diags)
	pkg := proj.Packages["a"]
	for _, loop := range []iter.Seq2[string, *ServiceInfo]{pkg.httpServices(), pkg.blocks(true), proj.MCPBlocks()} {
		n := 0
		loop(func(string, *ServiceInfo) bool { n++; return false })
		if n != 1 {
			t.Errorf("the loop went on to %d blocks, want 1", n)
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
		`@prefix("/healthz") mcp Healthz`: {CodePathHealthConflict, "mcp Healthz resolves to /healthz, which is a reserved health path"},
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
		"a method's route": {"/api", []string{`@prefix("/api/mcp") mcp A ` + tools + ` service S { post Hook /mcp {} }`},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook"},
		"a block of one tool": {"/api", []string{`@prefix("/api/mcp") mcp A { @doc("x") tool One {} } service S { post Hook /mcp {} }`},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook"},
		"a method's route, of a name before the block's": {"/api", []string{`@prefix("/api/mcp") mcp Z ` + tools + ` service S { post Hook /mcp {} }`},
			"mcp Z resolves to POST /api/mcp, which already binds S.Hook"},
		"a route two methods share": {"/api", []string{`@prefix("/api/mcp") mcp A ` + tools + ` service S { post Hook /mcp {} post Again /mcp {} }`},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook"},
		"a method's route in another package": {"/api", []string{`package a @prefix("/api/mcp") mcp A ` + tools, "package b service S { post Hook /mcp {} }"},
			"mcp A resolves to POST /api/mcp, which already binds S.Hook (package b)"},
		"another block's route": {"/api", []string{`@prefix("/api/mcp") mcp A ` + tools + ` @prefix("/api/mcp") mcp B ` + tools},
			"mcp B resolves to POST /api/mcp, which already binds mcp A"},
		"a block of one name in another package": {"/api", []string{`package a @group("a") mcp A ` + tools, `package b @group("b") mcp A ` + tools},
			"mcp A resolves to POST /mcp/a, which already binds mcp A (package a)"},
		"an overlap": {"/api", []string{`@prefix("/api/{tenant}/mcp") mcp A ` + tools + ` type R { y string } service S { post Hook /x/{y} { request R } }`},
			"mcp A resolves to POST /api/{tenant}/mcp, which overlaps POST /api/x/{y} of S.Hook: both match the same paths and neither is more specific, " +
				"so net/http rejects the pair at startup; give one route a distinct literal segment or move the variable to @query"},
		"the root route": {"", []string{`@prefix("/") mcp A ` + tools + " service S { post Root / {} }"},
			"mcp A resolves to POST /{$}, which already binds S.Root"},
		"the root route of a base path": {"/api", []string{`@prefix("/api/{$}") mcp A ` + tools + " service S { post Root / {} }"},
			"mcp A resolves to POST /api/{$}, which already binds S.Root"},
		"a base path beside its root route":   {"/api", []string{`@prefix("/api") mcp A ` + tools + " service S { post Root / {} }"}, ""},
		"the root route beside the others":    {"", []string{`@prefix("/") mcp A ` + tools + " type R { id string } service S { get Root / {} post Hook /hook {} post Other /{id} { request R } }"}, ""},
		"a method's path below the base path": {"/api", []string{`@prefix("/mcp") mcp A ` + tools + ` service S { post Hook /mcp {} }`}, ""},
		"the root route beside a base path's": {"/api", []string{`@prefix("/") mcp A ` + tools + " service S { post Root / {} }"}, ""},
		"another verb":                        {"/api", []string{`@prefix("/api/mcp") mcp A ` + tools + " service S { get Hook /mcp {} }"}, ""},
		"blocks without tools":                {"/api", []string{`@prefix("/api/mcp") mcp A {} @prefix("/api/mcp") mcp B {} service S { post Hook /mcp {} }`}, ""},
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

// Every registered decorator is accepted on an mcp block, a member of each kind
// and an `extend mcp` block exactly where it says something there, and refused
// once, with where it belongs, anywhere else.
func TestMCPDecoratorPlacement(t *testing.T) {
	onEvery := []string{"middlewares", "deprecated", "hidden", "timeout"}
	onTools := slices.Clip(append(onEvery, "closedWorld", "errors", "readOnly", "additive", "idempotent"))
	for _, site := range []struct {
		design, label string
		takes         []string
		texts         map[string]string // of the refusals that do more than list the valid sites
	}{
		{"@D\nmcp A { @doc(\"x\") tool One {} }", "mcp A", []string{"doc", "middlewares", "closedWorld", "prefix", "group"}, nil},
		{"mcp A {\n@D\ntool One {} }", "tool A.One", append(onTools, "doc", "summary"), nil},
		{"mcp A {}\n@D\nextend mcp A { @doc(\"x\") tool One {} }", "extend mcp A", append(onTools, "group"), map[string]string{
			"doc":     `@doc on extend mcp "A" would give every tool of the block the same one; put it on each tool`,
			"summary": `@summary on extend mcp "A" would give every tool of the block the same one; put it on each tool`,
			"prefix":  `decorator @prefix on extend mcp "A" is not valid on a tool; move it to the primary mcp`,
		}},
		{"mcp A {\n@D\nprompt One {} }", "prompt A.One", append(onEvery, "doc", "summary"), nil},
		{"mcp A {}\n@D\nextend mcp A { @doc(\"x\") prompt One {} }", "extend mcp A", append(onEvery, "group"), map[string]string{
			"doc":         `@doc on extend mcp "A" would give every prompt of the block the same one; put it on each prompt`,
			"summary":     `@summary on extend mcp "A" would give every prompt of the block the same one; put it on each prompt`,
			"prefix":      `decorator @prefix on extend mcp "A" is not valid on a prompt; move it to the primary mcp`,
			"closedWorld": `decorator @closedWorld on extend mcp "A" is not valid on a prompt; move it to the primary mcp`,
		}},
		{"mcp A {}\n@D\nextend mcp A { @doc(\"x\") prompt One {} @doc(\"x\") tool Two {} }", "extend mcp A", append(onTools, "group"), map[string]string{
			"doc":     `@doc on extend mcp "A" would give every member of the block the same one; put it on each member`,
			"summary": `@summary on extend mcp "A" would give every member of the block the same one; put it on each member`,
			"prefix":  `decorator @prefix on extend mcp "A" is not valid on a member; move it to the primary mcp`,
		}},
		{"mcp A {\n@D\nresource One {} }", "resource A.One", append(onEvery, "doc", "summary"), nil},
		{"mcp A {}\n@D\nextend mcp A { @doc(\"x\") resource One {} }", "extend mcp A", append(onEvery, "group"), map[string]string{
			"doc":         `@doc on extend mcp "A" would give every resource of the block the same one; put it on each resource`,
			"summary":     `@summary on extend mcp "A" would give every resource of the block the same one; put it on each resource`,
			"prefix":      `decorator @prefix on extend mcp "A" is not valid on a resource; move it to the primary mcp`,
			"closedWorld": `decorator @closedWorld on extend mcp "A" is not valid on a resource; move it to the primary mcp`,
		}},
		{"mcp A {}\n@D\nextend mcp A { @doc(\"x\") prompt One {} @doc(\"x\") resource Two {} }", "extend mcp A", append(onEvery, "group"), map[string]string{
			"doc":         `@doc on extend mcp "A" would give every member of the block the same one; put it on each member`,
			"summary":     `@summary on extend mcp "A" would give every member of the block the same one; put it on each member`,
			"prefix":      `decorator @prefix on extend mcp "A" is not valid on a member; move it to the primary mcp`,
			"closedWorld": `decorator @closedWorld on extend mcp "A" is not valid on a member; move it to the primary mcp`,
		}},
		{"mcp A {}\n@D\nextend mcp A {}", "extend mcp A", append(onTools, "group"), map[string]string{
			"doc":     `@doc on extend mcp "A" would give every tool of the block the same one; put it on each tool`,
			"summary": `@summary on extend mcp "A" would give every tool of the block the same one; put it on each tool`,
			"prefix":  `decorator @prefix on extend mcp "A" is not valid on a tool; move it to the primary mcp`,
		}},
	} {
		for _, name := range Names() {
			_, diags := Analyze(parseFiles(t, strings.Replace(site.design, "@D", "@"+name, 1)))
			var got []string
			for _, d := range diags {
				if d.Code == CodeDecoratorPlacement || d.Code == CodeExtendDecoratorNotMethod {
					got = append(got, d.Msg)
				}
			}
			var want []string
			if !slices.Contains(site.takes, name) {
				spec, _ := DecoratorSpec(name)
				want = []string{cmp.Or(site.texts[name], "@"+name+" is not allowed on "+site.label+"; valid sites: "+spec.Levels.String())}
			}
			if !slices.Equal(got, want) {
				t.Errorf("@%s on %s: got %q, want %q", name, site.label, got, want)
			}
		}
	}
}

// A member of an `extend mcp` block that holds several kinds inherits what its
// own kind takes, and repeats nothing with one it does not inherit.
func TestMemberInheritsWhatItsKindTakes(t *testing.T) {
	const block = `scalar Text string
middleware Audit
@doc("x") error NotFound Gone
mcp A {}
@group("g") @errors(Gone) @readOnly @closedWorld @hidden @middlewares(Audit) @timeout(5s)
extend mcp A {
	@doc("x") tool One {}
	@doc("x") MORE prompt Two { response Text }
	@doc("x") resource Three { response Text }
}`
	svc := mustClean(t, strings.Replace(block, "MORE", "", 1)).Services["A"]
	for i, want := range [][]string{
		{"errors", "readOnly", "closedWorld", "hidden", "middlewares", "timeout", "doc"},
		{"hidden", "middlewares", "timeout", "doc"},
		{"hidden", "middlewares", "timeout", "doc"},
	} {
		m := svc.Methods[i]
		var got []string
		for _, d := range svc.Decorators(m) {
			got = append(got, d.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s has %q, want %q", m.Name, got, want)
		}
		if _, member, _ := svc.InheritedDecorators(m, "middlewares"); len(member) != 1 {
			t.Errorf("%s inherits %d @middlewares, want 1", m.Name, len(member))
		}
	}
	for own, want := range map[string]string{
		"@timeout(9s)":    CodeDecoratorDuplicate + " duplicate decorator @timeout on prompt A.Two",
		"@errors(Gone)":   CodeDecoratorPlacement + " @errors is not allowed on prompt A.Two; valid sites: method, tool",
		"@prefix(\"/x\")": CodeDecoratorPlacement + " @prefix is not allowed on prompt A.Two; valid sites: service, mcp",
		"@additive":       CodeDecoratorPlacement + " @additive is not allowed on prompt A.Two; valid sites: tool",
	} {
		_, diags := Analyze(parseFiles(t, strings.Replace(block, "MORE", own, 1)))
		if len(diags) != 1 || diags[0].Code+" "+diags[0].Msg != want {
			t.Errorf("%s: diagnostics = %v, want one %s", own, diags, want)
		}
	}
}

// An error without a @doc is warned of on an `extend mcp` block whose tools
// inherit it, beside a prompt that does not.
func TestExtendErrorsWarnedForItsTools(t *testing.T) {
	const members = "extend mcp A { @doc(\"x\") prompt One { response Text } @doc(\"x\") tool Two {} }"
	d := expectWarning(t, "scalar Text string error NotFound Gone mcp A {}\n@errors(Gone) "+members, CodeToolErrorDocMissing)
	if d.Pos.Line != 2 {
		t.Errorf("got %+v, want the warning at the block's @errors", d)
	}
}

// The members of an mcp block share one set of names, whatever their kinds: two
// of one DSL name are duplicates, two an AI client knows by one name a clash,
// and two that write one file are left to the file rule.
func TestMemberNamesAcrossKinds(t *testing.T) {
	const oneFile = CodeMethodNameClash + ` members "GetURL", "GetUrl" all write get_url.go in output directory "a" - rename all but one`
	for name, c := range map[string]struct {
		members string
		want    []string
	}{
		"duplicate prompts": {"prompt One { response Text }\n@doc(\"x\") prompt One { response Text }",
			[]string{"2 " + CodeServiceDuplicateMethod + ` duplicate prompt "One"`}},
		"duplicate of two kinds": {"tool One {}\n@doc(\"x\") prompt One { response Text }",
			[]string{"2 " + CodeServiceDuplicateMethod + ` duplicate member "One"`}},
		"clash of prompts": {"prompt ListSKUs { response Text }\n@doc(\"x\") prompt ListSkus { response Text }",
			[]string{"2 " + CodeToolNameClash + ` prompts "ListSKUs" and "ListSkus" of mcp A are both list_skus to an AI client - rename one`}},
		"clash of two kinds": {"tool ListSKUs {}\n@doc(\"x\") prompt ListSkus { response Text }",
			[]string{"2 " + CodeToolNameClash + ` members "ListSKUs" and "ListSkus" of mcp A are both list_skus to an AI client - rename one`}},
		"duplicate resources": {"resource One /a { response Text }\n@doc(\"x\") resource One /b { response Text }",
			[]string{"2 " + CodeServiceDuplicateMethod + ` duplicate resource "One"`}},
		"clash of resources": {"resource ListSKUs { response Text }\n@doc(\"x\") resource ListSkus { response Text }",
			[]string{"2 " + CodeToolNameClash + ` resources "ListSKUs" and "ListSkus" of mcp A are both list_skus to an AI client - rename one`}},
		"clash with a resource": {"prompt ListSKUs { response Text }\n@doc(\"x\") resource ListSkus { response Text }",
			[]string{"2 " + CodeToolNameClash + ` members "ListSKUs" and "ListSkus" of mcp A are both list_skus to an AI client - rename one`}},
		"one file": {"tool GetURL {}\n@doc(\"x\") prompt GetUrl { response Text }", []string{"1 " + oneFile, "2 " + oneFile}},
	} {
		_, diags := Analyze(parseFiles(t, "scalar Text string mcp A { @doc(\"x\") "+c.members+" }"))
		var got []string
		for _, d := range diags {
			if !d.IsError() || len(d.Related) != 1 {
				t.Errorf("%s: got %+v, want an error related to the other member", name, d)
			}
			got = append(got, fmt.Sprintf("%d %s %s", d.Pos.Line, d.Code, d.Msg))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: diagnostics = %q, want %q", name, got, c.want)
		}
	}
}

// The name of a prompt or a resource is as long as that of a tool may be.
func TestMemberNameLength(t *testing.T) {
	name := "X" + strings.Repeat("x", 127)
	for _, kind := range []string{"prompt", "resource"} {
		mustClean(t, `scalar Text string mcp A { @doc("x") `+kind+" "+name+` { response Text } }`)
		d := expectError(t, `scalar Text string mcp A { @doc("x") `+kind+" "+name+`x { response Text } }`, CodeToolNameLength)
		expectMessage(t, d, kind+` "Xx`, ` of mcp A has a name of 129 characters for an AI client, which takes at most 128 - shorten it`)
	}
}

// A member needs a @doc of its own with text in it, a hidden one too, and the
// refusal says who reads it.
func TestMemberWithoutDocRejected(t *testing.T) {
	const members = "scalar Text string mcp A {\n%s prompt One { response Text }\n%[1]s tool Two {}\n%[1]s resource Three { response Text } }"
	want := []string{
		"2 prompt A.One has no @doc - a user picks a prompt by its description, so say what it is for",
		"3 tool A.Two has no @doc - an AI picks a tool by its description, so say what it does and when to use it",
		"4 resource A.Three has no @doc - a client picks a resource by its description, so say what it holds",
	}
	for _, decs := range []string{"", `@doc(" ")`, "@hidden"} {
		_, diags := Analyze(parseFiles(t, fmt.Sprintf(members, decs)))
		var got []string
		for _, d := range diags {
			if !d.IsError() || d.Code != CodeToolDocMissing {
				t.Errorf("%q: unexpected %+v", decs, d)
			}
			got = append(got, fmt.Sprintf("%d %s", d.Pos.Line, d.Msg))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: errors = %q, want %q", decs, got, want)
		}
	}
}

// A block of prompts or of resources alone registers its route as one with tools
// does.
func TestBlockRouteOfAnyMember(t *testing.T) {
	for _, member := range []string{"prompt One", "resource One /one"} {
		d := expectError(t, `@prefix("/mcp") mcp A { @doc("x") `+member+` { response Text } } scalar Text string service S { post Hook /mcp {} }`, CodePathCollision)
		expectMessage(t, d, "mcp A resolves to POST /mcp, which already binds S.Hook")
	}
}

// The refusal of a @group with a `..` segment names the kind of block whose own
// directory the group replaces.
func TestGroupValueNamesItsBlock(t *testing.T) {
	for src, block := range map[string]string{
		`@group("../x") service S { get List /l {} }`:                     "service",
		`service S {} @group("../x") extend service S { get List /l {} }`: "service",
		`@group("../x") mcp A { @doc("x") tool One {} }`:                  "mcp",
		`mcp A {} @group("../x") extend mcp A { @doc("x") tool One {} }`:  "mcp",
		`@group("../x") type R { id string }`:                             "service",
	} {
		want := `@group segment ".." is not allowed - @group names the directory the block's generated files go to, in place of the ` + block +
			`'s own, and must be a plain relative path like "admin" or "admin/ops"`
		if d := expectError(t, src, CodeDecoratorArgValue); d.Msg != want {
			t.Errorf("%s: message = %q, want %q", src, d.Msg, want)
		}
	}
}

// A tool's decorators are its own and its extend block's, and one written on
// both is a duplicate; what the primary block says of all its tools a tool may
// repeat.
func TestToolRepeatsBlockDecorator(t *testing.T) {
	mustClean(t, `@closedWorld mcp A { @doc("x") @closedWorld tool One {} }`)
	for _, dec := range []string{"@closedWorld", "@readOnly", "@timeout(5s)"} {
		d := expectError(t, "mcp A {}\n"+dec+"\nextend mcp A {\n"+dec+`
@doc("x") tool One {} }`, CodeDecoratorDuplicate)
		if d.Pos.Line != 4 || len(d.Related) != 1 || d.Related[0].Pos.Line != 2 {
			t.Errorf("%s: got %+v, want the tool's own related to the block's", dec, d)
		}
	}
}

// A tool is hidden, and its world closed, by its own decorator or its extend
// block's; the primary block's closes the world of every tool.
func TestToolHiddenAndClosedWorld(t *testing.T) {
	pkg := mustClean(t, `mcp A {
	@doc("x") tool One {}
	@hidden @closedWorld @doc("x") tool Two {}
}
@hidden @closedWorld
extend mcp A { @doc("x") tool Three {} }
@closedWorld
mcp B { @doc("x") tool Four {} }
extend mcp B { @hidden @doc("x") tool Five {} }`)
	want := map[string]struct{ hidden, closed bool }{
		"One": {false, false}, "Two": {true, true}, "Three": {true, true}, "Four": {false, true}, "Five": {true, true},
	}
	for _, block := range []string{"A", "B"} {
		svc := pkg.Services[block]
		for _, m := range svc.Methods {
			if hidden, closed := svc.Hidden(m), svc.ClosedWorld(m); hidden != want[m.Name].hidden || closed != want[m.Name].closed {
				t.Errorf("%s: Hidden = %v, ClosedWorld = %v, want %+v", m.Name, hidden, closed, want[m.Name])
			}
		}
	}
}

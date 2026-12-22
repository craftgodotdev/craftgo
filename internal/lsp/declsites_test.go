package lsp

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/uri"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/parser"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// declSiteFixtures holds, per declaration keyword, a design with `@D` on the
// declaration and one with `@D` on a member of its body ("" when there is no
// such site). The declaration under test is the file's first.
var declSiteFixtures = map[lexer.Kind]struct{ self, member string }{
	lexer.KwType:       {"@D\ntype T { a string }\n", "type T {\n\t@D\n\ta string\n}\n"},
	lexer.KwEnum:       {"@D\nenum E { A }\n", "enum E {\n\tA @D\n}\n"},
	lexer.KwError:      {"@D\nerror NotFound E { a string }\n", "error NotFound E {\n\t@D\n\ta string\n}\n"},
	lexer.KwScalar:     {"scalar S string @D\n", ""},
	lexer.KwMiddleware: {"@D\nmiddleware M\n", ""},
	lexer.KwService:    {"@D\nservice S { get G /g {} }\n", "service S {\n\t@D\n\tget G /g {}\n}\n"},
	// An `extend service` takes the method decorators its blocks share plus
	// @group, which decorator completion narrows the service level to.
	lexer.KwExtend: {"", "service S { get A /a {} }\nextend service S {\n\t@D\n\tget G /g {}\n}\n"},
	lexer.KwMCP:    {"@D\nmcp M { @doc(\"t\") tool G {} }\n", "mcp M {\n\t@doc(\"t\") @D\n\ttool G {}\n}\n"},
	lexer.KwEvent:  {"@D\nevent V { payload P }\ntype P { a string }\n", "event V {\n\t@D\n\tpayload P\n}\ntype P { a string }\n"},
}

// declSites names every declaration kind, and each of its levels is where
// semantic places decorators: one there is misplaced exactly when its levels
// miss the table's, and every one is refused at a site of level 0.
func TestDeclSitesMatchSemanticPlacement(t *testing.T) {
	kinds := map[string]bool{}
	for _, kw := range slices.Sorted(maps.Keys(declSites)) {
		site := declSites[kw]
		fx, ok := declSiteFixtures[kw]
		if !ok {
			t.Fatalf("no fixture for %s", kw)
		}
		for _, c := range []struct {
			fixture string
			level   semantic.Level
		}{{fx.self, site.self}, {fx.member, site.member}} {
			if c.fixture == "" {
				continue
			}
			bare := parseDesign(t, strings.Replace(c.fixture, "@D", "", 1))
			if len(bare.errs) > 0 {
				t.Fatalf("%s fixture without a decorator: %v", kw, bare.errs)
			}
			kinds[fmt.Sprintf("%T", bare.file.Decls[0])] = true
			for _, name := range semantic.Names() {
				got := parseDesign(t, strings.Replace(c.fixture, "@D", "@"+name, 1)).misplaced
				spec, _ := semantic.DecoratorSpec(name)
				want := spec.Levels&c.level == 0
				if got != want {
					t.Errorf("%s at level %q: @%s misplaced = %v, want %v", kw, c.level, name, got, want)
				}
			}
		}
	}
	for _, d := range ast.AllDeclKinds() {
		if !kinds[fmt.Sprintf("%T", d)] {
			t.Errorf("no declaration keyword in declSites yields %T", d)
		}
	}
}

// Decorator completion above an `extend` offers exactly the decorators
// analysis accepts on the block.
func TestExtendSiteCompletionMatchesSemantic(t *testing.T) {
	for _, fixture := range []string{
		"service S { get A /a {} }\n@D\nextend service S {\n\tget G /g {}\n}\n",
		"mcp M { @doc(\"t\") tool A {} }\n@D\nextend mcp M {\n\t@doc(\"t\")\n\ttool G {}\n}\n",
	} {
		offered := labelSet(mustCompletionsAtCursor(t, "package x\n"+strings.Replace(fixture, "@D", "@|", 1)))
		for _, name := range semantic.Names() {
			accepted := !parseDesign(t, strings.Replace(fixture, "@D", "@"+name, 1)).misplaced
			if offered[name] != accepted {
				t.Errorf("@%s in %q: offered = %v, accepted by analysis = %v", name, fixture, offered[name], accepted)
			}
		}
	}
}

// `@` offers the decorators of what stands below it, the file's above `package`
// and past the last declaration, and a scalar's after the scalar.
func TestDecoratorsFollowTheSiteOfTheCursor(t *testing.T) {
	for _, c := range []struct {
		src          string
		want, banned []string
	}{
		{"@|\npackage x\n\nmcp M {}\n", []string{"version"}, []string{"prefix"}},
		{"package x\n\nmcp M {}\n\n@|\n", []string{"version"}, []string{"prefix"}},
		{"package x\n\n@|\nmcp M {}\n", []string{"prefix"}, []string{"version", "readOnly"}},
		{"package x\n\nmcp M {\n\t@|\n\ttool T {}\n}\n", []string{"readOnly"}, []string{"prefix", "status"}},
		{"package x\n\nscalar Code string @|\n\nextend mcp M {}\n", []string{"length"}, []string{"group"}},
	} {
		items := mustCompletionsAtCursor(t, c.src)
		expectLabels(t, items, c.want...)
		expectNoLabels(t, items, c.banned...)
	}
}

// On a field typed with a scalar another file or package declares, `@` offers
// the decorators of the scalar's primitive.
func TestDecoratorsFollowAScalarDeclaredElsewhere(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "craftgo.design.yaml"), "package: example.com/m\noutput:\n  types: ./types\n")
	mustWrite(t, filepath.Join(root, "design", "app", "scalars.craftgo"), "package app\n\nscalar Email string\n")
	mustWrite(t, filepath.Join(root, "design", "shared", "s.craftgo"), "package shared\n\nscalar Code int\n")
	for _, c := range []struct {
		src          string
		want, banned []string
	}{
		{"package app\n\ntype U {\n\te Email @|\n}\n", []string{"minLength", "pattern"}, []string{"gt", "multipleOf"}},
		{"package app\n\ntype U {\n\tc shared.Code @|\n}\n", []string{"gt", "multipleOf"}, []string{"minLength", "pattern"}},
	} {
		src, pos := markCursor(t, c.src)
		path := filepath.Join(root, "design", "app", "u.craftgo")
		mustWrite(t, path, src)
		u := uri.File(path)
		items := completionItems(t, &server{docs: map[uri.URI]string{u: src}}, u, pos)
		expectLabels(t, items, c.want...)
		expectNoLabels(t, items, c.banned...)
	}
}

// Decorator completion on a field offers a type-bound decorator exactly when
// analysis accepts that decorator's category on the field's type.
func TestFieldDecoratorCompletionMatchesSemanticTypes(t *testing.T) {
	for _, typ := range []string{"string", "bytes", "int", "float64", "bool", "datetime", "string[]", "map<string, int>", "Email", "Flag", "Raw"} {
		const decls = "scalar Email string\nscalar Flag bool\nscalar Raw bytes @format(raw)\n"
		offered := labelSet(mustCompletionsAtCursor(t, "package x\n"+decls+"type T {\n\tv "+typ+" @|\n}\n"))
		for _, name := range semantic.Names() {
			spec, _ := semantic.DecoratorSpec(name)
			if spec.AppliesTo == 0 || spec.Levels&semantic.LvlField == 0 {
				continue
			}
			_, diags := semantic.Analyze([]*ast.File{parser.New("t.craftgo", "package x\n"+decls+"type T { v "+typ+" @"+name+" }\n").Parse()})
			accepted := true
			for _, d := range diags {
				if d.Code == semantic.CodeDecoratorTypeMismatch {
					accepted = false
				}
			}
			if offered[name] != accepted {
				t.Errorf("@%s on %s: offered = %v, accepted by analysis = %v", name, typ, offered[name], accepted)
			}
		}
	}
}

// An error's field takes the decorators its type takes, as a type's does.
func TestErrorFieldDecoratorsFollowTheFieldType(t *testing.T) {
	items := mustCompletionsAtCursor(t, "package x\n\nerror NotFound E {\n\tcount int @|\n}\n")
	expectLabels(t, items, "gt", "range")
	expectNoLabels(t, items, "minLength", "pattern")
}

// A reserved word among a decorator's arguments is an argument: the site of
// `@` stays the declaration's that follows the chain.
func TestDecoratorArgumentsNeverOpenADeclaration(t *testing.T) {
	for _, c := range []struct {
		label, src   string
		want, banned []string
	}{
		{"above a chain", "package r\n\n@|\n@tags(error)\nservice S {\n\tget G /g {}\n}\n", []string{"prefix", "group", "middlewares"}, nil},
		{"editing the name", "package r\n\n@mu|tuallyExclusive(event, payload)\ntype W {\n\tevent string?\n\tpayload string?\n}\n", []string{"mutuallyExclusive"}, nil},
		{"above an extend", "package r\n\nservice S { get A /a {} }\n\n@|\n@tags(type)\nextend service S {\n\tget G /g {}\n}\n", []string{"group", "tags"}, []string{"mutuallyExclusive", "prefix"}},
		{"above a package argument", "package r\n\n@|\n@requiresOneOf(package)\ntype V { package string? }\n", []string{"requiresOneOf"}, []string{"version"}},
		{"after a scalar argument", "package r\n\n@requiresOneOf(scalar) @| @doc(\"x\")\ntype V { scalar string? }\n", []string{"requiresOneOf"}, []string{"length", "format"}},
	} {
		t.Run(c.label, func(t *testing.T) {
			items := mustCompletionsAtCursor(t, c.src)
			expectLabels(t, items, c.want...)
			expectNoLabels(t, items, c.banned...)
		})
	}
}

// On a one-line type body `@` offers the decorators of the field before it.
func TestDecoratorsOnAOneLineBodyFollowTheFieldBeforeTheCursor(t *testing.T) {
	items := mustCompletionsAtCursor(t, "package r\n\ntype Mini { a string  b int @| }\n")
	expectLabels(t, items, "gt", "range", "doc")
	expectNoLabels(t, items, "minLength", "pattern", "mutuallyExclusive")
}

// A decorator on a line of its own decorates the field below it, so `@` there
// offers that field's decorators, and `@default(|)` the values of its enum.
func TestDecoratorsOnTheirOwnLineFollowTheFieldBelow(t *testing.T) {
	const head = "package r\n\nenum Color { Red  Green }\n\ntype T {\n\tn int\n"
	for _, c := range []struct {
		src          string
		want, banned []string
	}{
		{head + "\t@|\n\ts string\n}\n", []string{"minLength", "pattern"}, []string{"gt", "range"}},
		{head + "\t@min|\n\ts string\n}\n", []string{"minLength"}, []string{"minItems", "pattern"}},
		{head + "\t@doc(\"d\")\n\t@|\n\n\ts string @maxLength(5)\n}\n", []string{"minLength", "pattern"}, []string{"gt", "range"}},
	} {
		items := mustCompletionsAtCursor(t, c.src)
		expectLabels(t, items, c.want...)
		expectNoLabels(t, items, c.banned...)
	}
	items := mustCompletionsAtCursor(t, head+"\t@default(|)\n\tc Color?\n}\n")
	expectLabels(t, items, "Red", "Green")
	if locs := definitionAt(t, "", head+"\t@default(Gre|en)\n\tc Color?\n}\n"); len(locs) != 1 || locs[0].Range.Start.Line != 2 {
		t.Errorf("definition = %+v, want the enum value Green", locs)
	}
	h := hoverAt(t, "", head+"\t@format(email)\n\t|s string\n}\n")
	if !strings.Contains(h, "field `T.s`") || !strings.Contains(h, "`@format`") {
		t.Errorf("hover on s = %q, want it to list @format", h)
	}
	if h := hoverAt(t, "", strings.Replace(head, "\tn int", "\t|n int", 1)+"\t@format(email)\n\ts string\n}\n"); strings.Contains(h, "`@format`") {
		t.Errorf("hover on n = %q, want no @format", h)
	}
}

// design is a parsed and analysed fixture.
type design struct {
	file      *ast.File
	errs      []string
	misplaced bool // the parser or the placement check refused a decorator
}

// parseDesign parses and analyses src as the only file of package x.
func parseDesign(t *testing.T, src string) design {
	t.Helper()
	p := parser.New("t.craftgo", "package x\n"+src)
	d := design{file: p.Parse()}
	for _, diag := range p.Diagnostics() {
		d.errs = append(d.errs, diag.Msg)
		d.misplaced = true
	}
	_, diags := semantic.Analyze([]*ast.File{d.file})
	for _, diag := range diags {
		if diag.IsError() {
			d.errs = append(d.errs, diag.Code+": "+diag.Msg)
		}
		if diag.Code == semantic.CodeDecoratorPlacement || diag.Code == semantic.CodeExtendDecoratorNotMethod {
			d.misplaced = true
		}
	}
	return d
}

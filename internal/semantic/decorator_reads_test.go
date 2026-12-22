package semantic

import (
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
)

func dec(name string, args ...ast.Expr) *ast.Decorator {
	d := &ast.Decorator{Name: name}
	for _, a := range args {
		d.Args = append(d.Args, &ast.DecoratorArg{Value: a})
	}
	return d
}

func str(v string) ast.Expr { return &ast.StringLit{Value: v} }

func TestDeprecatedReads(t *testing.T) {
	cases := []struct {
		name       string
		decs       []*ast.Decorator
		wantMarked bool
		wantReason string
	}{
		{"absent", nil, false, ""},
		{"flag form", []*ast.Decorator{dec("deprecated")}, true, ""},
		{"with reason", []*ast.Decorator{dec("deprecated", str("use Foo"))}, true, "use Foo"},
		{"empty reason", []*ast.Decorator{dec("deprecated", str(""))}, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsDeprecated(c.decs); got != c.wantMarked {
				t.Errorf("IsDeprecated = %v, want %v", got, c.wantMarked)
			}
			if got := DeprecatedReason(c.decs); got != c.wantReason {
				t.Errorf("DeprecatedReason = %q, want %q", got, c.wantReason)
			}
		})
	}
}

// The note stands in a paragraph of its own, and alone when nothing describes the node.
func TestDescriptionOrDeprecated(t *testing.T) {
	doc, comment := dec("doc", str("What it is.")), []string{"The", "comment."}
	cases := []struct {
		name string
		decs []*ast.Decorator
		doc  []string
		want string
	}{
		{"nothing", nil, nil, ""},
		{"not deprecated", []*ast.Decorator{doc}, comment, "What it is."},
		{"a comment", nil, comment, "The\ncomment."},
		{"no reason", []*ast.Decorator{doc, dec("deprecated")}, nil, "What it is.\n\nDeprecated."},
		{"a reason", []*ast.Decorator{dec("deprecated", str("use Foo"))}, comment, "The\ncomment.\n\nDeprecated: use Foo"},
		{"a reason alone", []*ast.Decorator{dec("deprecated", str("use Foo"))}, nil, "Deprecated: use Foo"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DescriptionOrDeprecated(c.decs, c.doc); got != c.want {
				t.Errorf("DescriptionOrDeprecated = %q, want %q", got, c.want)
			}
		})
	}
}

// ErrorRefs reads every @errors, each name once, in the order written.
func TestErrorRefs(t *testing.T) {
	errs := func(names ...string) *ast.Decorator {
		var args []ast.Expr
		for _, n := range names {
			args = append(args, &ast.IdentExpr{Name: &ast.QualifiedIdent{Parts: strings.Split(n, ".")}})
		}
		return dec("errors", args...)
	}
	got := ErrorRefs([]*ast.Decorator{errs("Late", "shared.Gone"), dec("doc", str("x")), nil, errs("Busy", "Late")})
	if want := []string{"Late", "shared.Gone", "Busy"}; !slices.Equal(got, want) {
		t.Errorf("ErrorRefs = %q, want %q", got, want)
	}
}

package semantic

import (
	"fmt"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// checkPrompt rejects prompt m, called name in a diagnostic, with a request
// whose fields are no arguments or a response that is no text.
func (a *analyzer) checkPrompt(name string, m *ast.Method) {
	if m.Request != nil {
		a.checkPromptArguments(name, m.Request)
	}
	a.checkPromptResponse(name, m)
}

// checkPromptArguments rejects each field of ref, the request of prompt name,
// that has a [Project.argumentFault] or the name of an earlier one. Two names a
// type binds twice itself are reported there.
func (a *analyzer) checkPromptArguments(name string, ref *ast.NamedTypeRef) {
	view, fields, _ := a.instanceFields(ref)
	first := map[string]*ast.Field{}
	for _, ff := range fields {
		f := ff.Field
		if wire.HasSensitive(f.Decorators) {
			continue
		}
		if fault := a.proj.argumentFault(view, f); fault != "" {
			a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodePromptArgument, "argument %s.%s of prompt %s %s", ref, f.Name, name, fault)
			continue
		}
		key := wire.WireName(f, wire.BindQuery)
		prev, taken := first[key]
		switch {
		case !taken:
			first[key] = f
		case !fieldBindsParam(prev) || !fieldBindsParam(f):
			a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodePromptArgument,
				"arguments %s.%s and %[1]s.%[3]s of prompt %[4]s are both %[5]q to a client - rename one", ref, prev.Name, f.Name, name, key)
		}
	}
}

// argumentFault says why a client cannot give a prompt f, whose type package
// home spells, or returns "": an argument is one value of the query of a GET.
func (p *Project) argumentFault(home string, f *ast.Field) string {
	kind, bound := wire.BindingKind(f.Decorators)
	switch {
	case bound && kind != wire.BindQuery:
		return fmt.Sprintf("binds @%s, but a client gives a prompt its arguments by name alone - drop the binding, or give the prompt a type without it", kind)
	case ast.HasDecorator(f.Decorators, "nullable"):
		return "is @nullable, but an argument has no null form - use `?` to make it optional"
	case !f.Type.Array && p.wireBindable(home, f.Type), p.namesNoType(home, f.Type):
		return ""
	}
	return fmt.Sprintf("is `%s`, but an argument is one value: a string, a bool, a number, an enum or a scalar over one of these", f.Type)
}

// IsText reports whether a prompt can answer with d: a scalar over string.
func IsText(d ast.Decl) bool {
	sd, ok := d.(*ast.ScalarDecl)
	return ok && sd.Primitive == "string"
}

// checkPromptResponse rejects prompt m, called name in a diagnostic, when it
// answers with anything but an [IsText], which a client puts into the
// conversation.
func (a *analyzer) checkPromptResponse(name string, m *ast.Method) {
	ref := responseRef(m)
	if ref == nil {
		a.diag(m.Pos, m.Pos, lexer.SeverityError, CodePromptResponse,
			"prompt %s has no response, but a prompt answers with the text to put into the conversation - declare `scalar Text string` and respond with it", name)
		return
	}
	t := &ast.TypeRef{Named: ref}
	facts := a.proj.elemFacts(a.pkg.Name, t)
	switch {
	case IsText(a.proj.Lookup(a.pkg.Name, ref.Name.String(), TypeRefDecls)), a.proj.namesNoType(a.pkg.Name, t):
	case facts.ResolvedPrim == "string" && facts.Category == CatPrimitive:
		a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodePromptResponse,
			"response string of prompt %s is a built-in primitive, which names no generated type - declare `scalar Text string` and respond with it", name)
	default:
		a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodePromptResponse,
			"response %s of prompt %s is no text, but a prompt answers with a scalar over string - declare `scalar Text string` and respond with it", ref, name)
	}
}

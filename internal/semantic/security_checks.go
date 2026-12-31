package semantic

import (
	"slices"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
)

// checkGuards checks, with [Options.EnforceSecurity], that a request can pass
// what guards each method, and that no middleware takes the generated
// [SecurityField].
func (a *analyzer) checkGuards() {
	if !a.opts.EnforceSecurity {
		return
	}
	if mw := a.pkg.Middlewares[SecurityField]; mw != nil {
		a.diag(mw.Pos, mw.Pos, lexer.SeverityError, CodeMiddlewareCollision,
			"middleware %q takes the ServiceContext field that security.enforce generates for the security schemes - rename the middleware", mw.Name)
	}
	for name, svc := range a.pkg.httpServices() {
		a.checkUnguardedRoles(name, svc)
		a.checkCredentialClashes(name, svc)
	}
}

// checkUnguardedRoles reports each @roles that applies to methods of svc no
// @security applies to: without one a request has no caller.
func (a *analyzer) checkUnguardedRoles(svcName string, svc *ServiceInfo) {
	var unguarded []*ast.Decorator
	methods := map[*ast.Decorator][]string{}
	for _, m := range svc.Methods {
		if service, member, _ := svc.InheritedDecorators(m, "security"); len(service)+len(member) > 0 {
			continue
		}
		service, member, _ := svc.InheritedDecorators(m, "roles")
		for _, d := range slices.Concat(service, member) {
			if methods[d] == nil {
				unguarded = append(unguarded, d)
			}
			methods[d] = append(methods[d], m.Name)
		}
	}
	for _, d := range unguarded {
		noun := "method"
		if len(methods[d]) > 1 {
			noun = "methods"
		}
		a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDecoratorRef,
			"@roles: no @security applies to %s %s of service %q, so there is no caller to check - add an @security there or on the service, or drop the @roles; @ignoreSecurity drops one a method inherits",
			noun, quotedNames(methods[d]), svcName)
	}
}

// checkCredentialClashes reports the schemes a method of svc requires together
// that read one [CredentialPlace], at the inner one and once per name written;
// a request carries one credential there.
func (a *analyzer) checkCredentialClashes(svcName string, svc *ServiceInfo) {
	reported := map[lexer.Position]bool{}
	for _, m := range svc.Methods {
		for _, req := range SecurityRequirements(svc.GuardPlaces(m)) {
			held := map[CredentialPlace]ast.ArgName{}
			for _, scheme := range req {
				place, ok := a.opts.Schemes[scheme.Value].Credential()
				if !ok {
					continue
				}
				first, taken := held[place]
				if !taken {
					held[place] = scheme
					continue
				}
				if reported[scheme.Pos] {
					continue
				}
				reported[scheme.Pos] = true
				d := a.diag(scheme.Pos, scheme.Pos, lexer.SeverityError, CodeDecoratorRef,
					"@security: %s.%s requires both %q and %q, and a request carries only one credential in %s, so none can pass - drop one; write each in its own @security at one place to accept either; or put @ignoreSecurity on the method to drop what it inherits",
					svcName, m.Name, first.Value, scheme.Value, place)
				d.Related = related(first.Pos, "also required here")
			}
		}
	}
}

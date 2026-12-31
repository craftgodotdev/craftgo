package semantic

import (
	"fmt"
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

// checkRolesEnum reports ref, [Options.RolesEnum], on the manifest when it is
// set and names no enum of the design, whether or not an @roles uses it.
func (c *projectChecks) checkRolesEnum(ref string) {
	if ref == "" {
		return
	}
	if _, ed := c.proj.RolesEnum(ref); ed == nil {
		c.diag(c.manifest, lexer.SeverityError, CodeRefUnknownSymbol, "%s", unknownRolesEnum(ref))
	}
}

// unknownRolesEnum says that ref, [Options.RolesEnum], names no enum.
func unknownRolesEnum(ref string) string {
	return fmt.Sprintf("security.roles names %q, which is no enum of the design - declare it, or set `security.roles` to the enum of the roles as `package.Enum`", ref)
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

// checkCredentialClashes reports each method of svc no request can pass, as
// every one of its requirements asks for two schemes that read one
// [CredentialPlace]: at the inner scheme of each such two, once per name
// written.
func (a *analyzer) checkCredentialClashes(svcName string, svc *ServiceInfo) {
	reported := map[lexer.Position]bool{}
	for _, m := range svc.Methods {
		reqs := SecurityRequirements(svc.GuardPlaces(m))
		if slices.ContainsFunc(reqs, func(req []ast.ArgName) bool { return Passable(req, a.opts.Schemes) }) {
			continue
		}
		for _, req := range reqs {
			for _, clash := range credentialClashes(req, a.opts.Schemes) {
				if reported[clash.second.Pos] {
					continue
				}
				reported[clash.second.Pos] = true
				d := a.diag(clash.second.Pos, clash.second.Pos, lexer.SeverityError, CodeDecoratorRef,
					"@security: %s.%s requires both %q and %q, and a request carries only one credential in %s, so none can pass - drop one; write each in its own @security at one place to accept either; or put @ignoreSecurity on the method to drop what it inherits",
					svcName, m.Name, clash.first.Value, clash.second.Value, clash.place)
				d.Related = related(clash.first.Pos, "also required here")
			}
		}
	}
}

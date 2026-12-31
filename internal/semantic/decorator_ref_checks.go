package semantic

import (
	"fmt"
	"slices"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/lexer"
)

// checkDecoratorRefs resolves the names the decorators at s refer to: the
// fields a type's @requiresOneOf and @mutuallyExclusive list, and the names
// @errors, @middlewares, @security and @roles take where s allows them. A decorator
// with an argument the parser could not read is left to that parse error.
func (a *analyzer) checkDecoratorRefs(s decoratorSite) {
	if td, ok := s.decl.(*ast.TypeDecl); ok && s.level == LvlType {
		a.checkFieldGroupRefs(td.Name, s.decs, td.Body)
		return
	}
	for _, d := range s.decs {
		if !s.allows(d.Name) || d.HoldsBadExpr() {
			continue
		}
		switch d.Name {
		case "errors":
			a.checkErrorsRef(d, (s.level|s.member)&LvlTool != 0)
		case "middlewares":
			a.checkMiddlewareRef(d)
		case "security":
			a.checkSecurityRef(d)
		case "roles":
			a.checkRolesRef(d)
		}
	}
}

// checkFieldGroupRefs checks each field a type's @requiresOneOf or
// @mutuallyExclusive lists: listed once, a field of the type (mixin fields
// included) and fit for a cross-field group.
func (a *analyzer) checkFieldGroupRefs(typeName string, decs []*ast.Decorator, body []ast.TypeMember) {
	var byName map[string]*ast.Field
	var incomplete bool
	getFields := func() map[string]*ast.Field {
		if byName != nil {
			return byName
		}
		var fields []FlatField
		fields, incomplete = a.proj.flattenFields(a.pkg.Name, a.pkg.Name, body, nil, nil, nil)
		byName = map[string]*ast.Field{}
		for _, ff := range fields {
			if _, dup := byName[ff.Field.Name]; !dup {
				byName[ff.Field.Name] = ff.Field
			}
		}
		return byName
	}
	for _, d := range decs {
		if (d.Name != "requiresOneOf" && d.Name != "mutuallyExclusive") || d.HoldsBadExpr() {
			continue
		}
		seen := map[string]bool{}
		for _, name := range ast.ArgNames(d) {
			if seen[name.Value] {
				a.diag(name.Pos, name.Pos, lexer.SeverityWarning, CodeDuplicateGroupField,
					"@%s on type %s: field %q listed more than once",
					d.Name, typeName, name.Value)
				continue
			}
			seen[name.Value] = true
			f, ok := getFields()[name.Value]
			if !ok {
				if incomplete {
					continue // an unresolved, already reported mixin may promote it
				}
				a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
					"@%s on type %s: %q is not a field of this type",
					d.Name, typeName, name.Value)
				continue
			}
			reportCrossFieldMemberIssues(d.Name, typeName, name.Value, ResolveField(f, a.pkg, a.proj), func(code, msg string) {
				a.diag(name.Pos, name.Pos, lexer.SeverityError, code, "%s", msg)
			})
		}
		if d.Name == "mutuallyExclusive" && len(seen) < 2 {
			a.diag(d.Pos, decoratorEnd(d), lexer.SeverityWarning, CodeMutExSingleField,
				"@mutuallyExclusive needs at least 2 distinct fields (got %d) - the runtime check can never fire",
				len(seen))
		}
	}
}

// reportCrossFieldMemberIssues reports every reason rf cannot join a
// cross-field group; a member without a clean presence check gets only that one.
func reportCrossFieldMemberIssues(decName, typeName, memberName string, rf ResolvedField, report func(code, msg string)) {
	f := rf.Field
	if presenceUnclean(rf) {
		report(CodeCrossFieldNotOptional, fmt.Sprintf(
			"@%s on type %s: field %q has no clean present/absent state for a cross-field group - a slice / map is checked by emptiness (`len(...) > 0`) and a `bytes` / `any` member is always treated as present, while the group's OpenAPI requires it be present and non-null. Reference a pointer-backed field (string, number, bool, struct, enum, or a scalar) instead.",
			decName, typeName, memberName))
		return
	}
	if !f.Type.Optional && !ast.HasDecorator(f.Decorators, "nullable") {
		report(CodeCrossFieldNotOptional, fmt.Sprintf(
			"@%s on type %s: field %q must be optional (`?`) or `@nullable` - a cross-field group needs an unambiguous present/absent state, but a plain field is checked by zero-value emptiness, which disagrees with the OpenAPI schema",
			decName, typeName, memberName))
	}
	if ast.HasDecorator(f.Decorators, "sensitive") {
		report(CodeCrossFieldNotOptional, fmt.Sprintf(
			"@%s on type %s: field %q is @sensitive (server-only, not on the wire), so it can't participate in a cross-field group. Reference a body field instead.",
			decName, typeName, memberName))
	}
	if kind, _, bound := wireBinding(f); bound {
		report(CodeCrossFieldNotOptional, fmt.Sprintf(
			"@%s on type %s: field %q is bound to @%s and does not ride the JSON body, so it can't participate in a body-level cross-field group. Reference a body field instead.",
			decName, typeName, memberName, kind))
	}
	if ast.HasDecorator(f.Decorators, "default") {
		report(CodeCrossFieldNotOptional, fmt.Sprintf(
			"@%s on type %s: field %q carries @default, so it is always present at runtime and the cross-field check is a no-op the OpenAPI contradicts. Drop @default or the cross-field reference.",
			decName, typeName, memberName))
	}
}

// presenceUnclean reports whether a member's presence cannot be a nil
// check: a slice or map is tested by emptiness and bytes or any counts as
// always present. A file is nil exactly when absent, and a raw field when
// absent unless it holds an explicit null, which the check also counts as
// absent.
func presenceUnclean(rf ResolvedField) bool {
	return rf.IsNilable && !rf.SpellsPointer() && rf.Category != CatRawBytes
}

// checkErrorsRef resolves every @errors name: a qualified `pkg.Name` in
// pkg, a bare name in any package. On a tool, whose failed call gives an AI the
// error's @doc, it warns of an error without one.
func (a *analyzer) checkErrorsRef(d *ast.Decorator, onTool bool) {
	for _, name := range ast.ArgNames(d) {
		ed, declared := a.proj.Lookup(a.pkg.Name, name.Value, ErrorDecls).(*ast.ErrorDecl)
		switch {
		case !declared:
			a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
				"@errors: %q is not a declared error type in any package", name.Value)
		case onTool && !documented(ed.Decorators):
			a.diag(name.Pos, name.Pos, lexer.SeverityWarning, CodeToolErrorDocMissing,
				"@errors: error %s has no @doc, so naming it here tells an AI nothing - add one that says what to do when a call fails with it", name.Value)
		}
	}
}

// checkMiddlewareRef is [analyzer.checkErrorsRef] for @middlewares.
func (a *analyzer) checkMiddlewareRef(d *ast.Decorator) {
	for _, name := range ast.ArgNames(d) {
		if a.middlewareDeclared(name.Value) {
			continue
		}
		a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
			"@middlewares: %q is not a declared middleware in any package", name.Value)
	}
}

// checkSecurityRef checks every @security scheme name against
// [Options.SecuritySchemes]; a nil list skips the check unless
// [Options.EnforceSecurity], which also wants a scheme the guard can read.
func (a *analyzer) checkSecurityRef(d *ast.Decorator) {
	if a.opts.SecuritySchemes == nil && !a.opts.EnforceSecurity {
		return
	}
	for _, name := range ast.ArgNames(d) {
		sc := a.opts.Schemes[name.Value]
		switch {
		case a.opts.SecuritySchemes == nil:
			a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
				"@security: scheme %q is not declared, so security.enforce cannot tell where its credential rides - declare it in openapi.securitySchemes, which %s does not have",
				name.Value, config.Filename)
		case !slices.Contains(a.opts.SecuritySchemes, name.Value):
			a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
				"@security: scheme %q is not declared in openapi.securitySchemes (known: %s)",
				name.Value, joinQuoted(a.opts.SecuritySchemes))
		case a.opts.EnforceSecurity && sc.Kind() == SchemeUnsupported:
			a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
				"@security: security.enforce cannot check scheme %q (type %q, scheme %q, in %q, name %q) - declare it as type http with scheme bearer or basic, type apiKey with a name and in header, query or cookie, type oauth2 or type openIdConnect",
				name.Value, sc.Type, sc.Scheme, sc.In, sc.Name)
		}
	}
}

// checkRolesRef checks that the manifest says what an @roles is checked
// against, then every name of it against the members of [Options.RolesEnum].
func (a *analyzer) checkRolesRef(d *ast.Decorator) {
	_, ed := a.proj.RolesEnum(a.opts.RolesEnum)
	var problem string
	switch {
	case !a.opts.EnforceSecurity:
		problem = "nothing checks it while @security is not enforced - set `security.enforce: true` in " + config.Filename + ", and `security.roles` to the enum of the roles as `package.Enum`"
	case a.opts.RolesEnum == "":
		problem = config.Filename + " does not say which enum its names are members of - set `security.roles` to that enum as `package.Enum`"
	case ed == nil:
		problem = fmt.Sprintf("security.roles names %q, which is no enum of the design - declare it, or set `security.roles` to the enum of the roles as `package.Enum`", a.opts.RolesEnum)
	}
	if problem != "" {
		a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDecoratorRef, "@roles: %s", problem)
		return
	}
	for _, name := range ast.ArgNames(d) {
		if EnumMember(ed, name.Value) == nil {
			a.diag(name.Pos, name.Pos, lexer.SeverityError, CodeDecoratorRef,
				"@roles: %q is not a member of enum %s; expected one of %s",
				name.Value, a.opts.RolesEnum, enumValueList(ed))
		}
	}
}

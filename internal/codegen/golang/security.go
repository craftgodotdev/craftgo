package golang

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/designopts"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/semantic"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// rolesField is the field of the generated Security struct that answers every @roles.
const rolesField = "Roles"

// projectSecurity is what security.enforce generates for: the schemes and the roles that guard the
// routes of a project. It has no Schemes when nothing guards one.
type projectSecurity struct {
	// Schemes are the schemes an @security names, in name order.
	Schemes []securityScheme
	// Roles is the first use of an @roles, nil without one.
	Roles *guardUse
	// JWTField gives a new ServiceContext a JWT field for the auth.JWT of the `auth:` block: a scheme
	// takes it and no middleware has the name.
	JWTField bool
}

// securityScheme is one scheme of a [projectSecurity], which fills a field of the generated Security
// struct through a scaffold of its own.
type securityScheme struct {
	semantic.SecurityScheme
	// Name is the scheme's key in openapi.securitySchemes.
	Name string
	// Field is the scheme's field in the Security struct; its constructor is New<Field>Security.
	Field string
	// JWT is the variable of main.go that holds the auth.JWT the constructor takes: one of its own
	// for an openIdConnect scheme, the one of the `auth:` block for another JWT scheme, "" for none.
	JWT string
	// Use is the first use of an @security that names the scheme.
	Use guardUse
}

// sharedJWT is the variable of main.go that holds the auth.JWT of the `auth:` block.
const sharedJWT = "jwt"

// guardUse is a guarded method, as `Orders.Mine`, and a decorator that guards it, as
// `@security(bearer)`.
type guardUse struct {
	Method, Decorator string
}

// securityOf collects the [projectSecurity] of proj, which is zero without security.enforce.
func securityOf(proj *semantic.Project, cfg *config.Config) projectSecurity {
	var sec projectSecurity
	if !cfg.Security.Enforce {
		return sec
	}
	uses := map[string]guardUse{}
	for s := range projectSegments(proj, cfg.Output.FileCase) {
		for m := range s.methods() {
			use := func(decorator string, args []ast.ArgName) guardUse {
				return guardUse{Method: s.name + "." + m.Name, Decorator: decorator + "(" + joinNames(args) + ")"}
			}
			for _, place := range s.svc.GuardPlaces(m) {
				for _, schemes := range place.Alternatives {
					for _, scheme := range schemes {
						if _, ok := uses[scheme.Value]; !ok {
							uses[scheme.Value] = use("@security", schemes)
						}
					}
				}
				if place.Roles != nil && sec.Roles == nil {
					first := use("@roles", place.Roles)
					sec.Roles = &first
				}
			}
		}
	}
	declared := designopts.SecuritySchemes(cfg)
	for _, name := range slices.Sorted(maps.Keys(uses)) {
		sec.Schemes = append(sec.Schemes, securityScheme{
			SecurityScheme: declared[name],
			Name:           name,
			Field:          idents.GoFieldName(name),
			JWT:            sec.jwtOf(declared[name], name),
			Use:            uses[name],
		})
	}
	sec.JWTField = sec.HasJWT() && !slices.ContainsFunc(projectMiddlewares(proj), func(mw middlewareData) bool { return mw.Name == "JWT" })
	return sec
}

// jwtOf returns the [securityScheme.JWT] of sc, called name, which no scheme of sec has as its own.
func (sec projectSecurity) jwtOf(sc semantic.SecurityScheme, name string) string {
	switch {
	case sc.IsOpenIDConnect():
		return numbered(idents.FileName(name, idents.FileCaseCamel)+"JWT", func(local string) bool {
			return slices.ContainsFunc(sec.Schemes, func(have securityScheme) bool { return have.JWT == local })
		})
	case sc.IsJWT():
		return sharedJWT
	}
	return ""
}

// joinNames renders args as a decorator lists them.
func joinNames(args []ast.ArgName) string {
	names := make([]string, len(args))
	for i, a := range args {
		names[i] = a.Value
	}
	return strings.Join(names, ", ")
}

// HasJWT reports whether a scheme takes the JWTs that the auth.JWT of the `auth:` block verifies.
func (sec projectSecurity) HasJWT() bool {
	return slices.ContainsFunc(sec.Schemes, func(sc securityScheme) bool { return sc.JWT == sharedJWT })
}

// OpenIDConnect returns the openIdConnect schemes, whose issuers the `security:` block holds.
func (sec projectSecurity) OpenIDConnect() []securityScheme {
	return slices.DeleteFunc(slices.Clone(sec.Schemes), func(sc securityScheme) bool { return !sc.IsOpenIDConnect() })
}

// checkNames rejects a scheme whose name makes no Go name, or one that another scheme, or the field
// of the roles, has, and two that write one scaffold file.
func (sec projectSecurity) checkNames(fileCase string) error {
	fields, files := map[string]string{}, map[string]string{}
	for _, sc := range sec.Schemes {
		if !token.IsExported(sc.Field) || !token.IsIdentifier(sc.Field) {
			return fmt.Errorf("openapi.securitySchemes: %q makes no Go name to generate its check under - rename it", sc.Name)
		}
		if sc.Field == rolesField {
			return fmt.Errorf("openapi.securitySchemes: %q makes the Go name %s, the field of the generated %s struct that answers every @roles - rename it",
				sc.Name, rolesField, semantic.SecurityField)
		}
		if first, dup := fields[sc.Field]; dup {
			return fmt.Errorf("openapi.securitySchemes: %q and %q both make the Go name %s - rename one", first, sc.Name, sc.Field)
		}
		fields[sc.Field] = sc.Name
		file := idents.SecurityFileName(sc.Name, fileCase) + ".go"
		if first, dup := files[file]; dup {
			return fmt.Errorf("openapi.securitySchemes: %q and %q both write the scaffold %s - rename one", first, sc.Name, file)
		}
		files[file] = sc.Name
	}
	return nil
}

// Verifier is the type of pkg/auth that sc's field holds.
func (sc securityScheme) Verifier() string {
	if sc.Kind() == semantic.SchemeBasic {
		return "BasicVerifier"
	}
	return "Verifier"
}

// Static is the function of pkg/auth that checks sc's credential against one fixed value.
func (sc securityScheme) Static() string {
	if sc.Kind() == semantic.SchemeBasic {
		return "StaticBasic"
	}
	return "StaticKey"
}

// Summary describes sc as openapi.securitySchemes declares it: `http bearer`, `apiKey in header
// X-Ops-Token`.
func (sc securityScheme) Summary() string {
	switch sc.Type {
	case "http":
		return "http " + strings.ToLower(sc.Scheme)
	case "apiKey":
		place, _ := sc.Credential()
		return "apiKey in " + place.In + " " + commentText(place.Name)
	}
	return sc.Type
}

// CredentialDoc says what a request carries for sc.
func (sc securityScheme) CredentialDoc() string {
	switch sc.Kind() {
	case semantic.SchemeBearer:
		return "the token of an Authorization: Bearer header"
	case semantic.SchemeBasic:
		return "the username and password of an Authorization: Basic header"
	}
	place, _ := sc.Credential()
	switch name := commentText(place.Name); place.In {
	case wire.BindingQuery:
		return "the value of the `" + name + "` query parameter"
	case wire.BindingCookie:
		return "the value of the `" + name + "` cookie"
	default:
		return "the value of the " + name + " header"
	}
}

// Params names the parameters sc's verifier gets the credential in.
func (sc securityScheme) Params() string {
	switch sc.Kind() {
	case semantic.SchemeBearer:
		return "token"
	case semantic.SchemeBasic:
		return "username, password"
	}
	return "key"
}

// commentText escapes what would end a line comment in name, which the manifest may hold.
func commentText(name string) string {
	quoted := strconv.Quote(name)
	return quoted[1 : len(quoted)-1]
}

// schemeExpr renders sc over verifier, a Go expression, as the pkg/auth scheme that reads its
// credential.
func schemeExpr(sc semantic.SecurityScheme, verifier string) string {
	switch sc.Kind() {
	case semantic.SchemeBearer:
		return "auth.Bearer(" + verifier + ")"
	case semantic.SchemeBasic:
		return "auth.Basic(" + verifier + ")"
	}
	// auth.Header, auth.Query and auth.Cookie are named after the place.
	place, _ := sc.Credential()
	return fmt.Sprintf("auth.%s(%q, %s)", idents.PascalCase(place.In), place.Name, verifier)
}

// rolesEnum is the enum of security.roles, and the generated package that declares it.
type rolesEnum struct {
	pkg  goImport
	decl *ast.EnumDecl
}

// rolesEnumOf returns the enum cfg's security.roles names, nil when proj has none.
func rolesEnumOf(proj *semantic.Project, cfg *config.Config) *rolesEnum {
	pkg, decl := proj.RolesEnum(cfg.Security.Roles)
	if decl == nil {
		return nil
	}
	return &rolesEnum{pkg: goImport{Alias: pkg.Name, Path: outputsOf(cfg).types.sub(pkg.Name).pkg}, decl: decl}
}

// goType spells e as the file of imports names it, "" for no enum.
func (e *rolesEnum) goType(imports *importSet) string {
	if e == nil {
		return ""
	}
	return imports.add(e.pkg.Alias, e.pkg.Path) + "." + e.decl.Name
}

// constant spells e's member called name as the file of imports names it.
func (e *rolesEnum) constant(imports *importSet, name string) string {
	return imports.add(e.pkg.Alias, e.pkg.Path) + "." + enumConst(e.decl, name)
}

// schemeData is the template input for security_scheme.tmpl.
type schemeData struct {
	securityScheme
	ImportDecl string
}

// rolesData is the template input for security_principal.tmpl and security_roles.tmpl; RoleType is
// the Go type of a role, "" when the manifest names no enum of them.
type rolesData struct {
	ImportDecl string
	RoleType   string
}

// generateSecurity writes the gen-once scaffolds under output.security of a project with a guarded
// route: the caller, what checks the credential of each scheme, and what answers an @roles.
func generateSecurity(proj *semantic.Project, cfg *config.Config, projectRoot string) error {
	sec := securityOf(proj, cfg)
	if len(sec.Schemes) == 0 {
		return nil
	}
	if err := sec.checkNames(cfg.Output.FileCase); err != nil {
		return err
	}
	dir := outputsOf(cfg).security
	enum := rolesEnumOf(proj, cfg)
	withRoles := func(std string) rolesData {
		imports := newImportSet(cfg.Package, nil, goImport{}, securityNames)
		imports.use(std)
		imports.use(authImport)
		role := enum.goType(imports)
		return rolesData{ImportDecl: imports.decl(), RoleType: role}
	}
	if err := writeGoOnce(dir.at(projectRoot, "principal.go"), tmpl("security_principal.tmpl"), withRoles("context")); err != nil {
		return err
	}
	for _, sc := range sec.Schemes {
		imports := newImportSet(cfg.Package, nil, goImport{}, securityNames)
		imports.use("net/http")
		imports.use(authImport)
		imports.use(serverImport)
		file := idents.SecurityFileName(sc.Name, cfg.Output.FileCase) + ".go"
		if err := writeGoOnce(dir.at(projectRoot, file), tmpl("security_scheme.tmpl"), schemeData{sc, imports.decl()}); err != nil {
			return err
		}
	}
	if sec.Roles == nil {
		return nil
	}
	return writeGoOnce(dir.at(projectRoot, "roles.go"), tmpl("security_roles.tmpl"), withRoles("net/http"))
}

// routeGuards renders the guards of the routes in one routes.go.
type routeGuards struct {
	// Locals are the variables RegisterRoutes declares for the guards.
	Locals  []guardLocal
	imports *importSet
	schemes map[string]string // scheme → its local
	roles   string            // local of what answers an @roles
	enum    *rolesEnum
}

// guardLocal is one `Name := Expr` line of routes.tmpl.
type guardLocal struct {
	Name, Expr string
}

// newRouteGuards declares in imports, the file's set, what the guards of the methods of contribs
// name; without security.enforce it guards none.
func newRouteGuards(contribs []segment, cfg *config.Config, r *projectResolver, imports *importSet) routeGuards {
	g := routeGuards{imports: imports, schemes: map[string]string{}}
	if !cfg.Security.Enforce {
		return g
	}
	hasRoles := false
	for _, c := range contribs {
		for m := range c.methods() {
			for _, place := range c.svc.GuardPlaces(m) {
				for _, scheme := range slices.Concat(place.Alternatives...) {
					g.schemes[scheme.Value] = ""
				}
				hasRoles = hasRoles || place.Roles != nil
			}
		}
	}
	if len(g.schemes) == 0 {
		return g
	}
	imports.use(authImport)
	declared := designopts.SecuritySchemes(cfg)
	for _, name := range slices.Sorted(maps.Keys(g.schemes)) {
		local := imports.local(idents.FileName(name, idents.FileCaseCamel))
		g.schemes[name] = local
		g.Locals = append(g.Locals, guardLocal{local, schemeExpr(declared[name], securitySlot("svcCtx", idents.GoFieldName(name)))})
	}
	if hasRoles {
		g.enum = rolesEnumOf(r.Project(), cfg)
		g.roles = imports.local("roles")
		g.Locals = append(g.Locals, guardLocal{g.roles, securitySlot("svcCtx", rolesField)})
	}
	return g
}

// securitySlot renders field of the Security struct of svcCtx, a ServiceContext.
func securitySlot(svcCtx, field string) string {
	return svcCtx + "." + semantic.SecurityField + "." + field
}

// middleware renders the guard of m, a method of svc, as an argument of srv.Handle, "" for a method
// nothing guards.
func (g routeGuards) middleware(svc *semantic.ServiceInfo, m *ast.Method) string {
	if len(g.schemes) == 0 {
		return ""
	}
	args := guardArgs(svc.GuardPlaces(m), func(scheme string) string { return g.schemes[scheme] }, func(names []ast.ArgName) string {
		roles := make([]string, len(names))
		for i, n := range names {
			roles[i] = g.enum.constant(g.imports, n.Value)
		}
		return g.roles + ".Of(" + strings.Join(roles, ", ") + ")"
	})
	if len(args) == 0 {
		return ""
	}
	return "auth.Require(" + strings.Join(args, ", ") + ")"
}

// guardArgs renders the arguments of the auth.Require that checks places, the
// [semantic.ServiceInfo.GuardPlaces] of a method: the @security of every place, whose schemes name
// the caller, then the one question about it, on the [semantic.GuardRoles] of places. scheme renders
// one scheme, and roles what asks about a list.
func guardArgs(places []semantic.GuardPlace, scheme func(name string) string, roles func(names []ast.ArgName) string) []string {
	var args []string
	add := func(arg string) {
		if !slices.Contains(args, arg) {
			args = append(args, arg)
		}
	}
	for _, place := range places {
		var alternatives [][]string
		for _, names := range place.Alternatives {
			schemes := make([]string, len(names))
			for i, n := range names {
				schemes[i] = scheme(n.Value)
			}
			if !slices.ContainsFunc(alternatives, func(have []string) bool { return slices.Equal(have, schemes) }) {
				alternatives = append(alternatives, schemes)
			}
		}
		if len(alternatives) == 1 {
			for _, s := range alternatives[0] {
				add(s)
			}
			continue
		}
		var either []string
		for _, schemes := range alternatives {
			alternative := strings.Join(schemes, ", ")
			if len(schemes) > 1 {
				alternative = "auth.All(" + alternative + ")"
			}
			either = append(either, alternative)
		}
		if len(either) > 0 {
			add("auth.Any(" + strings.Join(either, ", ") + ")")
		}
	}
	if names := semantic.GuardRoles(places); names != nil {
		args = append(args, roles(names))
	}
	return args
}

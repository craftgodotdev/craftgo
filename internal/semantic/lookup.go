package semantic

import (
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
)

// DeclKind is a bit set of declaration kinds to search.
type DeclKind uint8

const (
	TypeDecls DeclKind = 1 << iota
	EnumDecls
	ScalarDecls
	ErrorDecls
	MiddlewareDecls
	ServiceDecls // primary `service` declarations
	EventDecls
	MCPDecls // primary `mcp` declarations

	AnyDecl = TypeDecls | EnumDecls | ScalarDecls | ErrorDecls | MiddlewareDecls | ServiceDecls | EventDecls | MCPDecls
	// TypeRefDecls are the kinds a type reference may name.
	TypeRefDecls = TypeDecls | EnumDecls | ScalarDecls
)

// Decl returns the declaration of name among the selected kinds, or nil.
// Kinds are searched in [Package.Decls] order; the first match wins.
func (p *Package) Decl(name string, kinds DeclKind) ast.Decl {
	if kinds&TypeDecls != 0 {
		if d, ok := p.Types[name]; ok {
			return d
		}
	}
	if kinds&EnumDecls != 0 {
		if d, ok := p.Enums[name]; ok {
			return d
		}
	}
	if kinds&ScalarDecls != 0 {
		if d, ok := p.Scalars[name]; ok {
			return d
		}
	}
	if kinds&ErrorDecls != 0 {
		if d, ok := p.Errors[name]; ok {
			return d
		}
	}
	if kinds&MiddlewareDecls != 0 {
		if d, ok := p.Middlewares[name]; ok {
			return d
		}
	}
	if kinds&EventDecls != 0 {
		if d, ok := p.Events[name]; ok {
			return d
		}
	}
	if si := p.Services[name]; si != nil && kinds&blockKind(si.Primary) != 0 {
		return si.Primary
	}
	return nil
}

// Decls returns every declaration of the selected kinds, ordered by kind
// (type, enum, scalar, error, middleware, event, then service and mcp
// together), then by name.
func (p *Package) Decls(kinds DeclKind) []ast.Decl {
	var out []ast.Decl
	if kinds&TypeDecls != 0 {
		out = appendDecls(out, p.Types)
	}
	if kinds&EnumDecls != 0 {
		out = appendDecls(out, p.Enums)
	}
	if kinds&ScalarDecls != 0 {
		out = appendDecls(out, p.Scalars)
	}
	if kinds&ErrorDecls != 0 {
		out = appendDecls(out, p.Errors)
	}
	if kinds&MiddlewareDecls != 0 {
		out = appendDecls(out, p.Middlewares)
	}
	if kinds&EventDecls != 0 {
		out = appendDecls(out, p.Events)
	}
	for _, name := range p.ServiceNames() {
		if sd := p.Services[name].Primary; kinds&blockKind(sd) != 0 {
			out = append(out, sd)
		}
	}
	return out
}

// blockKind returns the kind of primary declaration sd is or, as an extend
// block, extends; 0 for nil.
func blockKind(sd *ast.ServiceDecl) DeclKind {
	switch {
	case sd == nil:
		return 0
	case sd.MCP:
		return MCPDecls
	}
	return ServiceDecls
}

func appendDecls[D ast.Decl](out []ast.Decl, table map[string]D) []ast.Decl {
	for _, name := range slices.Sorted(maps.Keys(table)) {
		out = append(out, table[name])
	}
	return out
}

// ServiceNames returns the names of p's services and mcp blocks, sorted.
func (p *Package) ServiceNames() []string {
	return slices.Sorted(maps.Keys(p.Services))
}

// httpServices returns p's services by name, in name order, without its mcp
// blocks: a member of one is no HTTP operation, and rules of its own say how the
// fields of its request bind.
func (p *Package) httpServices() iter.Seq2[string, *ServiceInfo] { return p.blocks(false) }

// blocks returns p's mcp blocks, or its services, by name, in name order.
func (p *Package) blocks(mcp bool) iter.Seq2[string, *ServiceInfo] {
	return func(yield func(string, *ServiceInfo) bool) {
		for _, name := range p.ServiceNames() {
			if si := p.Services[name]; si.MCP() == mcp && !yield(name, si) {
				return
			}
		}
	}
}

// PackageNames returns the names of p's packages, sorted.
func (p *Project) PackageNames() []string {
	return slices.Sorted(maps.Keys(p.Packages))
}

// MCPBlocks returns p's mcp blocks, each with the name of its package, in name
// order.
func (p *Project) MCPBlocks() iter.Seq2[string, *ServiceInfo] {
	return func(yield func(string, *ServiceInfo) bool) {
		for _, pkgName := range p.PackageNames() {
			for _, si := range p.Packages[pkgName].blocks(true) {
				if !yield(pkgName, si) {
					return
				}
			}
		}
	}
}

// resolve returns the package q names a declaration of and that
// declaration's name: a bare name resolves in home, `pkg.Name` in pkg. The
// package is nil when the project has none of that name, q has more
// qualifiers, or q names a type parameter.
func (p *Project) resolve(home string, q *ast.QualifiedIdent) (*Package, string) {
	if p == nil || q == nil || p.namesTypeParam(q) {
		return nil, ""
	}
	switch len(q.Parts) {
	case 1:
		return p.Packages[home], q.Parts[0]
	case 2:
		return p.Packages[q.Parts[0]], q.Parts[1]
	}
	return nil, ""
}

// namesTypeParam reports whether q, in the body of a generic type, names one
// of the type's parameters, which no declaration of the same name replaces.
func (p *Project) namesTypeParam(q *ast.QualifiedIdent) bool {
	return p != nil && p.typeParams[q]
}

// typeParamRefs returns each reference, in the body of a generic type of
// pkgs, to one of the type's parameters.
func typeParamRefs(pkgs map[string]*Package) map[*ast.QualifiedIdent]bool {
	refs := map[*ast.QualifiedIdent]bool{}
	for _, pkg := range pkgs {
		for _, td := range pkg.Types {
			walkTypeRefs(td, func(n *ast.NamedTypeRef, typeParams []string, _ bool) {
				if n.Name != nil && len(n.Name.Parts) == 1 && slices.Contains(typeParams, n.Name.Parts[0]) {
					refs[n.Name] = true
				}
			})
		}
	}
	return refs
}

// resolveName is [Project.resolve] for a reference spelled as text.
func (p *Project) resolveName(home, ref string) (*Package, string) {
	return p.resolve(home, &ast.QualifiedIdent{Parts: strings.Split(ref, ".")})
}

// projectWideDecls are the kinds a bare name finds in any package: a
// middleware or an error its own package does not declare.
const projectWideDecls = MiddlewareDecls | ErrorDecls

// Lookup returns the declaration name refers to among the selected kinds,
// or nil: a qualified `pkg.Name` in pkg only, a bare name in homePkg, then,
// for [projectWideDecls], in the other packages in name order.
func (p *Project) Lookup(homePkg, name string, kinds DeclKind) ast.Decl {
	_, d := p.find(homePkg, name, kinds)
	return d
}

// find is [Project.Lookup], returning the package of the declaration too.
func (p *Project) find(homePkg, name string, kinds DeclKind) (*Package, ast.Decl) {
	if pkg, sym := p.resolveName(homePkg, name); pkg != nil {
		if d := pkg.Decl(sym, kinds); d != nil {
			return pkg, d
		}
	}
	if kinds&projectWideDecls == 0 || strings.Contains(name, ".") {
		return nil, nil
	}
	for _, pkgName := range p.PackageNames() {
		if pkgName == homePkg {
			continue
		}
		if d := p.Packages[pkgName].Decl(name, kinds&projectWideDecls); d != nil {
			return p.Packages[pkgName], d
		}
	}
	return nil, nil
}

// middlewareDeclared reports whether name, bare or `pkg.Name`, is a declared middleware.
func (a *analyzer) middlewareDeclared(name string) bool {
	return a.proj.Lookup(a.pkg.Name, name, MiddlewareDecls) != nil
}

// primaryElsewhere returns the package and declaration of the primary that
// extend block e names, one of e's kind, in another package, or ("", nil).
func (a *analyzer) primaryElsewhere(e *ast.ServiceDecl) (string, *ast.ServiceDecl) {
	for _, pkgName := range slices.Sorted(maps.Keys(a.proj.Packages)) {
		pkg := a.proj.Packages[pkgName]
		if pkg == nil || pkg == a.pkg {
			continue
		}
		if primary, ok := pkg.Decl(e.Name, blockKind(e)).(*ast.ServiceDecl); ok {
			return pkgName, primary
		}
	}
	return "", nil
}

// refDisplay spells (pkgName, name) bare in the analyser's own package and
// qualified elsewhere.
func (a *analyzer) refDisplay(pkgName, name string) string {
	if pkgName == a.pkg.Name {
		return name
	}
	return pkgName + "." + name
}

// lookupScalarIn returns the scalar n names, a bare name resolving in
// homePkg, or nil.
func (a *analyzer) lookupScalarIn(homePkg string, n *ast.NamedTypeRef) *ast.ScalarDecl {
	if n == nil {
		return nil
	}
	pkg, sym := a.proj.resolve(homePkg, n.Name)
	if pkg == nil {
		return nil
	}
	return pkg.Scalars[sym]
}

// lookupScalar is [analyzer.lookupScalarIn] for the analyser's own package.
func (a *analyzer) lookupScalar(n *ast.NamedTypeRef) *ast.ScalarDecl {
	return a.lookupScalarIn(a.pkg.Name, n)
}

// lookupEnumIn is the enum counterpart of [analyzer.lookupScalarIn].
func (a *analyzer) lookupEnumIn(homePkg string, n *ast.NamedTypeRef) *ast.EnumDecl {
	if n == nil {
		return nil
	}
	pkg, sym := a.proj.resolve(homePkg, n.Name)
	if pkg == nil {
		return nil
	}
	return pkg.Enums[sym]
}

// lookupEnum is [analyzer.lookupEnumIn] for the analyser's own package.
func (a *analyzer) lookupEnum(n *ast.NamedTypeRef) *ast.EnumDecl {
	return a.lookupEnumIn(a.pkg.Name, n)
}

// primOf returns the primitive of the scalar t names, else t's name as
// spelled; "" when t is not a named type.
func (a *analyzer) primOf(t *ast.TypeRef) string {
	if t == nil || t.Named == nil || t.Named.Name == nil {
		return ""
	}
	if sd := a.lookupScalar(t.Named); sd != nil {
		return sd.Primitive
	}
	return t.Named.Name.String()
}

// Resolver looks up declarations by name as one package spells them: its own
// bare (`Order`), another package's qualified (`shared.Order`). A nil
// *Resolver misses every lookup.
type Resolver struct {
	proj    *Project
	current string
}

// NewResolver returns the resolver of package current in proj; a nil proj
// misses every lookup.
func NewResolver(proj *Project, current string) *Resolver {
	return &Resolver{proj: proj, current: current}
}

// PackageResolver returns the resolver of pkg in a project holding pkg alone.
func PackageResolver(pkg *Package) *Resolver {
	pkgs := map[string]*Package{pkg.Name: pkg}
	return NewResolver(&Project{Packages: pkgs, typeParams: typeParamRefs(pkgs)}, pkg.Name)
}

// Project returns the analysed project, or nil on a nil receiver.
func (r *Resolver) Project() *Project {
	if r == nil {
		return nil
	}
	return r.proj
}

// LookupType returns the type name spells (bare or `pkg.Name`), or nil.
func (r *Resolver) LookupType(name string) *ast.TypeDecl {
	d, _ := r.lookup(name, TypeDecls).(*ast.TypeDecl)
	return d
}

// LookupEnum is the enum counterpart of [Resolver.LookupType].
func (r *Resolver) LookupEnum(name string) *ast.EnumDecl {
	d, _ := r.lookup(name, EnumDecls).(*ast.EnumDecl)
	return d
}

// LookupScalar is the scalar counterpart of [Resolver.LookupType].
func (r *Resolver) LookupScalar(name string) *ast.ScalarDecl {
	d, _ := r.lookup(name, ScalarDecls).(*ast.ScalarDecl)
	return d
}

// lookup returns the declaration of the selected kinds name spells, or nil.
func (r *Resolver) lookup(name string, kinds DeclKind) ast.Decl {
	if r == nil {
		return nil
	}
	pkg, sym := r.proj.resolveName(r.current, name)
	if pkg == nil {
		return nil
	}
	return pkg.Decl(sym, kinds)
}

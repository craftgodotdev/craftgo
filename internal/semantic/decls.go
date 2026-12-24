package semantic

import (
	"fmt"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/prims"
)

// collectDecls fills the symbol tables and reports duplicate names. Types,
// enums, scalars and errors share one namespace; middlewares and events
// each have their own; services and mcp blocks share one, a primary and its
// extend blocks collected under its name.
func (a *analyzer) collectDecls(files []*ast.File) {
	seen := map[string]lexer.Position{}   // type / enum / scalar / error namespace
	seenMW := map[string]lexer.Position{} // middleware namespace
	seenEv := map[string]lexer.Position{} // event namespace, package-wide
	// A middleware name never becomes a bare Go type, so it may be a built-in spelling.
	registerIn := func(table map[string]lexer.Position, name string, pos lexer.Position, rejectBuiltin bool) bool {
		if rejectBuiltin && prims.Is(name) {
			a.diag(pos, pos, lexer.SeverityError, CodeDeclBuiltinName,
				"declaration name %q collides with a built-in type - it would shadow the built-in in the generated Go; choose a different name", name)
			return false
		}
		if prev, ok := table[name]; ok {
			d := a.diag(pos, pos, lexer.SeverityError, CodeDuplicateDecl,
				"duplicate top-level declaration %q", name)
			d.Related = related(prev, "first declared here")
			return false
		}
		table[name] = pos
		return true
	}
	for _, f := range files {
		for _, d := range f.Decls {
			if d.DeclName() == "" {
				continue // the parser reported the missing name
			}
			switch dd := d.(type) {
			case *ast.TypeDecl:
				if registerIn(seen, dd.Name, dd.Pos, true) {
					a.pkg.Types[dd.Name] = dd
				}
			case *ast.EnumDecl:
				if registerIn(seen, dd.Name, dd.Pos, true) {
					a.pkg.Enums[dd.Name] = dd
				}
			case *ast.ErrorDecl:
				if registerIn(seen, dd.Name, dd.Pos, true) {
					a.pkg.Errors[dd.Name] = dd
				}
			case *ast.ScalarDecl:
				if registerIn(seen, dd.Name, dd.Pos, true) {
					a.pkg.Scalars[dd.Name] = dd
				}
			case *ast.MiddlewareDecl:
				if registerIn(seenMW, dd.Name, dd.Pos, false) {
					a.pkg.Middlewares[dd.Name] = dd
				}
			case *ast.EventDecl:
				if a.registerMember(seenEv, dd.Name, dd.Pos, CodeEventDuplicate,
					"duplicate event %q in package %q - a listener names an event by this identifier, so it must be unique across the package") {
					a.pkg.Events[dd.Name] = dd
				}
			case *ast.ServiceDecl:
				si, ok := a.pkg.Services[dd.Name]
				if !ok {
					si = &ServiceInfo{basePath: a.opts.BasePath}
					a.pkg.Services[dd.Name] = si
				}
				if dd.Extend {
					si.Extends = append(si.Extends, dd)
				} else if si.Primary != nil {
					msg := fmt.Sprintf("duplicate primary %s %q", dd.Keyword(), dd.Name)
					if dd.MCP != si.Primary.MCP {
						msg = fmt.Sprintf("%s %q: %q is already declared with `%s` - give the two different names",
							dd.Keyword(), dd.Name, dd.Name, si.Primary.Keyword())
					}
					d := a.diag(dd.Pos, dd.Pos, lexer.SeverityError, CodeServiceDuplicate, "%s", msg)
					d.Related = related(si.Primary.Pos, "first declared here")
				} else {
					si.Primary = dd
				}
			}
		}
	}
}

// registerMember records key in table or reports it as a duplicate. format
// receives the name and its scope: the key's qualifier, else the package name.
func (a *analyzer) registerMember(table map[string]lexer.Position, key string, pos lexer.Position, code, format string) bool {
	if prev, dup := table[key]; dup {
		name, scope := key, a.pkg.Name
		if dot := strings.LastIndexByte(key, '.'); dot >= 0 {
			name, scope = key[dot+1:], key[:dot]
		}
		d := a.diag(pos, pos, lexer.SeverityError, code, format, name, scope)
		d.Related = related(prev, "first declared here")
		return false
	}
	table[key] = pos
	return true
}

// mergeServices fills each service's Methods, the primary's, then each extend
// block's; [ServiceInfo.Decorators] adds what a block gives its methods. An
// extend block written with the other keyword than its primary is reported and
// dropped.
func (a *analyzer) mergeServices() {
	for _, si := range a.pkg.Services {
		if si.Primary == nil {
			continue
		}
		si.Extends = slices.DeleteFunc(si.Extends, func(e *ast.ServiceDecl) bool {
			if e.MCP == si.Primary.MCP {
				return false
			}
			d := a.diag(e.Pos, e.Pos, lexer.SeverityError, CodeServiceExtendOrphan,
				"extend %s %q: %q is declared with `%s`", e.Keyword(), e.Name, e.Name, si.Primary.Keyword())
			d.Related = related(si.Primary.Pos, "declared here")
			return true
		})
		si.Methods = append(si.Methods, si.Primary.Methods()...)
		for _, e := range si.Extends {
			si.Methods = append(si.Methods, e.Methods()...)
		}
	}
}

// checkExtendOrphans reports every `extend` block whose service or mcp block
// has no primary declaration in this package.
func (a *analyzer) checkExtendOrphans() {
	for _, name := range a.pkg.ServiceNames() {
		si := a.pkg.Services[name]
		if si == nil || si.Primary != nil {
			continue
		}
		for _, e := range si.Extends {
			kind := e.Keyword()
			otherPkg, primary := a.primaryElsewhere(e)
			if primary == nil {
				a.diag(e.Pos, e.Pos, lexer.SeverityError, CodeServiceExtendOrphan,
					"extend %s %q has no primary declaration", kind, name)
				continue
			}
			d := a.diag(e.Pos, e.Pos, lexer.SeverityError, CodeServiceExtendOrphan,
				"extend %s %q: primary lives in package %q - extend declarations are per-package, move this block into that package or rename the %s",
				kind, name, otherPkg, kind)
			d.Related = related(primary.Pos, "primary "+kind+" declared here")
		}
	}
}

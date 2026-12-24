package semantic

import (
	"maps"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
)

// MethodNameCounts counts each method name across the services of pkgs; a member
// of an mcp block is no operation, so its name does not count.
func MethodNameCounts(pkgs ...*Package) map[string]int {
	counts := map[string]int{}
	for _, pkg := range pkgs {
		for _, svc := range pkg.httpServices() {
			for _, m := range svc.Methods {
				counts[m.Name]++
			}
		}
	}
	return counts
}

// OperationBaseName is the base of a method's component schema names
// (`<base>ReqBody`, `<base>RespBody`) and default operationId: the method
// name, prefixed with svcName when counts has it more than once.
func OperationBaseName(svcName string, m *ast.Method, counts map[string]int) string {
	if counts[m.Name] >= 2 {
		return svcName + m.Name
	}
	return m.Name
}

// OperationID returns the operationId of a method with decorators decs: an
// explicit, non-empty `@operationId("...")` override when present, otherwise base.
func OperationID(decs []*ast.Decorator, base string) string {
	if id, ok := ast.StringArg(decs, "operationId"); ok && id != "" {
		return id
	}
	return base
}

// checkProjectOperationIDUniqueness reports methods that share an
// operationId, but a `@hidden` one, which the document leaves out. Method
// names are counted project-wide because one OpenAPI document holds every
// package's services.
func (c *projectChecks) checkProjectOperationIDUniqueness() {
	counts := MethodNameCounts(slices.Collect(maps.Values(c.proj.Packages))...)
	type owner struct {
		ref string
		pkg string
		pos lexer.Position
	}
	owners := map[string][]owner{}
	pkgNames := slices.Sorted(maps.Keys(c.proj.Packages))
	for _, pkgName := range pkgNames {
		pkg := c.proj.Packages[pkgName]
		if pkg == nil {
			continue
		}
		for svcName, si := range pkg.httpServices() {
			for _, m := range si.Methods {
				if si.Hidden(m) {
					continue
				}
				id := OperationID(si.Decorators(m), OperationBaseName(svcName, m, counts))
				owners[id] = append(owners[id], owner{ref: svcName + "." + m.Name, pkg: pkgName, pos: m.Pos})
			}
		}
	}
	ids := slices.Sorted(maps.Keys(owners))
	for _, id := range ids {
		who := owners[id]
		if len(who) < 2 {
			continue
		}
		pkgs := map[string]bool{}
		for _, o := range who {
			pkgs[o.pkg] = true
		}
		refs := make([]string, len(who))
		for i, o := range who {
			refs[i] = o.ref
			if len(pkgs) > 1 {
				refs[i] = o.pkg + "." + o.ref
			}
		}
		joined := strings.Join(refs, ", ")
		msg := "operationId %q is shared by %s - give each method a distinct @operationId(...)"
		if len(pkgs) > 1 {
			msg = "operationId %q is shared across packages by %s - give each method a distinct @operationId(...)"
		}
		for _, o := range who {
			c.diag(o.pos, lexer.SeverityError, CodeDuplicateOperation, msg, id, joined)
		}
	}
}

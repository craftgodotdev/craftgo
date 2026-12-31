package golang

import (
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// wiringData is the template input for wiring.tmpl.
type wiringData struct {
	ImportDecl string
	HasRoutes  bool
	// Middlewares has one startup check per middleware a method or a member of an mcp block runs.
	Middlewares []slotCheck
	// Security has one startup check per field of the Security struct.
	Security []slotCheck
}

// slotCheck is one nil check in Register and the error naming the assignment to add.
type slotCheck struct {
	Field     string
	QuotedMsg string
}

// generateWiring writes output.wiring/wiring.go, whose Register attaches every HTTP route. It is
// written even for a design without routes, since a gen-once main.go may still call Register.
func generateWiring(proj *semantic.Project, cfg *config.Config, projectRoot string) error {
	out := outputsOf(cfg)
	data := wiringData{
		HasRoutes:   projectHasRoutes(proj),
		Middlewares: middlewareChecks(proj, assignedWhere(cfg)),
		Security:    securityChecks(securityOf(proj, cfg), assignedWhere(cfg)),
	}
	imports := newImportSet(cfg.Package, nil, goImport{}, nil)
	imports.use("context")
	if len(data.Middlewares)+len(data.Security) > 0 {
		imports.use("errors")
	}
	imports.use(serverImport)
	if data.HasRoutes {
		imports.use(out.routes.pkg)
	}
	imports.use(out.svccontext.pkg)
	data.ImportDecl = imports.decl()
	return writeGo(out.wiring.at(projectRoot, wiringFile), tmpl("wiring.tmpl"), data)
}

// assignedWhere says where a project assigns the fields of its ServiceContext.
func assignedWhere(cfg *config.Config) string {
	if cfg.Output.RuntimeDisabled() {
		return "where you build the ServiceContext"
	}
	return "in main.go"
}

// middlewareChecks returns a nil check for every middleware a method runs; the chain silently
// skips a nil middleware.
func middlewareChecks(proj *semantic.Project, where string) []slotCheck {
	type applied struct {
		decl, member, ctor string
	}
	seen := map[string]applied{}
	for _, pkgName := range proj.PackageNames() {
		pkg := proj.Packages[pkgName]
		if pkg == nil {
			continue
		}
		for _, svcName := range pkg.ServiceNames() {
			svc := pkg.Services[svcName]
			if svc == nil {
				continue
			}
			for _, m := range svc.Methods {
				for _, n := range middlewareNames(svc, m) {
					if _, ok := seen[n]; !ok {
						seen[n] = applied{
							decl:   "middleware " + n,
							member: svcName + "." + m.Name,
							ctor:   "svc." + n + " = middleware.New" + n + "Middleware(/* args */)",
						}
					}
				}
			}
		}
	}
	var checks []slotCheck
	for _, n := range slices.Sorted(maps.Keys(seen)) {
		a := seen[n]
		checks = append(checks, slotCheck{
			Field: "svcCtx." + n,
			QuotedMsg: strconv.Quote(fmt.Sprintf(
				"wiring: the design declares `%s` and %s runs it, but svcCtx.%s is nil - assign `%s` %s",
				a.decl, a.member, n, a.ctor, where)),
		})
	}
	return checks
}

// securityChecks returns a nil check for every field of the Security struct of sec.
func securityChecks(sec projectSecurity, where string) []slotCheck {
	check := func(use guardUse, field, ctor string) slotCheck {
		slot := securitySlot("svcCtx", field)
		return slotCheck{
			Field: slot,
			QuotedMsg: strconv.Quote(fmt.Sprintf(
				"wiring: %s has `%s`, but %s is nil - assign `%s = security.%s(/* args */)` %s",
				use.Method, use.Decorator, slot, securitySlot("svc", field), ctor, where)),
		}
	}
	var checks []slotCheck
	for _, sc := range sec.Schemes {
		checks = append(checks, check(sc.Use, sc.Field, "New"+sc.Field+"Security"))
	}
	if sec.Roles != nil {
		checks = append(checks, check(*sec.Roles, rolesField, "NewRoles"))
	}
	return checks
}

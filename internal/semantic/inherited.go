package semantic

import (
	"github.com/craftgodotdev/craftgo/internal/ast"
)

// chainIgnores maps each decorator a method inherits as a chain to the
// method decorator that drops the inherited part.
var chainIgnores = map[string]string{
	"middlewares": "ignoreMiddleware",
	"security":    "ignoreSecurity",
	"tags":        "ignoreTags",
}

// ExtendAllows reports whether decorator name may sit on an `extend` block
// whose members are at level member: @group, or a decorator every member of
// the block inherits, which excludes one naming a single operation.
func ExtendAllows(name string, member Level) bool {
	spec, ok := DecoratorSpec(name)
	return ok && !namesOneOperation(name, member) && (name == "group" || spec.Levels&member != 0)
}

// namesOneOperation reports whether decorator name tells a member at level
// member from the others, so no two may share it: a method's `@operationId`,
// the `@doc` and `@summary` an AI picks a tool by.
func namesOneOperation(name string, member Level) bool {
	if member == LvlTool {
		return name == "doc" || name == "summary"
	}
	return name == "operationId"
}

// inheritedFrom returns the decorators each member of extend block e
// inherits: every one [ExtendAllows] but @group.
func inheritedFrom(e *ast.ServiceDecl) []*ast.Decorator {
	_, member := blockLevels(e)
	var out []*ast.Decorator
	for _, d := range e.Decorators {
		if d.Name != "group" && ExtendAllows(d.Name, member) {
			out = append(out, d)
		}
	}
	return out
}

// Decorators returns the decorators that apply to m, a method of svc: those
// its extend block gives every method it declares, then m's own. The
// @middlewares, @security and @tags chains combine through
// [ServiceInfo.InheritedDecorators].
func (svc *ServiceInfo) Decorators(m *ast.Method) []*ast.Decorator {
	return blockMethodDecorators(svc.blockOf(m), m)
}

// Hidden reports whether @hidden leaves m, a method of svc, out of the
// OpenAPI document, or a tool out of the list of its mcp block.
func (svc *ServiceInfo) Hidden(m *ast.Method) bool { return svc.covers("hidden", m) }

// ClosedWorld reports whether @closedWorld says m, a tool of svc, reaches
// nothing outside the application.
func (svc *ServiceInfo) ClosedWorld(m *ast.Method) bool { return svc.covers("closedWorld", m) }

// covers reports whether m, a method of svc, its extend block or the primary
// service carries decorator name.
func (svc *ServiceInfo) covers(name string, m *ast.Method) bool {
	return ast.HasDecorator(svc.Decorators(m), name) ||
		svc.Primary != nil && ast.HasDecorator(svc.Primary.Decorators, name)
}

// blockMethodDecorators is [ServiceInfo.Decorators] for m, a method of block
// b (nil for none).
func blockMethodDecorators(b *ast.ServiceDecl, m *ast.Method) []*ast.Decorator {
	inherited := blockInherited(b)
	if len(inherited) == 0 {
		return m.Decorators
	}
	return append(inherited, m.Decorators...)
}

// blockInherited returns what block b gives each method it declares: nothing
// for a primary service or none, [inheritedFrom] for an extend block.
func blockInherited(b *ast.ServiceDecl) []*ast.Decorator {
	if b == nil || !b.Extend {
		return nil
	}
	return inheritedFrom(b)
}

// InheritedDecorators returns the @middlewares, @security or @tags
// decorators, as name says, that apply to m, outermost first: service holds
// the primary service's, member those of m's extend block, then m's own. The
// method's own @ignoreMiddleware, @ignoreSecurity or @ignoreTags drops the
// inherited ones and its extend block's drops the primary service's; either
// sets ignored.
func (svc *ServiceInfo) InheritedDecorators(m *ast.Method, name string) (service, member []*ast.Decorator, ignored bool) {
	inherited := blockInherited(svc.blockOf(m))
	ownIgnored := ast.HasDecorator(m.Decorators, chainIgnores[name])
	ignored = ownIgnored || ast.HasDecorator(inherited, chainIgnores[name])
	if !ignored && svc.Primary != nil {
		service = decoratorsNamed(svc.Primary.Decorators, name)
	}
	if !ownIgnored {
		member = decoratorsNamed(inherited, name)
	}
	return service, append(member, decoratorsNamed(m.Decorators, name)...), ignored
}

// decoratorsNamed returns the decorators of ds called name, in order.
func decoratorsNamed(ds []*ast.Decorator, name string) []*ast.Decorator {
	var out []*ast.Decorator
	for _, d := range ds {
		if d != nil && d.Name == name {
			out = append(out, d)
		}
	}
	return out
}

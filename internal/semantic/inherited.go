package semantic

import (
	"github.com/craftgodotdev/craftgo/internal/ast"
)

// chainIgnores maps each decorator a method inherits as a chain to the
// method decorator that drops the inherited part.
var chainIgnores = map[string]string{
	"middlewares": "ignoreMiddleware",
	"security":    "ignoreSecurity",
	"roles":       "ignoreSecurity",
	"tags":        "ignoreTags",
}

// eachPlaceWrites reports whether an extend block and a method of it may each
// write decorator name: one of a chain, to which each adds its own, or one that
// drops a chain, the block's dropping the primary service's part and the
// method's the block's too.
func eachPlaceWrites(name string) bool {
	for chained, ignore := range chainIgnores {
		if name == chained || name == ignore {
			return true
		}
	}
	return false
}

// ExtendAllows reports whether decorator name may sit on an `extend` block
// whose members are at the levels of member: @group, or a decorator the members
// at one of them inherit, which excludes one naming a single operation.
func ExtendAllows(name string, member Level) bool {
	spec, ok := DecoratorSpec(name)
	return ok && !namesOneOperation(name, member) && (name == "group" || spec.Levels&member != 0)
}

// namesOneOperation reports whether decorator name tells a member at one of the
// levels of member from the others, so no two may share it: a method's
// `@operationId`, the `@doc` and `@summary` a member of an mcp block is picked by.
func namesOneOperation(name string, member Level) bool {
	if member&LvlMCPMember != 0 {
		return name == "doc" || name == "summary"
	}
	return name == "operationId"
}

// inheritedFrom returns the decorators m, a member of extend block e, inherits:
// every one [ExtendAllows] over members of its level but @group.
func inheritedFrom(e *ast.ServiceDecl, m *ast.Method) []*ast.Decorator {
	var out []*ast.Decorator
	for _, d := range e.Decorators {
		if d.Name != "group" && ExtendAllows(d.Name, MemberLevel(m)) {
			out = append(out, d)
		}
	}
	return out
}

// Decorators returns the decorators that apply to m, a method of svc: those
// its extend block gives every method it declares, then m's own. The
// @middlewares, @security, @roles and @tags chains combine through
// [ServiceInfo.InheritedDecorators].
func (svc *ServiceInfo) Decorators(m *ast.Method) []*ast.Decorator {
	return BlockMethodDecorators(svc.blockOf(m), m)
}

// Hidden reports whether @hidden leaves m, a method of svc, out of the
// OpenAPI document, or a member of an mcp block out of the list of its kind.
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

// BlockMethodDecorators is [ServiceInfo.Decorators] for m, a method of block
// b (nil for none).
func BlockMethodDecorators(b *ast.ServiceDecl, m *ast.Method) []*ast.Decorator {
	inherited := blockInherited(b, m)
	if len(inherited) == 0 {
		return m.Decorators
	}
	return append(inherited, m.Decorators...)
}

// blockInherited returns what block b gives m, a method it declares: nothing
// for a primary service or none, [inheritedFrom] for an extend block.
func blockInherited(b *ast.ServiceDecl, m *ast.Method) []*ast.Decorator {
	if b == nil || !b.Extend {
		return nil
	}
	return inheritedFrom(b, m)
}

// InheritedDecorators returns the @middlewares, @security, @roles or @tags
// decorators, as name says, that apply to m, outermost first: service holds
// the primary service's, member those of m's extend block, then m's own. The
// method's own @ignoreMiddleware, @ignoreSecurity or @ignoreTags drops the
// inherited ones and its extend block's drops the primary service's; either
// sets ignored.
func (svc *ServiceInfo) InheritedDecorators(m *ast.Method, name string) (service, member []*ast.Decorator, ignored bool) {
	places, ignored := svc.chain(m, name)
	return places[0], append(places[1], places[2]...), ignored
}

// chain is [ServiceInfo.InheritedDecorators] with the decorators of each place
// apart: the primary service's, those of m's extend block, m's own.
func (svc *ServiceInfo) chain(m *ast.Method, name string) (places [3][]*ast.Decorator, ignored bool) {
	inherited := blockInherited(svc.blockOf(m), m)
	ownIgnored := ast.HasDecorator(m.Decorators, chainIgnores[name])
	ignored = ownIgnored || ast.HasDecorator(inherited, chainIgnores[name])
	if !ignored && svc.Primary != nil {
		places[0] = DecoratorsNamed(svc.Primary.Decorators, name)
	}
	if !ownIgnored {
		places[1] = DecoratorsNamed(inherited, name)
	}
	places[2] = DecoratorsNamed(m.Decorators, name)
	return places, ignored
}

// DecoratorsNamed returns the decorators of ds called name, in order.
func DecoratorsNamed(ds []*ast.Decorator, name string) []*ast.Decorator {
	var out []*ast.Decorator
	for _, d := range ds {
		if d != nil && d.Name == name {
			out = append(out, d)
		}
	}
	return out
}

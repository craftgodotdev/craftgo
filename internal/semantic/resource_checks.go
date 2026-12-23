package semantic

import (
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// clientSchemes are the URI schemes that mean something of their own to a client:
// a page of the web, a file on a disk.
var clientSchemes = []string{"http", "https", "file"}

// checkResourceURIs rejects mcp block si, called block, or its resources when the
// URIs its name and their paths make are not theirs alone; see
// [route.ResourceURI].
func (a *analyzer) checkResourceURIs(block string, si *ServiceInfo) {
	resources := slices.DeleteFunc(slices.Clone(si.Methods), func(m *ast.Method) bool {
		return m.Verb != ast.VerbResource || m.Name == ""
	})
	if len(resources) == 0 {
		return
	}
	a.checkResourceScheme(block, si.Primary, resources[0])
	a.checkResourcePaths(block, si, resources)
}

// checkResourceScheme rejects the primary declaration of block, whose first
// resource is first, when its name makes a URI scheme of [clientSchemes] or none.
func (a *analyzer) checkResourceScheme(block string, primary *ast.ServiceDecl, first *ast.Method) {
	scheme, _, _ := strings.Cut(route.ResourceURI(primary, first), ":")
	var why string
	switch {
	case slices.Contains(clientSchemes, scheme):
		why = "a client takes such a URI for a page of the web or a file on a disk"
	case scheme == "" || scheme[0] < 'a':
		why = "a scheme starts with a letter"
	default:
		return
	}
	d := a.diag(primary.Pos, primary.Pos, lexer.SeverityError, CodeResourceScheme,
		"mcp %s has resources, and its name gives their URIs the scheme %q, but %s - rename the block", block, scheme, why)
	d.Related = related(first.Pos, "the first of its resources")
}

// checkResourcePaths rejects each of resources, those of mcp block si, called
// block, with the root path, or with one that some URI matches beside that of an
// earlier one while neither is more specific. Two that have the paths of their
// names are left to the rules on names when those refuse the pair: for one name to
// a client, or for one file.
func (a *analyzer) checkResourcePaths(block string, si *ServiceInfo, resources []*ast.Method) {
	for i, m := range resources {
		path := route.ResourcePath(m)
		if path == "/" {
			// A name that makes no path is no exported one, which the name-case rule refuses.
			if m.Path != nil {
				a.diag(m.Path.Pos, m.Path.Pos, lexer.SeverityError, CodeResourcePath,
					"resource %s.%s has the path /, but its URI would be %s, which names nothing - give it a path with a name in it, or leave the path out",
					block, m.Name, route.ResourceURI(si.Primary, m))
			}
			continue
		}
		for _, prev := range resources[:i] {
			named := m.Path == nil && prev.Path == nil &&
				(idents.ToolName(prev.Name) == idents.ToolName(m.Name) || a.memberFile(block, si, prev) == a.memberFile(block, si, m))
			if named || !route.PatternsConflict(path, route.ResourcePath(prev)) {
				continue
			}
			d := a.diag(resourcePathPos(m), resourcePathPos(m), lexer.SeverityError, CodeResourcePath,
				"resource %s.%s has the path %s, and %[1]s.%[4]s %[5]s: a URI can match both and neither is more specific, so a read could mean either - give one a literal segment of its own",
				block, m.Name, path, prev.Name, route.ResourcePath(prev))
			d.Related = related(resourcePathPos(prev), "the other path")
			break
		}
	}
}

// resourcePathPos returns where the path of resource m is told: at the path, or
// at m when it has the one of its name.
func resourcePathPos(m *ast.Method) lexer.Position {
	if m.Path == nil {
		return m.Pos
	}
	return m.Path.Pos
}

// checkResource rejects resource m of mcp block si, called block, with a path no
// URI can match or with a variable the block's route has too, a request that does
// not hold the variables of that path and no more, or a response that is no JSON
// message.
func (a *analyzer) checkResource(block string, si *ServiceInfo, m *ast.Method) {
	name := block + "." + m.Name
	a.checkMethodPathSegments(block, m)
	a.checkDuplicatePathVars(&ServiceInfo{}, block, m)
	a.checkRouteVariables(name, si, m)
	if a.checkResourceRequest(name, m) {
		a.checkMethodPathParams(block, m, nil, route.ResourcePath(m))
	}
	a.checkAutoPathField(m)
	ref := responseRef(m)
	if ref == nil {
		a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeResourceResponse,
			"resource %s has no response, but a client reads a resource for what it holds - respond with a type, or with a scalar over string for a text", name)
	}
	a.checkMemberMessage(name, "response", m, ref, CodeResourceResponse)
}

// checkRouteVariables rejects each variable of the path of resource m, called name
// in a diagnostic, that the route of its mcp block si has too: a middleware on the
// route that checks what the client may read would check another value than the
// resource reads.
func (a *analyzer) checkRouteVariables(name string, si *ServiceInfo, m *ast.Method) {
	if m.Path == nil {
		return
	}
	served := si.registeredRoute(m)
	for _, seg := range m.Path.Segments {
		if seg.Param && slices.Contains(route.Vars(served), seg.Literal) {
			a.diag(seg.Pos, seg.Pos, lexer.SeverityError, CodeResourcePath,
				"resource %s has {%s} in its path, and so has the route %s of its block: the middlewares of the block would read the value in the route, and the resource the one in its URI - rename one",
				name, seg.Literal, served)
		}
	}
}

// checkResourceRequest rejects each field of the request of resource m, called
// name in a diagnostic, that holds no variable of its path or one an earlier
// field holds, and reports whether there is none. Two fields a type binds to one
// variable itself are reported there.
func (a *analyzer) checkResourceRequest(name string, m *ast.Method) bool {
	path := route.ResourcePath(m)
	vars := methodRoutePathVars(m, nil)
	_, fields, _ := a.instanceFields(m.Request)
	first := map[string]*ast.Field{}
	ok := true
	refuse := func(format string, args ...any) {
		ok = false
		a.diag(m.Request.Pos, m.Request.Pos, lexer.SeverityError, CodeResourceRequest, format, args...)
	}
	for _, ff := range fields {
		f := ff.Field
		kind, auto := wire.RequestFieldBinding(f, vars, false)
		if kind == wire.BindSensitive {
			continue
		}
		variable := wire.WireName(f, wire.BindPath)
		prev, held := first[variable]
		switch {
		case kind != wire.BindPath && !auto:
			refuse("field %s.%s of resource %s binds @%s, but a resource is read by its URI alone - drop the binding and have {%[2]s} in the path, or give the resource a type without it",
				m.Request, f.Name, name, kind)
		case !vars[variable]:
			refuse("field %s.%s of resource %s is no variable of its path %s, but a resource is read by its URI alone - have {%s} in the path, or give the resource a type without it",
				m.Request, f.Name, name, path, variable)
		case !held:
			first[variable] = f
		case !fieldBindsParam(prev) || !fieldBindsParam(f):
			refuse("fields %s.%s and %[1]s.%[3]s of resource %[4]s both hold {%[5]s} of its path - keep one", m.Request, prev.Name, f.Name, name, variable)
		}
	}
	return ok
}

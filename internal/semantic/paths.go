package semantic

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// defaultHealthPaths are the health routes pkg/server registers by default.
var defaultHealthPaths = []string{"/healthz", "/readyz"}

// checkPathResolution checks each @prefix, each route against net/http's
// ServeMux and the health paths, and each method's path against its request
// fields.
func (a *analyzer) checkPathResolution() {
	healths := a.opts.HealthPaths
	if len(healths) == 0 {
		healths = defaultHealthPaths
	}
	healthSet := map[string]bool{}
	for _, h := range healths {
		healthSet[h] = true
	}
	for _, svcName := range slices.Sorted(maps.Keys(a.pkg.Services)) {
		si := a.pkg.Services[svcName]
		a.checkPrefixPattern(si)
		for _, r := range si.routes() {
			if healthSet[r.path] {
				a.diag(r.pos, r.pos, lexer.SeverityError, CodePathHealthConflict,
					"%s resolves to %s, which is a reserved health path", r.subject(), r.path)
			}
			a.checkRouteEnd(r)
		}
		if si.MCP() {
			continue
		}
		for _, m := range si.Methods {
			a.checkMethodPathSegments(svcName, m)
			a.checkDuplicatePathVars(si, svcName, m)
			a.checkMethodPathParams(svcName, m, si.Decorators(m), si.registeredRoute(m))
		}
	}
}

// checkPrefixPattern rejects a segment of si's @prefix that net/http's
// ServeMux refuses, and a path variable it repeats or, of a service, the
// basePath has.
func (a *analyzer) checkPrefixPattern(si *ServiceInfo) {
	if si.Primary == nil {
		return
	}
	d := ast.FindDecorator(si.Primary.Decorators, "prefix")
	prefix := route.ServicePrefix(si.Primary)
	if d == nil || prefix == "" {
		return
	}
	boundBy := map[string]string{}
	if !si.MCP() {
		boundBy = wildcardOrigins(si.basePath, "the basePath")
	}
	for _, seg := range route.Segments(prefix) {
		if why := route.SegmentProblem(seg); why != "" {
			a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeRoutePattern,
				"@prefix %q: net/http's ServeMux refuses the segment %q - %s", prefix, seg, why)
			continue
		}
		name, ok := route.WildcardName(seg)
		if !ok {
			continue
		}
		if where, dup := boundBy[name]; dup {
			a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDuplicatePathVar,
				"@prefix %q repeats the path variable {%s}, already bound by %s: net/http's ServeMux panics on a duplicate wildcard at registration. Rename one.",
				prefix, name, where)
			continue
		}
		boundBy[name] = "an earlier segment of the @prefix"
	}
}

// checkRouteEnd rejects a `{name...}` or `{$}` wildcard before the last
// segment of r; a segment net/http refuses outright is reported where it is
// written.
func (a *analyzer) checkRouteEnd(r servedRoute) {
	segs := route.Segments(r.path)
	for _, seg := range segs[:max(len(segs)-1, 0)] {
		if route.EndsRoute(seg) && route.SegmentProblem(seg) == "" {
			a.diag(r.pos, r.pos, lexer.SeverityError, CodeRoutePattern,
				"%s resolves to %s, where %s is not the last segment: net/http's ServeMux takes `{name...}` and `{$}` only at the end of a route, so registering it panics",
				r.subject(), r.path, seg)
		}
	}
}

// checkMethodPathSegments rejects a literal segment of m's own path that
// net/http's ServeMux refuses, `.` or `..`, where it is written.
func (a *analyzer) checkMethodPathSegments(svcName string, m *ast.Method) {
	if m.Path == nil {
		return
	}
	for _, seg := range m.Path.Segments {
		if seg.Param {
			continue
		}
		if why := route.SegmentProblem(seg.Literal); why != "" {
			a.diag(seg.Pos, seg.Pos, lexer.SeverityError, CodeRoutePattern,
				"%s %s.%s: net/http's ServeMux refuses the segment %q - %s", m.Noun(), svcName, m.Name, seg.Literal, why)
		}
	}
}

// wildcardOrigins maps each path variable of path, a route or part of one,
// to where.
func wildcardOrigins(path, where string) map[string]string {
	out := map[string]string{}
	for _, seg := range route.Segments(path) {
		if name, ok := route.WildcardName(seg); ok {
			out[name] = where
		}
	}
	return out
}

// checkProjectPathCollision reports route pairs that net/http's ServeMux
// refuses to register together: one verb with the same route shape, or
// overlapping shapes with neither more specific. A same-shape pair within
// one service is left to [analyzer.checkServiceMethods]. A pair with an mcp
// block is reported at the block.
func (c *projectChecks) checkProjectPathCollision() {
	type routeEntry struct {
		servedRoute
		shape        string // of path
		pkg, service string
	}
	var methods, blocks []routeEntry
	for _, pkgName := range slices.Sorted(maps.Keys(c.proj.Packages)) {
		pkg := c.proj.Packages[pkgName]
		if pkg == nil {
			continue
		}
		for _, svcName := range slices.Sorted(maps.Keys(pkg.Services)) {
			si := pkg.Services[svcName]
			if si == nil {
				continue
			}
			for _, r := range si.routes() {
				e := routeEntry{servedRoute: r, shape: route.Shape(r.path), pkg: pkgName, service: svcName}
				if r.mcp {
					blocks = append(blocks, e)
				} else {
					methods = append(methods, e)
				}
			}
		}
	}
	// A route is reported against the first one of its shape and against each
	// one it overlaps; the blocks stand last, so a pair with one is reported
	// there.
	entries := slices.Concat(methods, blocks)
	for i, e := range entries {
		bound := false
		for _, prev := range entries[:i] {
			if e.verb != prev.verb {
				continue
			}
			path, shape := prev.path, prev.shape
			if e.mcp { // between services a root route compares as it is written
				path, shape = prev.pattern, route.Shape(prev.pattern)
			}
			switch {
			case e.shape == shape && !bound:
				bound = true
				if prev.pkg == e.pkg && prev.service == e.service {
					continue
				}
				d := c.diag(e.pos, lexer.SeverityError, CodePathCollision,
					"%s resolves to %s %s, which already binds %s%s",
					e.subject(), e.verb, e.path, prev.name, packageNote(prev.pkg, e.pkg))
				d.Related = related(prev.pos, "first declared here")
			case e.shape != shape && route.PatternsConflict(e.path, path):
				d := c.diag(e.pos, lexer.SeverityError, CodePathCollision,
					"%s resolves to %s %s, which overlaps %s %s of %s%s: both match the same paths and neither is more specific, so net/http rejects the pair at startup; give one route a distinct literal segment or move the variable to @query",
					e.subject(), e.verb, e.path, prev.verb, prev.path, prev.name, packageNote(prev.pkg, e.pkg))
				d.Related = related(prev.pos, "overlaps this route")
			}
		}
	}
}

// packageNote renders " (package X)" when the other declaration lives in a
// package other than own.
func packageNote(other, own string) string {
	if other == own {
		return ""
	}
	return " (package " + other + ")"
}

// checkBasePathPattern rejects, once each, a segment of the basePath that
// net/http's ServeMux refuses and a path variable it repeats.
func (c *projectChecks) checkBasePathPattern() {
	refused, repeated, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, seg := range route.Segments(c.basePath) {
		if why := route.SegmentProblem(seg); why != "" {
			if !refused[seg] {
				c.diag(c.manifest, lexer.SeverityError, CodeRoutePattern,
					"openapi.basePath %q: net/http's ServeMux refuses the segment %q - %s", c.basePath, seg, why)
			}
			refused[seg] = true
			continue
		}
		name, ok := route.WildcardName(seg)
		if !ok {
			continue
		}
		if seen[name] && !repeated[name] {
			repeated[name] = true
			c.diag(c.manifest, lexer.SeverityError, CodeDuplicatePathVar,
				"openapi.basePath %q repeats the path variable {%s}: net/http's ServeMux panics on a duplicate wildcard at registration. Rename one.",
				c.basePath, name)
		}
		seen[name] = true
	}
}

// checkBasePathFormat warns when a non-empty basePath lacks the leading
// `/`, ends with `/` or contains `//`.
func (c *projectChecks) checkBasePathFormat() {
	bp := c.basePath
	if bp == "" {
		return
	}
	bad := ""
	switch {
	case !strings.HasPrefix(bp, "/"):
		bad = "must start with `/`"
	case len(bp) > 1 && strings.HasSuffix(bp, "/"):
		bad = "must not end with `/`"
	case strings.Contains(bp, "//"):
		bad = "must not contain `//`"
	}
	if bad == "" {
		return
	}
	c.diag(c.manifest, lexer.SeverityWarning, CodePathBaseFormat,
		"openapi.basePath %q is malformed: %s - codegen will normalise but please fix the manifest",
		bp, bad)
}

// registeredRoute returns the route m, a method of the service, registers:
// the basePath, the service's @prefix, then m's path; or, of a member of an mcp
// block, the one route of the block.
func (si *ServiceInfo) registeredRoute(m *ast.Method) string {
	if si.MCP() {
		return route.ResolveMCP(si.Primary)
	}
	return route.Resolve(si.basePath, si.Primary, m)
}

// servedRoute is the route of one method, or the one an mcp block has for all
// its members.
type servedRoute struct {
	verb string
	path string // from [ServiceInfo.registeredRoute]
	// pattern is what the ServeMux gets for path; the two differ for a
	// service's root route, see [route.ServePath].
	pattern string
	pos     lexer.Position
	name    string // `Orders.List`, or `mcp Shop`
	mcp     bool
}

// subject opens a diagnostic about r.
func (r servedRoute) subject() string {
	if r.mcp {
		return r.name
	}
	return "method " + r.name
}

// routes returns the routes si registers; none for an mcp block without members.
func (si *ServiceInfo) routes() []servedRoute {
	if si.MCP() && len(si.Methods) > 0 {
		path := si.registeredRoute(si.Methods[0])
		return []servedRoute{{
			verb: http.MethodPost, path: path, pattern: path,
			pos: si.Primary.Pos, name: "mcp " + si.Primary.Name, mcp: true,
		}}
	}
	var out []servedRoute
	for _, m := range si.Methods {
		out = append(out, servedRoute{
			verb: strings.ToUpper(m.Verb), path: si.registeredRoute(m),
			pattern: route.ServePath(si.basePath, si.Primary, m),
			pos:     m.Pos, name: si.Primary.Name + "." + m.Name,
		})
	}
	return out
}

// checkMethodPathParams reports a `{name}` in rt that no request field
// binds, by `@path` or by its name, and an explicit `@path` field with no
// segment in rt; decs are the decorators that apply to m. A raw request
// reads its path values itself. Each variable is reported once, spelled as
// rt writes it.
func (a *analyzer) checkMethodPathParams(svcName string, m *ast.Method, decs []*ast.Decorator, rt string) {
	pathParams, written := routeVariables(rt)
	if m.Request == nil {
		rawReq, _ := wire.RawSides(decs)
		if len(pathParams) > 0 && !rawReq {
			segs := make([]string, len(pathParams))
			for i, p := range pathParams {
				segs[i] = written[p]
			}
			a.diag(m.Pos, m.Pos, lexer.SeverityError, CodePathParamMissing,
				"%s %s.%s: path declares %s but no request struct - path values won't reach logic. Declare a request struct with a `<name> string @path` (or matching field name) to bind.",
				m.Noun(), svcName, m.Name, strings.Join(segs, ", "))
		}
		return
	}
	if len(pathParams) == 0 && m.Request.Name == nil {
		return
	}
	reqFields := a.requestPathFields(m, pathParams)
	if reqFields == nil {
		return // an unresolved request type is reported by the reference checks
	}
	// A `@path("name...")` binds no variable; its report names the one it misses.
	reported := map[string]bool{}
	for _, name := range reqFields.explicit {
		if slices.Contains(pathParams, name) {
			continue
		}
		hint := ""
		if trimmed := strings.TrimSuffix(name, "..."); trimmed != name && written[trimmed] != "" {
			reported[trimmed] = true
			hint = fmt.Sprintf(" - the variable %s is named %q", written[trimmed], trimmed)
		}
		a.diag(m.Pos, m.Pos, lexer.SeverityError, CodePathParamOrphan,
			"method %s.%s: field %q has @path binding but route %s has no {%s} segment%s",
			svcName, m.Name, name, rt, name, hint)
	}
	for _, p := range pathParams {
		if !reqFields.has(p) && !reported[p] {
			a.diag(m.Pos, m.Pos, lexer.SeverityError, CodePathParamMissing,
				"%s %s.%s: path segment %s has no matching field in request type",
				m.Noun(), svcName, m.Name, written[p])
		}
	}
}

// routeVariables returns the names of rt's variables in route order, each
// once, and the segment that first writes each one: `{id}`, `{rest...}`.
func routeVariables(rt string) (names []string, written map[string]string) {
	written = map[string]string{}
	for _, seg := range route.Segments(rt) {
		if name, ok := route.WildcardName(seg); ok && written[name] == "" {
			written[name] = seg
			names = append(names, name)
		}
	}
	return names, written
}

// pathParamSet is the segment names a request binds; explicit holds those
// bound by `@path`.
type pathParamSet struct {
	all      map[string]bool
	explicit []string
}

// has reports whether the name is bindable.
func (s *pathParamSet) has(name string) bool {
	if s == nil {
		return false
	}
	return s.all[name]
}

// requestPathFields collects the segment names m's request fields bind,
// mixin fields included; nil when the request type does not resolve.
func (a *analyzer) requestPathFields(m *ast.Method, pathParams []string) *pathParamSet {
	_, fields, ok := a.instanceFields(m.Request)
	if !ok {
		return nil
	}
	paramSet := map[string]bool{}
	for _, p := range pathParams {
		paramSet[p] = true
	}
	bodyVerb := wire.IsBodyVerb(m.Verb)
	out := &pathParamSet{all: map[string]bool{}}
	for _, ff := range fields {
		b, auto := wire.RequestFieldBinding(ff.Field, paramSet, bodyVerb)
		if b != wire.BindPath {
			continue
		}
		name := wire.WireName(ff.Field, wire.BindPath)
		out.all[name] = true
		if !auto {
			out.explicit = append(out.explicit, name)
		}
	}
	return out
}

// checkDuplicatePathVars rejects a path variable m's path repeats, or one
// the basePath or the service @prefix, which its registered route starts
// with, already has; si is m's service.
func (a *analyzer) checkDuplicatePathVars(si *ServiceInfo, svcName string, m *ast.Method) {
	if m.Path == nil {
		return
	}
	boundBy := wildcardOrigins(si.basePath, "the basePath")
	for name := range wildcardOrigins(route.ServicePrefix(si.Primary), "the service @prefix") {
		if _, dup := boundBy[name]; !dup {
			boundBy[name] = "the service @prefix"
		}
	}
	seen := map[string]bool{}
	for _, seg := range m.Path.Segments {
		if !seg.Param {
			continue
		}
		if where, dup := boundBy[seg.Literal]; dup {
			a.diag(seg.Pos, seg.Pos, lexer.SeverityError, CodeDuplicatePathVar,
				"%s.%s route repeats the path variable {%s} already bound by %s: the registered route is basePath + @prefix + method path, so net/http's ServeMux panics on the duplicate wildcard at registration. Drop {%s} from the method path.",
				svcName, m.Name, seg.Literal, where, seg.Literal)
			return
		}
		if seen[seg.Literal] {
			a.diag(seg.Pos, seg.Pos, lexer.SeverityError, CodeDuplicatePathVar,
				"%s.%s route repeats the path variable {%s}: net/http's ServeMux panics on a duplicate wildcard at registration. Rename one segment.",
				svcName, m.Name, seg.Literal)
			return
		}
		seen[seg.Literal] = true
	}
}

// methodRoutePathVars returns the path variables of m's registered route,
// the basePath's and @prefix's included; services is the package's service
// table. A member of an mcp block has those of its own path, which only a
// resource has: middlewares alone read the variables of the block's route, and an
// argument of such a name stays one.
func methodRoutePathVars(m *ast.Method, services map[string]*ServiceInfo) map[string]bool {
	vars := map[string]bool{}
	if m == nil {
		return vars
	}
	owner := &ServiceInfo{}
	for _, si := range services {
		if si != nil && !si.MCP() && slices.Contains(si.Methods, m) {
			owner = si
		}
	}
	for _, name := range route.Vars(owner.registeredRoute(m)) {
		vars[name] = true
	}
	return vars
}

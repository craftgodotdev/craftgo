package golang

import (
	"iter"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// servicePackage lower-cases a service name ("UserService" -> "userservice").
func servicePackage(svcName string) string { return strings.ToLower(svcName) }

// goImportFromRel turns a project-relative directory ("./internal/handler") into its import
// path under modulePath.
func goImportFromRel(modulePath, rel string) string {
	if rel = relDir(rel); rel != "" {
		return modulePath + "/" + rel
	}
	return modulePath
}

// relDir spells a project-relative directory ("./internal/config/") as forward-slash segments
// ("internal/config"), "" for the project root.
func relDir(rel string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
}

// displayDir renders a project-relative directory for generated paths and comments; the root is ".".
func displayDir(rel string) string {
	if d := relDir(rel); d != "" {
		return d
	}
	return "."
}

// fileDirRel returns the forward-slash directory of a project-relative file path, "" for a root file.
func fileDirRel(filePath string) string {
	filePath = strings.ReplaceAll(filePath, "\\", "/")
	dir := path.Dir(filePath)
	if dir == "." {
		return ""
	}
	return dir
}

// outputDir is a directory the Go target writes into, relative to the project root as the manifest
// spells it, and the import path of the package it holds.
type outputDir struct {
	rel, pkg string
}

// at is d under projectRoot, joined with elem.
func (d outputDir) at(projectRoot string, elem ...string) string {
	return filepath.Join(append([]string{projectRoot, d.rel}, elem...)...)
}

// sub is the directory seg, in forward slashes, under d.
func (d outputDir) sub(seg string) outputDir {
	return outputDir{rel: path.Join(d.rel, seg), pkg: d.pkg + "/" + seg}
}

// outputs are the Go target's output keys; svccontext is the directory of output.svccontext's file.
// security is zero without security.enforce, as nothing is written there then and another key may
// name the directory.
type outputs struct {
	types, transport, routes, service, grpc, wiring, svccontext, config, middleware, security outputDir
}

// outputsOf reads cfg's output keys.
func outputsOf(cfg *config.Config) outputs {
	dir := func(rel string) outputDir { return outputDir{rel: rel, pkg: goImportFromRel(cfg.Package, rel)} }
	out := outputs{
		types:      dir(cfg.Output.Types),
		transport:  dir(cfg.Output.Transport),
		routes:     dir(cfg.Output.Routes),
		service:    dir(cfg.Output.Service),
		grpc:       dir(cfg.Output.GRPC),
		wiring:     dir(cfg.Output.Wiring),
		svccontext: dir(fileDirRel(cfg.Output.Svccontext)),
		config:     dir(cfg.Output.Config),
		middleware: dir(cfg.Output.Middleware),
	}
	if cfg.Security.Enforce {
		out.security = dir(cfg.Output.Security)
	}
	return out
}

// outputKey is one output key of the Go target.
type outputKey struct {
	dir outputDir
	// regenerated reports a directory whose files every run rewrites, which the sweep covers.
	regenerated bool
	// application reports a directory a contracts project writes nothing into.
	application bool
	// files names the only files the target writes in dir, which the sweep then takes alone;
	// without them it walks dir's whole tree.
	files []string
}

// The files the Go target writes in output.wiring and beside output.svccontext's file.
const (
	wiringFile      = "wiring.go"
	wiringGRPCFile  = "grpc.go"
	middlewaresFile = "middlewares.go"
)

// keys lists o's output keys.
func (o outputs) keys() []outputKey {
	return []outputKey{
		{dir: o.types, regenerated: true},
		{dir: o.transport, regenerated: true, application: true},
		{dir: o.routes, regenerated: true, application: true},
		{dir: o.service, application: true},
		{dir: o.grpc, regenerated: true, application: true},
		{dir: o.wiring, regenerated: true, application: true, files: []string{wiringFile, wiringGRPCFile}},
		{dir: o.middleware, application: true},
		{dir: o.security, application: true},
		{dir: o.config, application: true},
		{dir: o.svccontext, regenerated: true, application: true, files: []string{middlewaresFile}},
	}
}

// importPaths are the import paths the files of one service segment name.
type importPaths struct {
	Types      string
	Service    string
	Svccontext string
}

// segmentImports returns the import paths of segment seg of DSL package pkgName.
func (o outputs) segmentImports(pkgName, seg string) importPaths {
	return importPaths{
		Types:      o.types.sub(pkgName).pkg,
		Service:    o.service.sub(seg).pkg,
		Svccontext: o.svccontext.pkg,
	}
}

// methodFile is the file a method's handler and logic stub are written to.
func methodFile(m *ast.Method, fileCase string) string {
	return idents.FileName(m.Name, fileCase) + ".go"
}

// segment is the methods of one service under one @group, and the directory they generate into
// under output.transport, output.service and output.routes.
type segment struct {
	pkg   *semantic.Package
	name  string
	svc   *semantic.ServiceInfo
	group string // "" when ungrouped
	dir   string
}

// methods yields s's methods in source order.
func (s segment) methods() iter.Seq[*ast.Method] {
	return func(yield func(*ast.Method) bool) {
		for _, m := range s.svc.Methods {
			if semantic.MethodGroupOf(s.svc, m) == s.group && !yield(m) {
				return
			}
		}
	}
}

// registers reports whether s has a routes.go. The members of an mcp block share one route, which
// stands in the segment of the first.
func (s segment) registers() bool {
	return !s.svc.MCP() || semantic.MethodGroupOf(s.svc, s.svc.Methods[0]) == s.group
}

// segments yields pkg's services once per @group their methods use, in service and group order.
func segments(pkg *semantic.Package, fileCase string) iter.Seq[segment] {
	return func(yield func(segment) bool) {
		for _, name := range pkg.ServiceNames() {
			svc := pkg.Services[name]
			for _, group := range distinctGroups(svc) {
				if !yield(segment{pkg: pkg, name: name, svc: svc, group: group, dir: route.OutputSegment(name, group, fileCase)}) {
					return
				}
			}
		}
	}
}

// eachSegmentMethod calls fn with each method of pkg's services and the
// segment it generates into, stopping at the first error.
func eachSegmentMethod(pkg *semantic.Package, fileCase string, fn func(segment, *ast.Method) error) error {
	for s := range segments(pkg, fileCase) {
		for m := range s.methods() {
			if err := fn(s, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// projectSegments is [segments] over proj's named packages, in name order.
func projectSegments(proj *semantic.Project, fileCase string) iter.Seq[segment] {
	return func(yield func(segment) bool) {
		if proj == nil {
			return
		}
		for _, name := range proj.PackageNames() {
			pkg := proj.Packages[name]
			if pkg == nil {
				continue
			}
			for s := range segments(pkg, fileCase) {
				if !yield(s) {
					return
				}
			}
		}
	}
}

// distinctGroups returns the @groups the service's methods use, sorted, "" first.
func distinctGroups(svc *semantic.ServiceInfo) []string {
	groups := make([]string, 0, len(svc.Methods))
	for _, m := range svc.Methods {
		groups = append(groups, semantic.MethodGroupOf(svc, m))
	}
	slices.Sort(groups)
	return slices.Compact(groups)
}

// transportAlias is a routes file's alias for a group's transport package ("transport", "transportV2").
func transportAlias(group string) string {
	return "transport" + idents.PascalCase(group)
}

// renderDoc renders doc as indented `//` comment lines, "" for none.
func renderDoc(doc []string, indent string) string {
	if len(doc) == 0 {
		return ""
	}
	lines := make([]string, len(doc))
	for i, line := range doc {
		lines[i] = indent + "// " + line + "\n"
	}
	return strings.Join(lines, "")
}

// docHead returns the lines that head a doc comment whose generated lines follow: the
// declaration's description, then an empty line; none for a declaration without one.
func docHead(desc []string) []string {
	if len(desc) == 0 {
		return nil
	}
	return slices.Concat(desc, []string{""})
}

package golang

import (
	"cmp"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// mcpEntry is the route of one mcp block in routes.tmpl, Middlewares as in [routeEntry].
type mcpEntry struct {
	Pattern                     string
	Name, Version, Instructions string
	Tools                       []toolEntry
	Middlewares                 string
}

// ClientDoc is what the types of a member of an mcp block tell its clients: of a tool the JSON
// Schema of its arguments and that of the form it asks the user with, "" for none.
type ClientDoc struct {
	InputSchema, FormSchema string
}

// toolEntry is one mcp.Tool of an [mcpEntry]; the schemas, Timeout and Handler are Go expressions,
// FormSchema and Timeout "" for none, and Middlewares is as in [routeEntry].
type toolEntry struct {
	Name, Title, Description                            string
	InputSchema, FormSchema                             string
	ReadOnly, Additive, Idempotent, ClosedWorld, Hidden bool
	Timeout                                             string
	Errors                                              map[string]string
	Middlewares, Handler                                string
}

// buildMCPEntry renders the mcp block of s: every tool it has, whatever segment the tool's handler
// is in. The block's @middlewares run on the route and a tool's own around the tool, without those
// the route ran.
func buildMCPEntry(s segment, cfg *config.Config, r *projectResolver, imports *importSet, docs map[*ast.Method]ClientDoc) mcpEntry {
	imports.use(mcpImport)
	block := s.svc.Primary
	onRoute := middlewareRefs(semantic.DecoratorsNamed(block.Decorators, "middlewares"))
	e := mcpEntry{
		Pattern:      "POST " + route.ResolveMCP(cfg.OpenAPI.BasePath, block),
		Name:         s.name,
		Version:      cfg.OpenAPI.APIVersion(),
		Instructions: strings.TrimSpace(semantic.Description(block.Decorators, nil)),
		Middlewares:  buildMiddlewareArgs(onRoute),
	}
	for _, m := range s.svc.Methods {
		decs := s.svc.Decorators(m)
		group := semantic.MethodGroupOf(s.svc, m)
		dir := outputsOf(cfg).transport.sub(route.OutputSegment(s.name, group, cfg.Output.FileCase))
		own := slices.DeleteFunc(middlewareNames(s.svc, m), func(name string) bool { return slices.Contains(onRoute, name) })
		summary, _ := ast.StringArg(decs, "summary")
		t := toolEntry{
			Name:        idents.ToolName(m.Name),
			Title:       cmp.Or(strings.TrimSpace(summary), idents.ToolTitle(m.Name)),
			Description: strings.TrimSpace(semantic.DescriptionOrDeprecated(decs, nil)),
			InputSchema: rawString(docs[m].InputSchema),
			ReadOnly:    ast.HasDecorator(decs, "readOnly"),
			Additive:    ast.HasDecorator(decs, "additive"),
			Idempotent:  ast.HasDecorator(decs, "idempotent"),
			ClosedWorld: s.svc.ClosedWorld(m),
			Hidden:      s.svc.Hidden(m),
			Errors:      errorTexts(decs, s.pkg.Name, r.Project()),
			Middlewares: buildMiddlewareArgs(own),
			Handler:     imports.add(transportAlias(group), dir.pkg) + "." + m.Name + "(svcCtx)",
		}
		if m.Ask != nil {
			t.FormSchema = rawString(docs[m].FormSchema)
		}
		if d, ok := semantic.DurationArg(firstArg(decs, "timeout")); ok {
			imports.use("time")
			t.Timeout = formatDurationGo(d)
		}
		e.Tools = append(e.Tools, t)
	}
	return e
}

// errorTexts returns the @doc of the errors the @errors of decs name in package pkg, by the code
// each answers with: errors of one code share a text, and one whose @doc is blank adds none.
func errorTexts(decs []*ast.Decorator, pkg string, proj *semantic.Project) map[string]string {
	out, seen := map[string]string{}, map[*ast.ErrorDecl]bool{}
	for _, name := range semantic.ErrorRefs(decs) {
		// The analyser rejects a name that is no error's.
		ed := proj.Lookup(pkg, name, semantic.ErrorDecls).(*ast.ErrorDecl)
		if doc := strings.TrimSpace(semantic.Description(ed.Decorators, nil)); doc != "" && !seen[ed] {
			seen[ed] = true
			code := screamingSnake(ed.Name)
			out[code] = strings.TrimPrefix(out[code]+"\n"+doc, "\n")
		}
	}
	return out
}

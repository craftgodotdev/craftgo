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
	Members                     []memberEntry
	Middlewares                 string
}

// ClientDoc is what the types of a member of an mcp block tell its clients: of a tool the JSON
// Schema of its arguments and that of the form it asks the user with, "" for none, and of a prompt
// its arguments.
type ClientDoc struct {
	InputSchema, FormSchema string
	Arguments               []Argument
}

// Argument is one mcp.Argument of a prompt.
type Argument struct {
	Name, Description string
	Required          bool
}

// memberEntry is one member of an [mcpEntry], Kind its type in pkg/mcp; the schemas, Timeout and
// Handler are Go expressions, "" for none, and Middlewares is as in [routeEntry].
type memberEntry struct {
	Kind, Name, Title, Description                      string
	URI, MIMEType                                       string
	InputSchema, FormSchema                             string
	Arguments                                           []Argument
	ReadOnly, Additive, Idempotent, ClosedWorld, Hidden bool
	Timeout                                             string
	Errors                                              map[string]string
	Middlewares, Handler                                string
}

// buildMCPEntry renders the mcp block of s: every member it has, whatever segment the member's
// handler is in. The block's @middlewares run on the route and a member's own around the member,
// without those the route ran.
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
		entry := memberEntry{
			Kind:        idents.PascalCase(m.Noun()),
			Name:        idents.ToolName(m.Name),
			Title:       cmp.Or(strings.TrimSpace(summary), idents.ToolTitle(m.Name)),
			Description: strings.TrimSpace(semantic.DescriptionOrDeprecated(decs, nil)),
			Arguments:   docs[m].Arguments,
			ReadOnly:    ast.HasDecorator(decs, "readOnly"),
			Additive:    ast.HasDecorator(decs, "additive"),
			Idempotent:  ast.HasDecorator(decs, "idempotent"),
			Hidden:      s.svc.Hidden(m),
			Errors:      errorTexts(decs, s.pkg.Name, r.Project()),
			Middlewares: buildMiddlewareArgs(own),
			Handler:     imports.add(transportAlias(group), dir.pkg) + "." + m.Name + "(svcCtx)",
		}
		switch m.Verb {
		case ast.VerbTool:
			// The block's @closedWorld is about its tools alone.
			entry.ClosedWorld = s.svc.ClosedWorld(m)
			entry.InputSchema = rawString(docs[m].InputSchema)
			if m.Ask != nil {
				entry.FormSchema = rawString(docs[m].FormSchema)
			}
		case ast.VerbResource:
			entry.URI, entry.MIMEType = route.ResourceURI(block, m), mimeType(m, r)
		}
		if d, ok := semantic.DurationArg(firstArg(decs, "timeout")); ok {
			imports.use("time")
			entry.Timeout = formatDurationGo(d)
		}
		e.Members = append(e.Members, entry)
	}
	return e
}

// mimeType returns the type of what m, a resource, holds: a scalar or an enum over string is a text
// of its own, any other type is JSON.
func mimeType(m *ast.Method, r *projectResolver) string {
	if r.ResolveTypeRef(&ast.TypeRef{Named: m.Response.Type}).ResolvedPrim == "string" {
		return "text/plain"
	}
	return "application/json"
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

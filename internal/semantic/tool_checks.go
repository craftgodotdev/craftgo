package semantic

import (
	"regexp"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// maxToolName is the longest name the Model Context Protocol gives a tool.
const maxToolName = 128

// argumentName matches the names the Claude API accepts for the arguments of a
// tool, the top-level fields of its request. It refuses every message that
// offers a tool with another one.
var argumentName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// checkTools runs the rules on what each tool of an mcp block is to an AI
// client: a name to call, a @doc to pick it by and JSON to send and read.
func (a *analyzer) checkTools() {
	for name, si := range a.pkg.blocks(true) {
		a.checkToolNames(name, si)
		for _, m := range si.Methods {
			// The parser reported a tool without a name.
			if m.Name != "" {
				a.checkTool(name+"."+m.Name, m)
			}
		}
	}
}

// checkToolNames rejects a tool of block whose [idents.ToolName] an earlier one
// has or is over [maxToolName]. Two tools that write one file are left to the
// file-name rule, and two of one DSL name to the duplicate-name rule.
func (a *analyzer) checkToolNames(block string, si *ServiceInfo) {
	file := func(m *ast.Method) string {
		return route.OutputSegment(block, MethodGroupOf(si, m), a.opts.FileCase) + "/" + idents.FileName(m.Name, a.opts.FileCase)
	}
	first := map[string]*ast.Method{}
	for _, m := range si.Methods {
		name := idents.ToolName(m.Name)
		if len(name) > maxToolName {
			a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeToolNameLength,
				"tool %q of mcp %s has a name of %d characters for an AI client, which takes at most %d - shorten it", m.Name, block, len(name), maxToolName)
		}
		prev, taken := first[name]
		switch {
		case !taken:
			first[name] = m
		case file(prev) != file(m):
			d := a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeToolNameClash,
				"tools %q and %q of mcp %s are both %s to an AI client - rename one", prev.Name, m.Name, block, name)
			d.Related = related(prev.Pos, "first declared here")
		}
	}
}

// checkTool rejects tool m, called name in a diagnostic, without a @doc or with
// a request or response that is no JSON message.
func (a *analyzer) checkTool(name string, m *ast.Method) {
	if !documented(m.Decorators) {
		a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeToolDocMissing,
			"tool %s has no @doc - an AI picks a tool by its description, so say what it does and when to use it", name)
	}
	a.checkToolMessage(name, "request", m.Request)
	a.checkToolMessage(name, "response", responseRef(m))
	if m.Request != nil {
		a.checkToolRequest(name, m.Request)
	}
}

// checkToolRequest rejects the request ref of tool name when it holds a
// `cookie`, an argument whose name is no [argumentName], or itself.
func (a *analyzer) checkToolRequest(name string, ref *ast.NamedTypeRef) {
	t := &ast.TypeRef{Named: ref}
	unbound := func(f *ast.Field) bool { return fieldHoldsCookie(f) && !fieldBindsParam(f) }
	if _, at := a.firstFieldWhere(t, ref.String(), unbound); at != "" {
		a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodeCookiePosition,
			"request %s of tool %s holds a `cookie` at %s, but a tool's request is one JSON message - type the field `string`", ref, name, at)
	}
	_, fields, _ := a.instanceFields(ref)
	for _, ff := range fields {
		if key := wire.JSONName(ff.Field); isArgument(ff.Field) && !argumentName.MatchString(key) {
			a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodeToolArgumentName,
				"argument %s.%s of tool %s is %q to an AI client, which takes only ASCII letters, digits, `_`, `.` and `-`, 64 at most - name it with @json, or give the tool a type without it",
				ref, ff.Field.Name, name, key)
		}
	}
	if again, at := a.proj.recursion(a.pkg.Name, t, ref.String(), map[string]bool{}); again != "" {
		a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodeToolRecursiveRequest,
			"request %s of tool %s: %s holds %s again, but the schema an AI reads writes every type out in place, so it would never end - give the tool a type that does not contain itself",
			ref, name, at, again)
	}
}

// isArgument reports whether an AI client gives f, a field of a tool's request:
// a @sensitive one is in no JSON, and [analyzer.checkToolMessage] refuses a
// bound one.
func isArgument(f *ast.Field) bool {
	return !wire.HasSensitive(f.Decorators) && !fieldBindsParam(f)
}

// documented reports whether ds holds a @doc with text; one whose argument is
// no string counts, as it is reported at the decorator.
func documented(ds []*ast.Decorator) bool {
	text, ok := ast.StringArg(ds, "doc")
	if !ok {
		return ast.HasDecorator(ds, "doc")
	}
	return strings.TrimSpace(text) != ""
}

// checkToolMessage runs [analyzer.checkJSONMessage] on ref, the type the clause
// of tool name names, or nil.
func (a *analyzer) checkToolMessage(name, clause string, ref *ast.NamedTypeRef) {
	if ref == nil {
		return
	}
	noun := "a tool's " + clause
	a.checkJSONMessage(jsonMessage{
		ref:    ref,
		label:  clause + " " + ref.String() + " of tool " + name,
		noun:   noun,
		owner:  "tool",
		code:   CodeToolBinding,
		noFile: noun + " is one JSON message",
	})
}

// recursion returns the first struct that contains itself among those t, as
// package view spells it, reaches, and the path, from path, to the field that
// holds it again; "" when every one ends. A @sensitive field, which no JSON
// holds, is not followed. walked is true for a struct the path runs through and
// false for one it has left.
func (p *Project) recursion(view string, t *ast.TypeRef, path string, walked map[string]bool) (name, at string) {
	for _, n := range outerNamedRefs(t) {
		td, key := p.walkedStruct(view, n)
		open, seen := walked[key]
		switch {
		case open:
			return td.Name, path
		case td == nil || seen:
			continue
		}
		walked[key] = true
		for _, ff := range p.walkedFields(view, n) {
			if wire.HasSensitive(ff.Field.Decorators) {
				continue
			}
			if name, at = p.recursion(view, ff.Field.Type, path+"."+ff.Field.Name, walked); name != "" {
				return name, at
			}
		}
		walked[key] = false
	}
	return "", ""
}

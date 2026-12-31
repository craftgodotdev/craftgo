package lsp

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/errcat"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/prims"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// verbDocs is the hover text of each HTTP verb keyword.
var verbDocs = map[string]string{
	"get":     "**`get`** - safe, idempotent retrieval. The handler reads no body (the JSON decoder is skipped at codegen time).",
	"post":    "**`post`** - resource creation or non-idempotent action. JSON body decoded into the request struct.",
	"put":     "**`put`** - full resource replacement (idempotent). JSON body decoded into the request struct.",
	"patch":   "**`patch`** - partial update (non-idempotent unless the handler enforces it). JSON body decoded into the request struct.",
	"delete":  "**`delete`** - resource removal (idempotent). The handler reads no body.",
	"head":    "**`head`** - metadata-only retrieval. The handler returns headers without a body; codegen still binds path / query / header fields.",
	"options": "**`options`** - capability discovery (CORS preflight handler). The handler may return a custom Allow header set.",
}

// blockKeyword is a keyword and the body it must sit in, so a field named
// `payload` has no hover text.
type blockKeyword struct {
	block completionBlock
	word  lexer.Kind
}

// memberKeywordDocs documents the words of an event and of an mcp block, and
// the clauses of a method; those of a prompt or a resource go before those of
// the block around it, which are a tool's.
var memberKeywordDocs = map[blockKeyword]string{
	{blockEvent, lexer.KwEvent}:       "**`event Name { payload Type }`** - a contract this design declares, at file level: a service publishes HTTP, never events. Codegen emits one descriptor for it - publish and subscribe both go through that; transport, codec and which deployable listens are runtime wiring, not part of the contract.",
	{blockEvent, lexer.KwPayload}:     "**`payload Type`** - the type an event contract carries. Must name a `type` declaration.",
	{blockService, lexer.KwRequest}:   "**`request Type`** - the type a method binds and validates from the request.",
	{blockService, lexer.KwResponse}:  "**`response Type`** - the type a method returns; the framework encodes it.",
	{blockMCP, lexer.KwMCP}:           "**`mcp Name { ... }`** - tools, prompts and resources for AI clients, over the Model Context Protocol, all at one route: the block's `@prefix`, or `/mcp/` and its kebab-cased name, neither below the manifest's basePath. Its `@doc` is the server's instructions.",
	{blockMCP, lexer.KwTool}:          "**`tool Name { request Type ask Type response Type }`** - one tool, which an AI client calls by its snake_case name. Its `@doc` tells the AI what it is for.",
	{blockMCP, lexer.KwPrompt}:        "**`prompt Name { request Type response Type }`** - a text the user of an AI client picks, often as a slash command, by its snake_case name. Its `@doc` tells the user what it is for.",
	{blockMCP, lexer.KwResource}:      "**`resource Name /path { request Type response Type }`** - data an AI client reads by its URI, such as `shop-desk://products/{id}`: the block's kebab-cased name, `:/` and the path, which is `/` and the resource's kebab-cased name when it has none. Its `@doc` says what it holds.",
	{blockMCP, lexer.KwRequest}:       "**`request Type`** - the arguments the AI gives the tool, each described by its `@doc`; validated before the logic runs.",
	{blockMCP, lexer.KwAsk}:           "**`ask Type`** - the form the logic of a tool can put to the user with `mcp.Ask`, one input for each field: the field's name in words is its label, its `@doc` explains it. The logic runs again from its start once the user has answered, so it writes nothing before it asks.",
	{blockMCP, lexer.KwResponse}:      "**`response Type`** - the type a tool returns; the AI gets its JSON as text.",
	{blockPrompt, lexer.KwRequest}:    "**`request Type`** - the arguments the user gives the prompt, each one value and described by its `@doc`; validated before the logic runs.",
	{blockPrompt, lexer.KwResponse}:   "**`response Type`** - the text the prompt puts into the conversation, a scalar over `string`.",
	{blockResource, lexer.KwRequest}:  "**`request Type`** - the variables of the resource's path, one field for each; validated before the logic runs.",
	{blockResource, lexer.KwResponse}: "**`response Type`** - what the resource holds: the client gets its JSON, or of a scalar or an enum over `string` the text itself.",
}

// memberKeywordHover renders a keyword's doc when it sits in its own member of
// an mcp block or its own declaration; an `extend` counts as what it extends.
func memberKeywordHover(view snapshotView, idx int, tok lexer.Token) *protocol.Hover {
	kw, _ := enclosingDecl(view, idx+1)
	doc, ok := memberKeywordDocs[blockKeyword{memberBlockAt(view, kw, tok.Pos.Offset), tok.Kind}]
	if !ok {
		doc, ok = memberKeywordDocs[blockKeyword{declSites[view.kind(kw)].block, tok.Kind}]
	}
	if !ok {
		return nil
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: doc},
		Range:    rangePtr(rangeOf(view.src, tok)),
	}
}

// onHover answers `textDocument/hover`, with null where there is nothing to show.
func (s *server) onHover(_ context.Context, params protocol.HoverParams) (any, error) {
	r, ok := s.open(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}
	c := r.view().cursorAt(params.Position)
	if c.at < 0 {
		return nil, nil
	}
	return r.hover(c.at), nil
}

// hoverForToken returns the hover for token idx from the buffer alone, or nil.
func hoverForToken(view snapshotView, idx int, tok lexer.Token) *protocol.Hover {
	// `@name`: the cursor is on the `@` or on the name.
	if tok.Kind == lexer.At && idx+1 < len(view.tokens) {
		next := view.tokens[idx+1]
		if next.Kind == lexer.Ident && view.tokens[idx+1].Pos.Line == tok.Pos.Line {
			return decoratorHover(next.Text, joinedRange(view.src, tok, next))
		}
	}
	if tok.Kind == lexer.Ident && idx > 0 && view.tokens[idx-1].Kind == lexer.At {
		return decoratorHover(tok.Text, joinedRange(view.src, view.tokens[idx-1], tok))
	}
	if h := formatRawArgHover(view, idx, tok); h != nil {
		return h
	}
	// A field's own name token shows the field, whatever word it is spelt as.
	if f, parent := findFieldAtPos(view.file, tok.Pos); f != nil {
		return fieldHover(parent, f, rangeOf(view.src, tok))
	}
	if doc, ok := verbDocs[tok.Text]; ok && tok.Kind.IsVerb() {
		return &protocol.Hover{
			Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: doc},
			Range:    rangePtr(rangeOf(view.src, tok)),
		}
	}
	if h := memberKeywordHover(view, idx, tok); h != nil {
		return h
	}
	if tok.Kind == lexer.Ident {
		// The name of a member of an mcp block shows the member.
		if block, m := findMemberAtPos(view.file, tok.Pos); m != nil {
			return memberHover(block, m, rangeOf(view.src, tok))
		}
		// Any other identifier spelt like a built-in gets its doc.
		if sp, ok := prims.Lookup(tok.Text); ok {
			return &protocol.Hover{
				Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: sp.Doc},
				Range:    rangePtr(rangeOf(view.src, tok)),
			}
		}
		if view.kind(idx-1) == lexer.KwError && errcat.IsCategory(tok.Text) {
			return errorCategoryHover(tok.Text, rangeOf(view.src, tok))
		}
	}
	return nil
}

// formatRawArgHover renders the hover for `raw` in `@format(raw)`, the @format
// value that changes the field's Go type.
func formatRawArgHover(view snapshotView, idx int, tok lexer.Token) *protocol.Hover {
	if tok.Kind != lexer.Ident || tok.Text != semantic.FormatRaw || idx < 3 {
		return nil
	}
	if view.tokens[idx-1].Kind != lexer.LParen ||
		view.tokens[idx-2].Text != "format" ||
		view.tokens[idx-3].Kind != lexer.At {
		return nil
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: semantic.FormatRawDoc},
		Range:    rangePtr(rangeOf(view.src, tok)),
	}
}

// findFieldAtPos returns the field whose name token starts at pos, with the
// name of its type or error.
func findFieldAtPos(f *ast.File, pos lexer.Position) (*ast.Field, string) {
	if f == nil {
		return nil, ""
	}
	for _, d := range f.Decls {
		body, ok := declBody(d)
		if !ok {
			continue
		}
		for _, m := range body {
			if fd, ok := m.(*ast.Field); ok && fd.Pos == pos {
				return fd, d.DeclName()
			}
		}
	}
	return nil, ""
}

// fieldHover renders a field's owner, type, decorators and doc.
func fieldHover(parent string, f *ast.Field, r protocol.Range) *protocol.Hover {
	var sb strings.Builder
	if parent != "" {
		sb.WriteString("**field `")
		sb.WriteString(parent)
		sb.WriteByte('.')
		sb.WriteString(f.Name)
		sb.WriteString("`**\n\n")
	} else {
		sb.WriteString("**field `")
		sb.WriteString(f.Name)
		sb.WriteString("`**\n\n")
	}
	sb.WriteString("```craftgo\n")
	sb.WriteString(f.Name)
	sb.WriteByte(' ')
	sb.WriteString(f.Type.String())
	sb.WriteString("\n```\n")
	if len(f.Decorators) > 0 {
		sb.WriteString("\n**Decorators**\n")
		for _, d := range f.Decorators {
			sb.WriteString("- `@")
			sb.WriteString(d.Name)
			sb.WriteString("`\n")
		}
	}
	if len(f.Doc) > 0 {
		sb.WriteString("\n")
		sb.WriteString(strings.Join(f.Doc, "\n"))
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: sb.String()},
		Range:    rangePtr(r),
	}
}

// findMemberAtPos returns the member of an mcp block whose name token starts at
// pos and the block that declares it.
func findMemberAtPos(f *ast.File, pos lexer.Position) (*ast.ServiceDecl, *ast.Method) {
	for _, d := range f.Decls {
		block, _ := d.(*ast.ServiceDecl)
		for _, m := range block.Methods() {
			if block.MCP && m.NamePos == pos {
				return block, m
			}
		}
	}
	return nil, nil
}

// memberHover renders what an AI client is told of m, a member of block: the
// name it knows m by, the URI of a resource, m's `@doc` and that m is deprecated.
func memberHover(block *ast.ServiceDecl, m *ast.Method, r protocol.Range) *protocol.Hover {
	body := "**`" + idents.ToolName(m.Name) + "`**"
	if m.Verb == ast.VerbResource {
		body += " at `" + route.ResourceURI(block, m) + "`"
	}
	if doc := semantic.DescriptionOrDeprecated(semantic.BlockMethodDecorators(block, m), nil); doc != "" {
		body += " - " + doc
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: body},
		Range:    rangePtr(r),
	}
}

// hover is [hoverForToken] for token idx, else the declaration the token
// names; the project loads only when the buffer has no answer.
func (r *request) hover(idx int) *protocol.Hover {
	view := r.view()
	tok := view.tokens[idx]
	if h := hoverForToken(view, idx, tok); h != nil {
		return h
	}
	v := r.project()
	switch d := v.symbolAt(view, idx).(type) {
	case ast.Decl:
		return userTypeHover(d, rangeOf(view.src, tok))
	case role:
		return roleHover(v.roles, d, rangeOf(view.src, tok))
	}
	return nil
}

// roleHover renders d, a member of the enum roles, as the enum declares it, and
// its doc.
func roleHover(roles *ast.EnumDecl, d role, r protocol.Range) *protocol.Hover {
	line := d.Name
	switch d.Kind {
	case ast.EnumInt:
		line += " = " + strconv.FormatInt(d.IntValue, 10)
	case ast.EnumString:
		line += " = " + d.StrText
	}
	body := "**enum value `" + roles.Name + "." + d.Name + "`**\n\n```craftgo\n" + line + "\n```"
	if doc := semantic.DescriptionOrDeprecated(d.Decorators, d.Doc); doc != "" {
		body += "\n\n" + doc
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: body},
		Range:    rangePtr(r),
	}
}

// decoratorHover renders `@name` from its registry entry, or says the name is
// removed or unknown.
func decoratorHover(name string, r protocol.Range) *protocol.Hover {
	spec, ok := semantic.DecoratorSpec(name)
	if !ok {
		if note, gone := semantic.RemovedDecorator(name); gone {
			return &protocol.Hover{
				Contents: protocol.MarkupContent{
					Kind:  protocol.Markdown,
					Value: fmt.Sprintf("**`@%s`** - removed decorator.\n\n%s\n\nSemantic analysis reports `decorator/removed`.", name, note),
				},
				Range: rangePtr(r),
			}
		}
		return &protocol.Hover{
			Contents: protocol.MarkupContent{
				Kind:  protocol.Markdown,
				Value: fmt.Sprintf("**`@%s`** - unknown decorator.\n\nThe craftgo registry has no entry by this name; semantic analysis will report `decorator/unknown`.", name),
			},
			Range: rangePtr(r),
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**`@%s`** - %s\n\n", name, spec.Doc)
	if spec.Levels != 0 {
		fmt.Fprintf(&b, "_Allowed on:_ %s\n", spec.Levels.String())
	}
	if spec.Args.Min > 0 || spec.Args.Max != 0 {
		fmt.Fprintf(&b, "\n_Args:_ %s\n", argsRuleSummary(spec.Args))
	}
	if spec.AppliesTo != 0 {
		fmt.Fprintf(&b, "\n_Applies to:_ %s\n", spec.AppliesTo)
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: b.String()},
		Range:    rangePtr(r),
	}
}

// argsRuleSummary renders an argument rule as "1 (string)", "0..n arg" or
// "1..2 (int, int)".
func argsRuleSummary(r semantic.ArgsRule) string {
	var arity string
	switch {
	case r.Max < 0:
		arity = fmt.Sprintf("%d..n", r.Min)
	case r.Min == r.Max:
		arity = fmt.Sprintf("%d", r.Min)
	default:
		arity = fmt.Sprintf("%d..%d", r.Min, r.Max)
	}
	if len(r.Kinds) == 0 && r.Variadic == 0 {
		return arity + " arg"
	}
	parts := make([]string, 0, len(r.Kinds))
	for _, k := range r.Kinds {
		parts = append(parts, k.String())
	}
	if r.Variadic != 0 {
		parts = append(parts, "..."+r.Variadic.String())
	}
	return arity + " (" + strings.Join(parts, ", ") + ")"
}

// userTypeHover renders d's declaration line and doc.
func userTypeHover(d ast.Decl, r protocol.Range) *protocol.Hover {
	info := infoOf(d)
	body := "```craftgo\n" + info.summary + "\n```"
	if doc := strings.Join(info.doc, "\n"); doc != "" {
		body += "\n\n" + doc
	}
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: body},
		Range:    rangePtr(r),
	}
}

// errorCategoryHover renders the hover of the error category name at r.
func errorCategoryHover(name string, r protocol.Range) *protocol.Hover {
	body := fmt.Sprintf("**`%s`** - built-in error category.\n\nReserved name; use as `error %s YourErrorName` to declare an error of this kind.", name, name)
	return &protocol.Hover{
		Contents: protocol.MarkupContent{Kind: protocol.Markdown, Value: body},
		Range:    rangePtr(r),
	}
}

// joinedRange returns the range from a's start to b's end, tokens of src.
func joinedRange(src string, a, b lexer.Token) protocol.Range {
	return protocol.Range{Start: rangeOf(src, a).Start, End: rangeOf(src, b).End}
}

func rangePtr(r protocol.Range) *protocol.Range { return &r }

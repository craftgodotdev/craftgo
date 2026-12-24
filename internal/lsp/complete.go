package lsp

import (
	"cmp"
	"context"
	"strings"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// onCompletion answers `textDocument/completion`; a document that is not open
// gets an empty list.
func (s *server) onCompletion(_ context.Context, params protocol.CompletionParams) (any, error) {
	r, ok := s.open(params.TextDocument.URI)
	if !ok {
		return &protocol.CompletionList{}, nil
	}
	return &protocol.CompletionList{Items: r.completionsAt(r.view().cursorAt(params.Position))}, nil
}

// namedSlotCompletions answers the slots holding a name the project, the registry
// or the design folder knows; the bool reports such a slot, even with no answer.
func (r *request) namedSlotCompletions(c cursor) ([]protocol.CompletionItem, bool) {
	view := r.view()
	prev, mid := view.token(c.prev), view.token(c.at)
	if kinds := extendTarget(view, c); kinds != 0 {
		return r.blockNameCompletions(kinds), true
	}
	// `@name(|)`: the argument candidates of that decorator. A decorator's
	// arguments hold no decorator, so a `@` there offers nothing.
	if name, _, ok := decoratorArgContext(view, c); ok {
		if (mid != nil && mid.Kind == lexer.At) || (prev != nil && prev.Kind == lexer.At) {
			return nil, true
		}
		return r.decoratorArgItems(c, name), true
	}
	if items, ok := r.qualifiedNameCompletions(view, c); ok {
		return items, true
	}
	// `@|` or `@na|`: decorator names.
	if mid != nil && mid.Kind == lexer.At {
		return r.decoratorCompletions(c, ""), true
	}
	if mid != nil && mid.Kind == lexer.Ident && prev != nil && prev.Kind == lexer.At {
		return r.decoratorCompletions(c, mid.Text), true
	}
	// `error |`: the error categories.
	if prev != nil && prev.Kind == lexer.KwError && (mid == nil || mid.Kind == lexer.Ident) {
		return errorCategoryCompletions(), true
	}
	// `package |`
	if prev != nil && prev.Kind == lexer.KwPackage && (mid == nil || mid.Kind == lexer.Ident) {
		return r.packageNameCompletions(), true
	}
	// `extend |`; in a body extend is a name.
	if view.kind(c.prev) == lexer.KwExtend && blockAt(view, c) == blockFile {
		return keywordCompletions("service", "mcp"), true
	}
	// `/{|}`: claimed here so the parameter's brace is not read as an opened block.
	if i, ok := pathParamContext(view, c); ok {
		return r.pathParamCompletions(i), true
	}
	return nil, false
}

// qualifiedNameCompletions answers `pkg.|`: the dot is the token at the cursor
// right after it is typed, the token before the cursor once the member is.
func (r *request) qualifiedNameCompletions(view snapshotView, c cursor) ([]protocol.CompletionItem, bool) {
	for _, dot := range []int{c.at, c.prev} {
		if view.kind(dot) != lexer.Dot {
			continue
		}
		if pkg, ok := identBefore(view, dot); ok {
			return r.packageDeclCompletions(pkg, r.clauseTakes(dot-2)), true
		}
	}
	return nil, false
}

// completionsAt returns the candidate items for the cursor c.
func (r *request) completionsAt(c cursor) []protocol.CompletionItem {
	if items, ok := r.namedSlotCompletions(c); ok {
		return items
	}
	view := r.view()
	prev, mid := view.token(c.prev), view.token(c.at)
	// The words of a route and the name of a member are the author's.
	if routeAtCursor(view, c) || inMemberHeader(view, c) {
		return nil
	}
	// Right after `{` with nothing typed (mid may be the closing `}`).
	if prev != nil && prev.Kind == lexer.LBrace && (mid == nil || mid.Kind != lexer.Ident) {
		block := blockAt(view, c)
		if !blockOffersKeysWhenOpened(block) {
			return nil
		}
		return r.blockKeyCompletions(block)
	}
	// Past a `?` or `]` suffix the type is finished; the popup waits for `@`.
	if prev != nil && (prev.Kind == lexer.Question || prev.Kind == lexer.RBracket) && (mid == nil || mid.Kind != lexer.Ident) {
		return nil
	}
	// `type Page<|>` declares a parameter, whose name is the author's.
	if isTypeParamDeclPosition(view, c) {
		return nil
	}
	// `request |`, `ask |`, `response |` and `payload |` name a message type.
	if isClauseKeyword(view, c.prev) {
		return r.clauseTypeCompletions(c.prev)
	}
	if isTypeArgPosition(prev, mid) {
		return r.typeCompletionsProjectWide(c)
	}
	if isScalarPrimitivePosition(view, c) {
		return scalarPrimitiveCompletions()
	}
	if isFieldTypePosition(view, c) {
		return r.typeCompletionsProjectWide(c)
	}
	return r.blockKeyCompletions(blockAt(view, c))
}

// completionBlock is the kind of block a cursor sits in.
type completionBlock uint8

const (
	blockFile completionBlock = iota
	// blockType is a `type` or `error` body.
	blockType
	blockEnum
	// blockService is a `service` or `extend service` body.
	blockService
	// blockMCP is an `mcp` or `extend mcp` body.
	blockMCP
	// blockMethod is the body of a method.
	blockMethod
	// blockTool is the body of a tool.
	blockTool
	// blockPrompt is the body of a prompt.
	blockPrompt
	// blockResource is the body of a resource.
	blockResource
	blockEvent
)

// declSite is what a declaration keyword opens: the kinds of declaration its
// header names, the decorator level of the declaration, the levels of its
// body's members (0 when they take none) and the completion block of that
// body.
type declSite struct {
	names        semantic.DeclKind
	self, member semantic.Level
	block        completionBlock
	// trailing: decorators after the head, on its line, are the declaration's.
	trailing bool
}

// declSites holds every declaration keyword.
var declSites = map[lexer.Kind]declSite{
	lexer.KwType:       {names: semantic.TypeDecls, self: semantic.LvlType, member: semantic.LvlField, block: blockType},
	lexer.KwEnum:       {names: semantic.EnumDecls, self: semantic.LvlEnum, member: semantic.LvlEnumValue, block: blockEnum},
	lexer.KwError:      {names: semantic.ErrorDecls, self: semantic.LvlError, member: semantic.LvlErrorField, block: blockType},
	lexer.KwScalar:     {names: semantic.ScalarDecls, self: semantic.LvlScalar, trailing: true},
	lexer.KwMiddleware: {names: semantic.MiddlewareDecls, self: semantic.LvlMiddleware},
	lexer.KwService:    {names: semantic.ServiceDecls, self: semantic.LvlService, member: semantic.LvlMethod, block: blockService},
	lexer.KwExtend:     {names: semantic.ServiceDecls, self: semantic.LvlService, member: semantic.LvlMethod, block: blockService},
	lexer.KwMCP:        {names: semantic.MCPDecls, self: semantic.LvlMCP, member: semantic.LvlMCPMember, block: blockMCP},
	lexer.KwEvent:      {names: semantic.EventDecls, self: semantic.LvlEvent, block: blockEvent},
}

// memberBlocks holds the completion block of the body of each member of an mcp
// block, by [ast.Method.Verb].
var memberBlocks = map[string]completionBlock{
	ast.VerbTool:     blockTool,
	ast.VerbPrompt:   blockPrompt,
	ast.VerbResource: blockResource,
}

// isDeclKeyword reports whether k starts a declaration.
func isDeclKeyword(k lexer.Kind) bool {
	_, ok := declSites[k]
	return ok
}

// blockAt classifies the cursor's block by the enclosing declaration keyword
// and the brace depth; depth 2 inside a service or an mcp block is the body of
// a method or a member.
func blockAt(view snapshotView, c cursor) completionBlock {
	kw, depth := enclosingDecl(view, c.lead())
	block := declSites[view.kind(kw)].block
	switch {
	case depth == 0:
		return blockFile
	case depth > 1 && block == blockMCP:
		return cmp.Or(memberBlockAt(view, kw, c.off), blockMethod)
	case depth > 1 && block == blockService:
		return blockMethod
	}
	return block
}

// memberBlockAt returns the completion block of the last member of the mcp block
// at keyword kw that starts before byte offset off, or 0 without one.
func memberBlockAt(view snapshotView, kw, off int) (block completionBlock) {
	for _, m := range mcpBlockAt(view, kw).Methods() {
		if m.Pos.Offset < off {
			block = memberBlocks[m.Verb]
		}
	}
	return block
}

// mcpBlockAt returns the mcp block declared or extended at keyword kw, or nil.
func mcpBlockAt(view snapshotView, kw int) *ast.ServiceDecl {
	if view.file == nil || view.kind(kw) != lexer.KwMCP {
		return nil
	}
	for _, d := range view.file.Decls {
		if sd, ok := d.(*ast.ServiceDecl); ok && sd.Pos == view.tokens[kw].Pos {
			return sd
		}
	}
	return nil
}

// The keywords each block accepts as the first word of a member.
var (
	fileKeywords    = []string{"package", "type", "enum", "error", "scalar", "service", "mcp", "extend", "middleware", "event"}
	serviceKeywords = []string{"get", "post", "put", "patch", "delete", "head", "options"}
	mcpKeywords     = []string{"tool", "prompt", "resource"}
	methodKeywords  = []string{"request", "response"}
	toolKeywords    = []string{"request", "ask", "response"}
	eventKeywords   = []string{"payload"}
)

// blockKeyCompletions offers what block accepts: the declared types a mixin
// can name in a type body, nothing in an enum, keywords elsewhere.
func (r *request) blockKeyCompletions(block completionBlock) []protocol.CompletionItem {
	switch block {
	case blockType:
		return r.declCompletions(semantic.TypeDecls, nil)
	case blockEnum:
		return nil
	case blockService:
		return keywordCompletions(serviceKeywords...)
	case blockMCP:
		return keywordCompletions(mcpKeywords...)
	case blockMethod, blockPrompt, blockResource:
		return keywordCompletions(methodKeywords...)
	case blockTool:
		return keywordCompletions(toolKeywords...)
	case blockEvent:
		return keywordCompletions(eventKeywords...)
	}
	return keywordCompletions(fileKeywords...)
}

// blockOffersKeysWhenOpened reports whether a just-opened b lists its keys:
// only the bodies of a service, an mcp block, their members and an event open on
// a short closed set.
func blockOffersKeysWhenOpened(b completionBlock) bool {
	switch b {
	case blockService, blockMCP, blockMethod, blockTool, blockPrompt, blockResource, blockEvent:
		return true
	}
	return false
}

// pathParamContext reports whether the cursor is inside a route parameter
// (`/{|}` or `/{i|d}`) and returns the index of its `{`.
func pathParamContext(view snapshotView, c cursor) (int, bool) {
	i := c.prev
	if i < 0 {
		return 0, false
	}
	if view.tokens[i].Kind != lexer.LBrace {
		i--
	}
	if i < 1 || view.tokens[i].Kind != lexer.LBrace || view.tokens[i-1].Kind != lexer.Slash {
		return 0, false
	}
	if (i+1 < len(view.tokens) && view.tokens[i+1].Kind == lexer.RBrace) ||
		(i+2 < len(view.tokens) && view.tokens[i+2].Kind == lexer.RBrace) {
		return i, true
	}
	return 0, false
}

// routeAtCursor reports whether the cursor is in the route of a method or the
// path of a resource: on one of its words, or right after one of its `/`.
func routeAtCursor(view snapshotView, c cursor) bool {
	i := c.at
	if i < 0 {
		i = c.prev
	}
	if k := view.kind(i); k != lexer.Slash && k != lexer.PathWord {
		return false
	}
	for line := view.tokens[i].Pos.Line; i >= 0 && view.tokens[i].Pos.Line == line; i-- {
		switch k := view.kind(i); {
		case k == lexer.Slash || k == lexer.PathWord || k == lexer.LBrace || k == lexer.RBrace:
		case k == lexer.Ident || k.IsKeyword():
			// A member's name, after its word, or a route parameter's.
			if word := view.kind(i - 1); word.IsVerb() || word == lexer.KwResource {
				return true
			}
		default:
			return false
		}
	}
	return false
}

// inMemberHeader reports whether the cursor is behind the word of a member of an
// mcp block, on its line, and before the body, where only the member's name and
// path stand.
func inMemberHeader(view snapshotView, c cursor) bool {
	if kw, _ := enclosingDecl(view, c.lead()); view.kind(kw) != lexer.KwMCP {
		return false
	}
	for i := c.prev; i >= 0 && view.tokens[i].Pos.Line == c.line; i-- {
		switch k := view.kind(i); {
		case k.IsMCPMember():
			return true
		case k == lexer.LBrace && !isRouteParam(view, i):
			return false
		}
	}
	return false
}

// isClauseKeyword reports whether token i is the keyword of a clause.
func isClauseKeyword(view snapshotView, i int) bool {
	switch view.kind(i) {
	case lexer.KwRequest, lexer.KwResponse, lexer.KwPayload:
		return true
	}
	return isAsk(view, i)
}

// isAsk reports whether token i is the `ask` of a tool. After a clause without
// its type the parser takes it for that type, and its line tells.
func isAsk(view snapshotView, i int) bool {
	if view.kind(i) != lexer.Ident || view.tokens[i].Text != lexer.KwAsk.String() {
		return view.kind(i) == lexer.KwAsk
	}
	return blockAt(view, view.cursorOn(i)) == blockTool && view.tokens[i-1].Pos.Line < view.tokens[i].Pos.Line
}

// isTypeArgPosition reports whether the cursor is in a generic or map argument
// list (`Page<|`, `map<K, |`); a touched `<` or `,` is mid.
func isTypeArgPosition(prev, mid *lexer.Token) bool {
	if mid != nil && (mid.Kind == lexer.LAngle || mid.Kind == lexer.Comma) {
		return true
	}
	return prev != nil && (prev.Kind == lexer.LAngle || prev.Kind == lexer.Comma)
}

// isFieldTypePosition reports whether the cursor is in a field's type slot
// (`name |`): prev is the name token of a parsed field.
func isFieldTypePosition(view snapshotView, c cursor) bool {
	if c.prev < 0 {
		return false
	}
	f := fieldAtCursor(view, c)
	return f != nil && f.Pos == view.tokens[c.prev].Pos
}

// isTypeParamDeclPosition reports whether the cursor is in a type parameter
// list being declared (`type Page<|`), not a generic argument (`Page<|`).
func isTypeParamDeclPosition(view snapshotView, c cursor) bool {
	i := c.prev
	if c.at >= 0 && (view.tokens[c.at].Kind == lexer.LAngle || view.tokens[c.at].Kind == lexer.Comma) {
		i = c.at
	}
	for ; i >= 2; i-- {
		switch view.tokens[i].Kind {
		case lexer.Ident, lexer.Comma:
			continue
		case lexer.LAngle:
			return view.tokens[i-1].Kind == lexer.Ident && view.tokens[i-2].Kind == lexer.KwType
		}
		return false
	}
	return false
}

// isScalarPrimitivePosition reports whether the cursor is in the primitive
// slot of `scalar Name |`.
func isScalarPrimitivePosition(view snapshotView, c cursor) bool {
	return c.prev >= 1 && view.tokens[c.prev].Kind == lexer.Ident && view.tokens[c.prev-1].Kind == lexer.KwScalar
}

// guessLevel returns the decorator site level of a `@` at the cursor: inside a
// body the level of its members, in an mcp block of the one it is on, after a
// trailing declaration's head on its line that declaration's, else that of the
// declaration below, or the file's above `package` and past the last declaration.
func guessLevel(view snapshotView, c cursor) semantic.Level {
	kw, depth := enclosingDecl(view, c.lead())
	site := declSites[view.kind(kw)]
	switch {
	case depth == 1 && site.block == blockMCP:
		return cmp.Or(decoratedMember(view, kw, c), site.member)
	case depth == 1:
		return site.member
	case depth > 1:
		return 0
	case site.trailing && view.tokens[kw].Pos.Line == c.line:
		return site.self
	}
	if below, _ := siteBelow(view, c); below.self != 0 {
		return below.self
	}
	return semantic.LvlFile
}

// decoratedMember returns the level of the member that the decorator at c, in
// the mcp block at keyword kw, is on, or 0 when none is typed below it. A blank
// line under the decorator tells that its member is still to come.
func decoratedMember(view snapshotView, kw int, c cursor) semantic.Level {
	at, _ := decoratorAtCursor(view, c)
	for _, m := range mcpBlockAt(view, kw).Methods() {
		for _, d := range m.Decorators {
			if d.Pos == view.tokens[at].Pos {
				if m.Pos.Line > c.line && blankBelow(view, c) {
					return 0
				}
				return semantic.MemberLevel(m)
			}
		}
	}
	return 0
}

// blankBelow reports whether the line under the cursor's is blank.
func blankBelow(view snapshotView, c cursor) bool {
	_, below, ok := strings.Cut(view.src[c.off:], "\n")
	line, _, _ := strings.Cut(below, "\n")
	return ok && strings.TrimSpace(line) == ""
}

// siteBelow returns the site of the first declaration after the cursor at brace
// depth 0, and whether it is an `extend`; the site is zero when `package` comes
// first, when none follows and when the cursor is inside a body. The members of
// an `extend mcp` site are those the block holds, if any.
func siteBelow(view snapshotView, c cursor) (site declSite, extend bool) {
	depth := 0
	for i := range view.outsideParens(c.off) {
		k := view.kind(i)
		switch {
		case k == lexer.LBrace:
			depth++
		case k == lexer.RBrace:
			if depth == 0 {
				return declSite{}, false
			}
			depth--
		case depth == 0 && k == lexer.KwExtend && view.kind(i+1) == lexer.KwMCP:
			site = declSites[lexer.KwMCP]
			if block := mcpBlockAt(view, i+1); block != nil {
				_, site.member = semantic.BlockLevels(block)
			}
			return site, true
		case depth == 0 && (k == lexer.KwPackage || isDeclKeyword(k)):
			return declSites[k], k == lexer.KwExtend
		}
	}
	return declSite{}, false
}

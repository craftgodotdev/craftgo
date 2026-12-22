package parser

import (
	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
)

// parseServiceDecl parses `service Name { ... }` or `mcp Name { ... }`; extend
// marks the body of an extend block. header is the line of the declaration's
// first keyword.
func (p *Parser) parseServiceDecl(decs []*ast.Decorator, doc []string, header int, extend bool) *ast.ServiceDecl {
	kw := p.advance()
	name, _ := p.expect(lexer.Ident)
	sd := &ast.ServiceDecl{Pos: kw.Pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Name: name.Text, Extend: extend, MCP: kw.Kind == lexer.KwMCP}
	rbrace := p.braced(nil, func() {
		if m := p.parseServiceMember(sd.MCP); m != nil {
			sd.Members = append(sd.Members, m)
		}
	})
	sd.EndPos = rbrace.Pos
	// Method bodies already claimed their comments, so this collects the
	// blocks between members and, as the body's first, one in the header.
	fcs := p.harvestFreeComments(header, rbrace.Pos.Line)
	sd.Members = mergeFreeComments(sd.Members, fcs, func(fc *ast.FreeComment) ast.ServiceMember { return fc })
	return sd
}

// parseExtendService parses `extend service Name { ... }` or `extend mcp Name
// { ... }`, returning nil when neither word follows `extend`.
func (p *Parser) parseExtendService(decs []*ast.Decorator, doc []string) ast.Decl {
	extend := p.advance()
	mark(&p.tokens[p.pos], lexer.KwMCP)
	if k := p.peek().Kind; k != lexer.KwService && k != lexer.KwMCP {
		p.errorf(p.peek().Pos, "expected 'service' or 'mcp' after 'extend'")
		if !p.peekIs(lexer.EOF) && !p.startsDeclaration() {
			p.skipUntil(false, p.startsDeclaration)
		}
		return nil
	}
	return p.parseServiceDecl(decs, doc, extend.Pos.Line, true)
}

// rejectMethodTypeSuffix reports and skips a `[]` or `?` after a request or
// response type.
func (p *Parser) rejectMethodTypeSuffix(slot string) {
	t := p.peek()
	if t.Kind != lexer.LBracket {
		p.rejectOptionalSuffix(slot)
		return
	}
	p.errorf(t.Pos, "%s type cannot be a bare array - wrap it in a type (e.g. `type Items { items Order[] }`) and reference that type instead", slot)
	p.advance()
	if p.peek().Kind == lexer.RBracket {
		p.advance()
	}
}

// rejectOptionalSuffix reports and skips a `?` after a clause type.
func (p *Parser) rejectOptionalSuffix(slot string) {
	t := p.peek()
	if t.Kind != lexer.Question {
		return
	}
	p.errorf(t.Pos, "%s type cannot be optional - omit the `?` (use a struct field with `?` if a nullable payload is needed)", slot)
	p.advance()
}

// parseEventPayloadSuffix parses a payload's suffix: one `[]` sets Array, and a
// second `[]` or a `?` is reported and skipped.
func (p *Parser) parseEventPayloadSuffix(pl *ast.EventPayload) {
	for p.peek().Kind == lexer.LBracket {
		t := p.advance()
		p.expect(lexer.RBracket)
		if pl.Array {
			p.errorf(t.Pos, "payload type cannot be a nested array - a payload is a type or an array of one; wrap the inner array in a type instead")
			continue
		}
		pl.Array = true
	}
	p.rejectOptionalSuffix("payload")
}

// parseServiceMember parses one method, or one tool when mcp, with its doc and
// decorators. Its keyword in upper case is reported and read as the keyword.
func (p *Parser) parseServiceMember(mcp bool) ast.ServiceMember {
	doc := p.docAbove()
	decs := p.parseDecorators()
	starts := lexer.Kind.IsVerb
	if mcp {
		mark(&p.tokens[p.pos], lexer.KwTool)
		starts = func(k lexer.Kind) bool { return k == lexer.KwTool }
	}
	t := p.peek()
	verb, ok := memberKeyword(t, mcp)
	if !ok {
		p.errorf(t.Pos, "%s", serviceMemberError(t, mcp))
		if t.Kind != lexer.RBrace && t.Kind != lexer.EOF {
			p.skipUntil(true, func() bool { return p.startsMember(mcp) || p.opensDeclaration() })
		}
		return nil
	}
	if t.Text != verb {
		what := "HTTP verbs are"
		if mcp {
			what = "`tool` is"
		}
		p.errorf(t.Pos, "%s lower case - write `%s`", what, verb)
	}
	p.claimChain(decs, t.Pos.Line)
	m := p.parseMethod(decs, doc, verb)
	p.rejectDecoratorsAfter(m.Noun(), starts)
	return m
}

// serviceMemberError is the diagnostic for a member of a service that is not a
// method, or of an mcp block that is not a tool; the words a user may take for
// one get their own.
func serviceMemberError(t lexer.Token, mcp bool) string {
	switch {
	case mcp && t.Kind.IsVerb():
		return "an mcp block holds tools only - move the HTTP method to a `service`"
	case mcp:
		return "expected `tool`, got " + t.Kind.String()
	case t.Text == ast.VerbTool:
		return "`tool` is a member of an `mcp` block; a service holds HTTP methods only"
	case t.Kind == lexer.KwEvent:
		return "`event` is a file-level declaration - move `event ... { payload ... }` out of the service body; a service holds HTTP methods only"
	case t.Kind == lexer.Ident && t.Text == "consume":
		return "a service has no `consume` member - which events a deployable listens to is Go code, written where its bus is built"
	}
	return "expected an HTTP verb, got " + t.Kind.String()
}

// memberBody is the closing brace and the comments of a method or event body.
type memberBody struct {
	Comments []*ast.FreeComment
	EndPos   ast.Pos
}

// parseMemberBody parses a `{ ... }` body. fn parses a clause starting at the
// given token and reports whether it knew it; others are reported and skipped
// to the next line. A body nothing closes ends where stop, unless nil, holds.
// A comment block below header, the keyword's line, and above the `{` is the
// body's first comment.
func (p *Parser) parseMemberBody(header int, stop func() bool, fn func(lexer.Token) bool, expected string) memberBody {
	rbrace := p.braced(stop, func() {
		if !fn(p.peek()) {
			p.errorf(p.peek().Pos, "expected %s, got %s", expected, p.peek().Kind)
			p.skipUntil(true, p.startsLine)
		}
	})
	return memberBody{
		Comments: p.harvestFreeComments(header, rbrace.Pos.Line),
		EndPos:   rbrace.Pos,
	}
}

// parseMethod parses `verb Name /path { ... }`, where the path is optional and
// a tool has none; verb is the keyword the first token spells. One starting a
// line ends a body nothing closes.
func (p *Parser) parseMethod(decs []*ast.Decorator, doc []string, verb string) *ast.Method {
	verbTok := p.advance()
	name, _ := p.expect(lexer.Ident)
	m := &ast.Method{Pos: verbTok.Pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Verb: verb, Name: name.Text}
	mcp := verb == ast.VerbTool
	if slash := p.peek(); slash.Kind == lexer.Slash {
		m.Path = p.parsePath()
		if mcp {
			m.Path = nil
			p.errorf(slash.Pos, "a tool has no path - a client calls it by its name")
		}
	}
	body := p.parseMemberBody(verbTok.Pos.Line, func() bool { return p.startsMember(mcp) }, func(tok lexer.Token) bool {
		switch tok.Kind {
		case lexer.KwRequest:
			kw := p.advance()
			if m.Request != nil {
				p.errorf(kw.Pos, "duplicate request clause in %s %q", m.Noun(), m.Name)
			}
			m.Request = p.parseNamedTypeRef()
			p.rejectMethodTypeSuffix("request")
		case lexer.KwResponse:
			kw := p.advance()
			if m.Response != nil {
				p.errorf(kw.Pos, "duplicate response clause in %s %q", m.Noun(), m.Name)
			}
			mr := &ast.MethodResponse{Pos: p.peek().Pos}
			mr.Type = p.parseNamedTypeRef()
			m.Response = mr
			p.rejectMethodTypeSuffix("response")
		default:
			return false
		}
		return true
	}, "request or response in "+m.Noun()+" body")
	m.BodyComments, m.EndPos = body.Comments, body.EndPos
	return m
}

// parseEventDecl parses `event Name { payload Type }`; Type may carry one `[]`.
func (p *Parser) parseEventDecl(decs []*ast.Decorator, doc []string) *ast.EventDecl {
	t := p.advance()
	name, _ := p.expect(lexer.Ident)
	e := &ast.EventDecl{Pos: t.Pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Name: name.Text}
	body := p.parseMemberBody(t.Pos.Line, nil, func(tok lexer.Token) bool {
		if tok.Kind != lexer.KwPayload {
			return false
		}
		kw := p.advance()
		if e.Payload != nil {
			p.errorf(kw.Pos, "duplicate payload clause in event %q", e.Name)
		}
		e.Payload = &ast.EventPayload{Pos: p.peek().Pos, Type: p.parseNamedTypeRef()}
		p.parseEventPayloadSuffix(e.Payload)
		return true
	}, "payload in event body")
	e.BodyComments, e.EndPos = body.Comments, body.EndPos
	return e
}

// parsePath parses a route such as `/api-v1/users/{id}`. A segment is a
// PathWord, or a `{word}` parameter whose word may be a reserved word.
func (p *Parser) parsePath() *ast.Path {
	pos := p.peek().Pos
	path := &ast.Path{Pos: pos}
	for p.peek().Kind == lexer.Slash {
		slash := p.advance()
		segPos := p.peek().Pos
		// Only `{ word }` is a parameter; no valid method body has that shape.
		if p.peek().Kind == lexer.LBrace &&
			isPathWordToken(p.peekAt(1).Kind) &&
			p.peekAt(2).Kind == lexer.RBrace {
			p.advance()
			nameTok := p.advance()
			p.expect(lexer.RBrace)
			path.Segments = append(path.Segments, &ast.PathSegment{Pos: segPos, Param: true, Literal: nameTok.Text})
			continue
		}
		if p.peek().Kind == lexer.PathWord {
			path.Segments = append(path.Segments, &ast.PathSegment{Pos: segPos, Literal: p.advance().Text})
			continue
		}
		// `//` and a trailing `/` are errors, since a mux pattern ending in `/`
		// matches a whole subtree; a lone `/` is the root path.
		if p.peek().Kind == lexer.Slash {
			p.errorf(slash.Pos, "empty path segment ('//')")
			continue
		}
		if len(path.Segments) > 0 {
			p.errorf(segPos, "path ends with '/'")
			break
		}
		path.Segments = append(path.Segments, &ast.PathSegment{Pos: segPos, Literal: ""})
		break
	}
	return path
}

// isPathWordToken reports whether k spells a path parameter's name: an
// identifier or a reserved word.
func isPathWordToken(k lexer.Kind) bool {
	return k == lexer.Ident || k.IsKeyword()
}

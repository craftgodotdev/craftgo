package parser

import (
	"slices"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/errcat"
	"github.com/craftgodotdev/craftgo/internal/lexer"
)

// parsePackage parses `package name`, taking the comment above as its Doc.
func (p *Parser) parsePackage() *ast.PackageDecl {
	pkgTok := p.advance()
	p.claimDoc(pkgTok)
	name, _ := p.expect(lexer.Ident)
	return &ast.PackageDecl{Pos: name.Pos, Doc: pkgTok.Doc, Name: name.Text}
}

// parseTopLevelWith parses one declaration, prefixing its decorators with
// extra, whose doc is the file's LeadingDoc. The declaration's doc is the
// comment above its own decorators, then the one right above its keyword,
// which also stays in the chain.
func (p *Parser) parseTopLevelWith(extra []*ast.Decorator) ast.Decl {
	var doc []string
	if len(extra) == 0 {
		doc = p.docAbove()
	}
	decs := append([]*ast.Decorator{}, extra...)
	decs = append(decs, p.parseDecorators()...)
	mark(&p.tokens[p.pos], lexer.KwMCP)
	t := p.peek()
	p.claimChain(decs, t.Pos.Line)
	if len(decs) > 0 {
		doc = slices.Concat(doc, t.Doc)
	}
	switch t.Kind {
	case lexer.KwType:
		return p.parseTypeDecl(decs, doc)
	case lexer.KwEnum:
		return p.parseEnumDecl(decs, doc)
	case lexer.KwError:
		return p.parseErrorDecl(decs, doc)
	case lexer.KwScalar:
		return p.parseScalarDecl(decs, doc)
	case lexer.KwMiddleware:
		return p.parseMiddlewareDecl(decs, doc)
	case lexer.KwEvent:
		return p.parseEventDecl(decs, doc)
	case lexer.KwService, lexer.KwMCP:
		return p.parseServiceDecl(decs, doc, t.Pos.Line, false)
	case lexer.KwExtend:
		return p.parseExtendService(decs, doc)
	case lexer.EOF:
		if len(decs) > 0 {
			p.errorf(decs[0].Pos, "decorators without a declaration to attach to")
		}
		return nil
	}
	switch _, member := lexer.LookupMCPMember(t.Text); {
	case t.Kind == lexer.Ident && t.Text == "import":
		p.errorf(t.Pos, "`import` was removed - reference another package's declaration as `pkg.Type`; delete this line")
		p.skipLine()
		return nil
	case t.Kind == lexer.Ident && t.Text == "consume":
		p.errorf(t.Pos, "there is no `consume` declaration - which events a deployable listens to is Go code, written where its bus is built")
	case member:
		p.errorf(t.Pos, "`%s` is a member of an `mcp` block - write it inside `mcp Name { ... }`", t.Text)
	case t.Kind == lexer.Ident:
		p.errorf(t.Pos, "%s", unknownKeyword(t.Text))
	default:
		p.errorf(t.Pos, "expected declaration, got %s", t.Kind)
	}
	p.skipUntil(false, p.startsDeclaration)
	return nil
}

// skipLine consumes the current token and the rest of its line.
func (p *Parser) skipLine() {
	line := p.peek().Pos.Line
	for !p.peekIs(lexer.EOF) && p.peek().Pos.Line == line {
		p.advance()
	}
}

// startsDecl reports whether k is a keyword [Parser.parseTopLevelWith] parses
// a declaration from.
func startsDecl(k lexer.Kind) bool {
	switch k {
	case lexer.KwType, lexer.KwEnum, lexer.KwError, lexer.KwScalar, lexer.KwMiddleware, lexer.KwEvent, lexer.KwService, lexer.KwMCP, lexer.KwExtend:
		return true
	}
	return false
}

// parseEnumDecl parses `enum Name { ... }`, accepting any mix of value kinds.
func (p *Parser) parseEnumDecl(decs []*ast.Decorator, doc []string) *ast.EnumDecl {
	pos := p.advance().Pos
	name, _ := p.expect(lexer.Ident)
	ed := &ast.EnumDecl{Pos: pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Name: name.Text}
	rbrace := p.braced(nil, func() {
		if v := p.parseEnumValue(); v != nil {
			ed.Members = append(ed.Members, v)
		}
	})
	ed.EndPos = rbrace.Pos
	// A comment block in the header, above the `{`, opens the body.
	fcs := p.harvestFreeComments(pos.Line, rbrace.Pos.Line)
	ed.Members = mergeFreeComments(ed.Members, fcs, func(fc *ast.FreeComment) ast.EnumMember { return fc })
	return ed
}

// parseEnumValue parses `Name` or `Name = literal` with the decorators above
// it and those on the line it ends on.
func (p *Parser) parseEnumValue() *ast.EnumValue {
	// An `@` before `Name =` is a stray one, and the value after it still counts.
	if p.peekIs(lexer.At) && p.peekAt(2).Kind == lexer.Equal {
		p.errorf(p.peek().Pos, "expected enum value name, got %s", lexer.At)
		p.advance()
	}
	doc, decs, t := p.memberHead()
	if len(decs) > 0 && (t.Kind == lexer.RBrace || t.Kind == lexer.EOF) {
		p.danglingDecorators(decs, "enum value")
		return nil
	}
	if t.Kind == lexer.RBrace {
		return nil
	}
	// A reserved word is a value name here.
	if t.Kind != lexer.Ident && !t.Kind.IsKeyword() {
		p.errorf(t.Pos, "expected enum value name, got %s", t.Kind)
		if t.Kind != lexer.EOF {
			p.skipUntil(true, p.startsLine)
		}
		return nil
	}
	p.advance()
	v := &ast.EnumValue{Pos: t.Pos, Doc: doc, Name: t.Text, Kind: ast.EnumBare, Decorators: decs}
	if p.peek().Kind == lexer.Equal {
		p.advance()
		switch p.peek().Kind {
		case lexer.Int:
			tok := p.advance()
			v.IntValue = p.signedInt(tok.Pos, tok, false)
			v.Kind = ast.EnumInt
		case lexer.String:
			tok := p.advance()
			v.StrValue = unquote(tok)
			v.StrText = tok.Text
			v.Kind = ast.EnumString
		case lexer.Dash:
			// `Name = -1`: the sign and the integer are one value.
			dash := p.advance()
			if p.peek().Kind != lexer.Int {
				p.errorf(p.peek().Pos, "expected integer after '-' in enum value")
				break
			}
			v.IntValue = p.signedInt(dash.Pos, p.advance(), true)
			v.Kind = ast.EnumInt
		default:
			p.errorf(p.peek().Pos, "expected int or string for enum value")
		}
	}
	v.Decorators = append(v.Decorators, p.decoratorsOnLine(p.tokens[p.pos-1].Pos.Line)...)
	return v
}

// parseErrorDecl parses `error Category Name` with an optional `{ ... }` body;
// Category must be one of [errcat.Categories].
func (p *Parser) parseErrorDecl(decs []*ast.Decorator, doc []string) *ast.ErrorDecl {
	pos := p.advance().Pos
	cat, _ := p.expect(lexer.Ident)
	if cat.Text != "" && !errcat.IsCategory(cat.Text) {
		p.errorf(cat.Pos, "unknown error category %q", cat.Text)
	}
	name, _ := p.expect(lexer.Ident)
	ed := &ast.ErrorDecl{Pos: pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Category: cat.Text, Name: name.Text}
	if p.peek().Kind == lexer.LBrace {
		ed.HasBody = true
		body, rbrace := p.parseTypeBody(pos.Line)
		ed.Body, ed.EndPos = body, rbrace.Pos
	}
	return ed
}

// parseScalarDecl parses `scalar Name primitive` and the decorators after it.
func (p *Parser) parseScalarDecl(decs []*ast.Decorator, doc []string) *ast.ScalarDecl {
	pos := p.advance().Pos
	name, _ := p.expect(lexer.Ident)
	prim, _ := p.expect(lexer.Ident)
	sd := &ast.ScalarDecl{Pos: pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Name: name.Text, Primitive: prim.Text}
	// The decorators on the primitive's line trail the scalar; one on a line of
	// its own starts the next declaration's chain.
	sd.Decorators = append(sd.Decorators, p.decoratorsOnLine(prim.Pos.Line)...)
	return sd
}

// parseMiddlewareDecl parses `middleware Name`; a parameter list after the
// name is reported and skipped.
func (p *Parser) parseMiddlewareDecl(decs []*ast.Decorator, doc []string) *ast.MiddlewareDecl {
	pos := p.advance().Pos
	name, _ := p.expect(lexer.Ident)
	md := &ast.MiddlewareDecl{Pos: pos, NamePos: name.Pos, Decorators: decs, Doc: doc, Name: name.Text}
	if p.peek().Kind == lexer.LParen {
		p.errorf(p.peek().Pos, "middleware declaration takes no parameters - configuration lives in the generated impl file, not the DSL")
		p.skipParens()
	}
	return md
}

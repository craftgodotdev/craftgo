package format

import (
	"strconv"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

func (p *Printer) TypeDecl(d *ast.TypeDecl) {
	p.comments(memberStartLine(d.Pos.Line, d.Decorators, 0), p.docAboveDecorators(d.Doc, d.Decorators, d.Pos.Line))
	p.declDecorators(d.Decorators, d.Pos.Line)
	p.line(d.Pos.Line)
	p.write("type")
	last := p.header(d.Pos, d.Name)
	if len(d.TypeParams) > 0 {
		lt := p.src.after(d.NamePos, 1)
		items := make([]listItem, len(d.TypeParams))
		for i, name := range d.TypeParams {
			line := p.src.after(lt.Pos, 1+2*i).Pos.Line
			items[i] = listItem{first: line, last: line, print: func() { p.write(name) }}
		}
		last = p.src.closeLine(lt.Pos)
		p.list(lt.Pos.Line, last, "<", items, ">", true)
	}
	p.openBrace(last, d.EndPos)
	p.endCode()
	p.depth++
	p.printTypeBody(d.Body)
	p.depth--
	p.closeBrace(d.EndPos.Line)
}

// closeBrace prints the `}` on source line src.
func (p *Printer) closeBrace(src int) {
	p.line(src)
	p.write("}")
	p.endCode()
}

// printTypeBody prints body with fields aligned in name and type columns,
// keeping one blank line wherever the source had blank lines.
func (p *Printer) printTypeBody(body []ast.TypeMember) {
	maxName, maxType := 0, 0
	typeStr := make(map[*ast.Field]string, len(body))
	for _, m := range body {
		if f, ok := m.(*ast.Field); ok {
			if n := len(f.Name); n > maxName {
				maxName = n
			}
			ts := f.Type.String()
			if semantic.DefaultNeedsOptional(f) {
				ts += "?"
			}
			typeStr[f] = ts
			if n := len(ts); n > maxType && !p.commentedType(f.Type) {
				maxType = n
			}
		}
	}
	prevEnd := 0
	for _, m := range body {
		switch v := m.(type) {
		case *ast.Field:
			p.blankBetween(prevEnd, p.docStartLine(v.Pos.Line, v.Decorators, v.Doc))
			p.alignedField(v, maxName, maxType, typeStr[v])
			prevEnd = p.src.memberEndLine(p.src.typeEnd(v.Type), v.Decorators)
		case *ast.Mixin:
			p.blankBetween(prevEnd, v.Pos.Line-len(v.Doc))
			p.comments(v.Pos.Line, v.Doc)
			p.line(v.Pos.Line)
			p.NamedTypeRef(v.Ref)
			p.endCode()
			prevEnd = p.src.namedEnd(v.Ref).Pos.Line
		case *ast.FreeComment:
			p.blankBetween(prevEnd, v.Pos.Line)
			p.printFreeComment(v)
			prevEnd = v.Pos.Line + len(v.Text) - 1
		}
	}
}

// blankBetween writes one blank line where [Printer.blankBefore] puts one; a
// zero line (first member, or no position) writes none.
func (p *Printer) blankBetween(prevEnd, start int) {
	if p.blankBefore(prevEnd, start) {
		p.blank(start)
	}
}

// memberStartLine returns the first source line of a member: its first
// decorator's line when that is above pos, less the doc lines.
func memberStartLine(pos int, decs []*ast.Decorator, docLen int) int {
	if len(decs) > 0 && decs[0].Pos.Line > 0 && decs[0].Pos.Line < pos {
		pos = decs[0].Pos.Line
	}
	return pos - docLen
}

// docStartLine returns the first source line of a member whose name or
// keyword is on line pos, its doc above its decorators included.
func (p *Printer) docStartLine(pos int, decs []*ast.Decorator, doc []string) int {
	return memberStartLine(pos, decs, len(p.docAboveDecorators(doc, decs, pos)))
}

// leadingDecorators prints the doc of a member whose name or keyword is on
// source line pos and the decorators of decs above that line, one per line,
// and returns the others, which go on its line.
func (p *Printer) leadingDecorators(pos int, decs []*ast.Decorator, doc []string) []*ast.Decorator {
	lead := leadingChain(decs, pos)
	p.comments(memberStartLine(pos, decs, 0), p.docAboveDecorators(doc, lead, pos))
	p.declDecorators(lead, pos)
	return decs[len(lead):]
}

// alignedField prints f's doc and the decorators above it, then f padded to
// the maxName and maxType columns with the decorators on its line, ts its
// type. A type with a comment among its arguments keeps its lines and sets no
// column.
func (p *Printer) alignedField(f *ast.Field, maxName, maxType int, ts string) {
	decs := p.leadingDecorators(f.Pos.Line, f.Decorators, f.Doc)
	p.line(f.Pos.Line)
	p.write(f.Name)
	p.write(strings.Repeat(" ", maxName-len(f.Name)+1))
	if !p.commentedType(f.Type) {
		p.write(ts)
		p.trailingDecorators(decs, strings.Repeat(" ", maxType-len(ts)+1))
		p.endCode()
		return
	}
	p.TypeRef(f.Type)
	if semantic.DefaultNeedsOptional(f) {
		p.write("?")
	}
	p.trailingDecorators(decs, " ")
	p.endCode()
}

// commentedType reports whether a comment sits among the arguments of t,
// which then keep their lines.
func (p *Printer) commentedType(t *ast.TypeRef) bool {
	first, last := t.Pos.Line, p.src.typeEnd(t).Pos.Line
	return last > first && (p.trailingBefore(first, last) || p.argCommentBetween(first, last))
}

// inlineDecorators writes decs on the current line, separated by spaces.
func (p *Printer) inlineDecorators(decs []*ast.Decorator) {
	for i, d := range decs {
		if i > 0 {
			p.write(" ")
		}
		p.Decorator(d)
	}
}

func (p *Printer) EnumDecl(d *ast.EnumDecl) {
	p.comments(memberStartLine(d.Pos.Line, d.Decorators, 0), p.docAboveDecorators(d.Doc, d.Decorators, d.Pos.Line))
	p.declDecorators(d.Decorators, d.Pos.Line)
	p.line(d.Pos.Line)
	p.write("enum")
	p.openBrace(p.header(d.Pos, d.Name), d.EndPos)
	p.endCode()
	p.depth++
	maxName := 0
	for _, m := range d.Members {
		if v, ok := m.(*ast.EnumValue); ok {
			if v.Kind != ast.EnumBare && len(v.Name) > maxName {
				maxName = len(v.Name)
			}
		}
	}
	prevEnd := 0
	for _, m := range d.Members {
		switch v := m.(type) {
		case *ast.EnumValue:
			p.blankBetween(prevEnd, p.docStartLine(v.Pos.Line, v.Decorators, v.Doc))
			p.EnumValue(v, maxName)
			prevEnd = p.src.memberEndLine(p.src.valueEnd(v), v.Decorators)
		case *ast.FreeComment:
			p.blankBetween(prevEnd, v.Pos.Line)
			p.printFreeComment(v)
			prevEnd = v.Pos.Line + len(v.Text) - 1
		}
	}
	p.depth--
	p.closeBrace(d.EndPos.Line)
}

func (p *Printer) EnumValue(v *ast.EnumValue, maxName int) {
	decs := p.leadingDecorators(v.Pos.Line, v.Decorators, v.Doc)
	p.line(v.Pos.Line)
	p.write(v.Name)
	switch v.Kind {
	case ast.EnumInt:
		p.write(strings.Repeat(" ", maxName-len(v.Name)+1))
		p.write("= ")
		p.write(strconv.FormatInt(v.IntValue, 10))
	case ast.EnumString:
		p.write(strings.Repeat(" ", maxName-len(v.Name)+1))
		p.write("= ")
		p.write(v.StrText)
	}
	p.trailingDecorators(decs, " ")
	p.endCode()
}

func (p *Printer) ErrorDecl(d *ast.ErrorDecl) {
	p.comments(memberStartLine(d.Pos.Line, d.Decorators, 0), p.docAboveDecorators(d.Doc, d.Decorators, d.Pos.Line))
	p.declDecorators(d.Decorators, d.Pos.Line)
	p.line(d.Pos.Line)
	p.write("error")
	last := p.header(d.Pos, d.Category, d.Name)
	if !d.HasBody {
		p.endCode()
		return
	}
	p.openBrace(last, d.EndPos)
	p.endCode()
	p.depth++
	p.printTypeBody(d.Body)
	p.depth--
	p.closeBrace(d.EndPos.Line)
}

// ScalarDecl prints the decorators above `scalar Name primitive`, then the
// declaration with the decorators on its line.
func (p *Printer) ScalarDecl(d *ast.ScalarDecl) {
	decs := p.leadingDecorators(d.Pos.Line, d.Decorators, d.Doc)
	p.line(d.Pos.Line)
	p.write("scalar")
	p.header(d.Pos, d.Name, d.Primitive)
	p.trailingDecorators(decs, " ")
	p.endCode()
}

func (p *Printer) MiddlewareDecl(d *ast.MiddlewareDecl) {
	p.comments(memberStartLine(d.Pos.Line, d.Decorators, 0), p.docAboveDecorators(d.Doc, d.Decorators, d.Pos.Line))
	p.declDecorators(d.Decorators, d.Pos.Line)
	p.line(d.Pos.Line)
	p.write("middleware")
	p.header(d.Pos, d.Name)
	p.endCode()
}

func (p *Printer) ServiceDecl(d *ast.ServiceDecl) {
	kw := p.src.keyword(d)
	p.comments(memberStartLine(kw.Line, d.Decorators, 0), p.docAboveDecorators(d.Doc, d.Decorators, kw.Line))
	p.declDecorators(d.Decorators, kw.Line)
	p.line(kw.Line)
	var last int
	if d.Extend {
		p.write("extend")
		last = p.header(kw, d.Keyword(), d.Name)
	} else {
		p.write(d.Keyword())
		last = p.header(kw, d.Name)
	}
	p.openBrace(last, d.EndPos)
	p.endCode()
	p.depth++
	printedAny := false
	prevEnd := 0
	for _, member := range d.Members {
		switch v := member.(type) {
		case *ast.Method:
			p.serviceMemberGap(printedAny, prevEnd, memberStartLine(v.Pos.Line, v.Decorators, len(v.Doc)))
			p.Method(v)
			printedAny, prevEnd = true, endOrStart(v.EndPos.Line, v.Pos.Line)
		case *ast.FreeComment:
			p.serviceMemberGap(printedAny, prevEnd, v.Pos.Line)
			p.printFreeComment(v)
			printedAny = true
			prevEnd = v.Pos.Line + len(v.Text) - 1
		}
	}
	p.depth--
	p.closeBrace(d.EndPos.Line)
}

// serviceMemberGap separates service members as the source did, or by one
// blank line when positions are missing.
func (p *Printer) serviceMemberGap(printedAny bool, prevEnd, start int) {
	if !printedAny {
		return
	}
	if prevEnd > 0 && start > 0 {
		p.blankBetween(prevEnd, start)
		return
	}
	p.blank(start)
}

// endOrStart returns end, or start when end is 0 (no closing-brace position).
func endOrStart(end, start int) int {
	if end == 0 {
		return start
	}
	return end
}

// memberClause is one `<keyword> <type>` line of a method or event body;
// keyword carries the padding that aligns the type column.
type memberClause struct {
	keyword string
	line    int
	ref     *ast.NamedTypeRef
	array   bool // an event payload's `[]` suffix
}

// memberBody prints a method or event body closed at end, below a header
// whose last word is on source line last: clauses and free comments in source
// order, then the closing brace; an empty body prints as `{}` unless a comment
// trails one of its lines above the `}`.
func (p *Printer) memberBody(last int, clauses []memberClause, comments []*ast.FreeComment, endPos ast.Pos) {
	end := endPos.Line
	if len(clauses) == 0 && len(comments) == 0 && !p.trailingBefore(0, end) {
		p.openBrace(last, endPos)
		p.write("}")
		p.endCode()
		return
	}
	p.openBrace(last, endPos)
	p.endCode()
	p.depth++
	prevEnd := 0
	flushBefore := func(line int) {
		for len(comments) > 0 && (line == 0 || comments[0].Pos.Line < line) {
			c := comments[0]
			p.blankBetween(prevEnd, c.Pos.Line)
			p.printFreeComment(c)
			prevEnd = c.Pos.Line + len(c.Text) - 1
			comments = comments[1:]
		}
	}
	for _, cl := range clauses {
		flushBefore(cl.line)
		p.blankBetween(prevEnd, cl.line)
		p.line(cl.line)
		p.write(cl.keyword)
		p.NamedTypeRef(cl.ref)
		if cl.array {
			p.write("[]")
		}
		p.endCode()
		prevEnd = p.src.clauseEnd(cl.ref, cl.array).Pos.Line
	}
	flushBefore(0)
	p.depth--
	p.closeBrace(end)
}

func (p *Printer) Method(m *ast.Method) {
	p.comments(memberStartLine(m.Pos.Line, m.Decorators, 0), m.Doc)
	p.declDecorators(m.Decorators, m.Pos.Line)
	p.line(m.Pos.Line)
	p.write(m.Verb)
	words := []string{m.Name}
	if m.Path != nil {
		words = append(words, route.PathString(m.Path))
	}
	last := p.header(m.Pos, words...)
	var clauses []memberClause
	if m.Request != nil {
		clauses = append(clauses, memberClause{keyword: "request  ", line: m.Request.Pos.Line, ref: m.Request})
	}
	if m.Response != nil {
		clauses = append(clauses, memberClause{keyword: "response ", line: m.Response.Pos.Line, ref: m.Response.Type})
	}
	p.memberBody(last, clauses, m.BodyComments, m.EndPos)
}

func (p *Printer) EventDecl(e *ast.EventDecl) {
	p.comments(memberStartLine(e.Pos.Line, e.Decorators, 0), p.docAboveDecorators(e.Doc, e.Decorators, e.Pos.Line))
	p.declDecorators(e.Decorators, e.Pos.Line)
	p.line(e.Pos.Line)
	p.write("event")
	last := p.header(e.Pos, e.Name)
	var clauses []memberClause
	if e.Payload != nil {
		clauses = append(clauses, memberClause{keyword: "payload ", line: e.Payload.Pos.Line, ref: e.Payload.Type, array: e.Payload.Array})
	}
	p.memberBody(last, clauses, e.BodyComments, e.EndPos)
}

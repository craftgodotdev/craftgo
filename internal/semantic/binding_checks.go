package semantic

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/prims"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// Binding-type diagnostic messages.
const (
	msgBindPath        = "field %s.%s: @path requires a non-optional, non-array string/bool/int*/uint*/float* field (or a scalar/enum wrapping one) - got %s"
	msgBindWire        = "field %s.%s: @%s requires string/bool/int*/uint*/float*, a scalar/enum wrapping one of those, or an array of those (no maps, structs, or generic instantiations) - got %s"
	msgBindCookieArray = "field %s.%s: @cookie cannot bind to an array - cookies carry a single value per name"
	msgBindForm        = "field %s.%s: @form requires `file` or string/bool/int*/uint*/float*, a scalar/enum wrapping one of those, or a single-level array of those, `file[]` included (no maps, structs, or nested arrays) - got %s"
)

// checkBindingFieldType rejects a wire binding whose field type the binder
// cannot fill, `@nullable` on any wire binding, and `@default` on `@path`.
// A field typed by one of typeParams, the declaration's type parameters, is
// checked where the type is instantiated.
func (a *analyzer) checkBindingFieldType(parent string, f *ast.Field, typeParams []string) {
	kind, _ := wire.BindingKind(f.Decorators)
	if f.Type == nil || !kind.IsParam() {
		return
	}
	d := ast.FindDecorator(f.Decorators, kind.String())
	switch {
	case ast.HasDecorator(f.Decorators, "nullable"):
		a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDecoratorConflict,
			"@nullable cannot be combined with @%s: a wire parameter is a string with no JSON-null form. Use `?` to make the parameter optional.",
			d.Name)
	case kind == wire.BindPath && ast.HasDecorator(f.Decorators, "default"):
		a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDecoratorConflict,
			"@default cannot be combined with @path: a path segment is always supplied for a matched route, so the default can never apply - drop it.")
	case typeParamNamed(f.Type, typeParams):
	default:
		if msg := a.proj.wireTypeFault(parent, a.pkg.Name, f, kind); msg != "" {
			a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeBindingType, "%s", msg)
		}
	}
}

// checkWireNameTag rejects a backtick in the wire name of a path, query,
// header or cookie field: the name goes into the generated struct tag, a Go
// raw string, which a backtick would end.
func (a *analyzer) checkWireNameTag(parent string, f *ast.Field) {
	kind, ok := wire.NonBodyBindingKind(f)
	if !ok {
		return
	}
	if name := wire.WireName(f, kind); strings.Contains(name, "`") {
		d := ast.FindDecorator(f.Decorators, kind.String())
		a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDecoratorArgValue,
			"field %s.%s: @%s(%q) holds a backtick, which the generated struct tag, a Go raw string, cannot hold - rename the %s",
			parent, f.Name, kind, name, kind)
	}
}

// wireTypeFault says why field f of parent, whose type package home spells,
// cannot ride binding kind, or returns "".
func (p *Project) wireTypeFault(parent, home string, f *ast.Field, kind wire.Binding) string {
	t := f.Type
	switch {
	case t.ArrayDepth > 1 && (kind == wire.BindQuery || kind == wire.BindHeader || kind == wire.BindForm):
		return fmt.Sprintf("field %s.%s: @%s cannot bind to a multi-dimensional array - a wire parameter carries repeated single values (`?x=1&x=2`), which has no nested form. Move the field to the JSON body or flatten to a single-level array.",
			parent, f.Name, kind)
	case kind == wire.BindPath && !p.pathBindable(home, t):
		return fmt.Sprintf(msgBindPath, parent, f.Name, t)
	case kind == wire.BindCookie && t.Array:
		return fmt.Sprintf(msgBindCookieArray, parent, f.Name)
	case kind == wire.BindCookie && isCookieTypeRef(t):
		return ""
	case (kind == wire.BindQuery || kind == wire.BindHeader || kind == wire.BindCookie) && !p.wireBindable(home, t):
		return fmt.Sprintf(msgBindWire, parent, f.Name, kind, t)
	case kind == wire.BindForm && !p.formBindable(home, t):
		return fmt.Sprintf(msgBindForm, parent, f.Name, t)
	}
	return ""
}

// TypeParamValue reports whether t is a bare value of one of typeParams,
// `T` or `T?`: no array or map of it.
func TypeParamValue(t *ast.TypeRef, typeParams []string) bool {
	return t != nil && !t.Array && typeParamNamed(t, typeParams)
}

// typeParamNamed reports whether t names one of typeParams, whatever its
// suffixes.
func typeParamNamed(t *ast.TypeRef, typeParams []string) bool {
	return t.Map == nil && t.Named != nil && t.Named.Name != nil && len(t.Named.Name.Parts) == 1 &&
		slices.Contains(typeParams, t.Named.Name.Parts[0])
}

// checkTypeParamWireBindings rejects, at each request, response or error
// mixin that instantiates a type, a wire-bound field typed by one of the
// type's parameters whose argument cannot ride the binding. An
// argument a mixin of this package's design writes is reported once, at
// that mixin. Of an mcp block it checks the resources: a tool binds nothing, and
// [Project.argumentFault] has the rule on what a prompt does.
func (a *analyzer) checkTypeParamWireBindings() {
	reported := map[string]bool{}
	for _, si := range a.pkg.httpServices() {
		for _, m := range si.Methods {
			rawReq, rawResp := wire.RawSides(si.Decorators(m))
			if m.Request != nil {
				a.checkInstanceWireBindings(m.Request, m.Request.Pos, false, rawReq, reported)
			}
			if m.Response != nil {
				a.checkInstanceWireBindings(m.Response.Type, m.Response.Pos, true, rawResp, reported)
			}
		}
	}
	for _, si := range a.pkg.blocks(true) {
		for _, m := range si.Methods {
			if m.Verb == ast.VerbResource && m.Request != nil {
				a.checkInstanceWireBindings(m.Request, m.Request.Pos, false, false, reported)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.pkg.Errors)) {
		for _, member := range a.pkg.Errors[name].Body {
			if mx, ok := member.(*ast.Mixin); ok {
				a.checkInstanceWireBindings(mx.Ref, mx.Pos, true, false, reported)
			}
		}
	}
}

// checkInstanceWireBindings reports each wire-bound field of the type ref
// names, typed by a type parameter, whose argument cannot ride the binding:
// at pos, or at the mixin of this package that fixes the argument,
// unless reported holds the same diagnostic. raw says logic reads or writes
// the headers, so no generated binding holds the value. An argument naming no
// type is left to the reference check, and one holding a `file` to
// [analyzer.checkFilePosition] when fileReported says it reports every `file`
// at pos.
func (a *analyzer) checkInstanceWireBindings(ref *ast.NamedTypeRef, pos lexer.Position, fileReported, raw bool, reported map[string]bool) {
	view, fields, ok := a.instanceFields(ref)
	if !ok {
		return
	}
	for _, ff := range fields {
		kind, _ := wire.BindingKind(ff.Field.Decorators)
		if !ff.paramTyped || !kind.IsParam() {
			continue
		}
		if a.proj.namesNoType(view, ff.Field.Type) || (fileReported && holdsFile(ff.Field.Type)) {
			continue
		}
		instance, at := ref.String(), pos
		if o := ff.origin; o != nil && o.home == a.pkg.Name {
			instance, at = o.mixin.Ref.String(), o.mixin.Pos
		}
		msg := a.proj.wireTypeFault(instance, view, ff.Field, kind)
		if msg == "" && ff.sliceBehindPointer() && !raw {
			msg = fmt.Sprintf("field %s.%s: @%s rides an optional type parameter over an array, whose Go value is a pointer to a slice no %s binding reads or writes - drop the `?` from the type parameter (an array is already nilable)",
				instance, ff.Field.Name, kind, kind)
		}
		if key := at.String() + " " + msg; msg != "" && !reported[key] {
			reported[key] = true
			a.diag(at, at, lexer.SeverityError, CodeBindingType, "%s", msg)
		}
	}
}

// pathBindable reports whether t, as package home spells it, can bind a
// route variable: a wire-bindable type that is neither optional nor an array.
func (p *Project) pathBindable(home string, t *ast.TypeRef) bool {
	if t == nil || t.Optional || t.Array {
		return false
	}
	return p.wireBindable(home, t)
}

// wireBindable reports whether t, as package home spells it, can bind to a
// query, header or cookie: a parseable primitive, a scalar or enum over one,
// or a 1-D array of them.
func (p *Project) wireBindable(home string, t *ast.TypeRef) bool {
	if t == nil || t.Named == nil || t.Named.Name == nil || len(t.Named.Args) > 0 || t.ArrayDepth > 1 {
		return false
	}
	switch rt := p.elemFacts(home, t); rt.Category {
	case CatPrimitive, CatScalar:
		return prims.IsWireParseable(rt.ResolvedPrim)
	case CatEnum:
		return true
	}
	return false
}

// formBindable reports whether t, as package home spells it, can bind to
// `@form`: a wire-bindable type, a `file`, or a 1-D `file[]`.
func (p *Project) formBindable(home string, t *ast.TypeRef) bool {
	if t == nil || t.Named == nil {
		return false
	}
	if p.elemFacts(home, t).Category == CatFile {
		return t.ArrayDepth <= 1
	}
	return p.wireBindable(home, t)
}

// namesNoType reports whether t, as package home spells it, names a type
// that neither a built-in nor a declaration provides, through map keys and
// values and generic arguments.
func (p *Project) namesNoType(home string, t *ast.TypeRef) bool {
	missing := false
	t.WalkNamedRefs(func(n *ast.NamedTypeRef) {
		if n.Name == nil || prims.Is(n.Name.String()) {
			return
		}
		if pkg, sym := p.resolve(home, n.Name); pkg == nil || pkg.Decl(sym, TypeRefDecls) == nil {
			missing = true
		}
	})
	return missing
}

// elemFacts resolves t in home, or the element of t when t is an array.
func (p *Project) elemFacts(home string, t *ast.TypeRef) ResolvedField {
	if t.Array {
		t = t.ElemTypeRef()
	}
	return resolveTypeRef(t, false, p.Packages[home], p)
}

// checkSingleBinding rejects every binding decorator on f after the first.
func (a *analyzer) checkSingleBinding(parent string, f *ast.Field) {
	first := ""
	var firstPos lexer.Position
	for _, d := range f.Decorators {
		if !wire.IsBindingName(d.Name) {
			continue
		}
		if first == "" {
			first = d.Name
			firstPos = d.Pos
			continue
		}
		diag := a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeBindingConflict,
			"field %s.%s: @%s conflicts with @%s (a field must have at most one binding)",
			parent, f.Name, d.Name, first)
		diag.Related = related(firstPos, "first binding here")
	}
}

// wireKey is a binding and a canonical wire name, which two fields must not share.
type wireKey struct {
	binding wire.Binding
	name    string
}

// checkDuplicateWireNames rejects two explicitly bound fields of a body, mixins
// included, with one binding kind and wire name; header names ignore case.
func (a *analyzer) checkDuplicateWireNames(parent string, members []ast.TypeMember) {
	fields, _ := a.proj.flattenFields(a.pkg.Name, a.pkg.Name, members, nil, nil, nil)
	seen := map[wireKey]FlatField{}
	for _, ff := range fields {
		f := ff.Field
		kind, name, bound := wireBinding(f)
		if !bound {
			continue
		}
		key := wireKey{kind, wire.CanonicalWireName(kind, name)}
		prev, dup := seen[key]
		if !dup {
			seen[key] = ff
			continue
		}
		msg := "%s.%s: @%s(%q) reuses a wire name already bound on the same source - the OpenAPI would carry a duplicate parameter and the binder would read both fields from one value. Use distinct names."
		if ff.Home != a.pkg.Name || prev.Home != a.pkg.Name {
			msg = "%s.%s: @%s(%q) reuses a wire name already bound on this request through a cross-package mixin - the OpenAPI would carry a duplicate parameter and the binder would read both fields from one value. Use distinct names."
		}
		d := a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeDuplicateWireName, msg, parent, f.Name, kind, name)
		d.Related = related(prev.Field.Pos, "first bound here")
	}
}

// checkDuplicateAutoWireNames rejects a wire-name collision in m's request
// that involves an auto-bound field; explicit pairs are reported per body.
func (a *analyzer) checkDuplicateAutoWireNames(m *ast.Method) {
	if m == nil || m.Request == nil || m.Request.Name == nil {
		return
	}
	_, fields, ok := a.instanceFields(m.Request)
	if !ok {
		return
	}
	pathSegs := methodRoutePathVars(m, a.pkg.Services)
	bodyVerb := wire.IsBodyVerb(m.Verb)
	reqName := m.Request.Name.String()
	type binding struct {
		pos  lexer.Position
		auto bool
	}
	seen := map[wireKey]binding{}
	for _, ff := range fields {
		f := ff.Field
		kind, auto := wire.RequestFieldBinding(f, pathSegs, bodyVerb)
		if !kind.IsParam() {
			continue
		}
		name := wire.WireName(f, kind)
		key := wireKey{kind, wire.CanonicalWireName(kind, name)}
		if prev, dup := seen[key]; dup {
			if auto || prev.auto {
				d := a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeDuplicateWireName,
					"%s.%s on %s %s: this field auto-binds to @%s(%q), already bound by another field - the binder reads both from one value and the OpenAPI carries a duplicate parameter. Give one an explicit, distinct binding.",
					reqName, f.Name, strings.ToUpper(m.Verb), m.Name, kind, name)
				d.Related = related(prev.pos, "first bound here")
			}
			continue
		}
		seen[key] = binding{pos: f.Pos, auto: auto}
	}
}

// wireBinding returns the binding and wire name of f's explicit binding;
// bound is false for a body field.
func wireBinding(f *ast.Field) (kind wire.Binding, name string, bound bool) {
	if k, _ := wire.BindingKind(f.Decorators); k.IsParam() {
		return k, wire.WireName(f, k), true
	}
	return wire.BindBody, "", false
}

// fieldBindsParam reports whether f's decorators bind it off the JSON body.
func fieldBindsParam(f *ast.Field) bool {
	kind, _ := wire.BindingKind(f.Decorators)
	return kind.IsParam()
}

// checkAutoPathField checks each request field of m that auto-binds to a
// route variable.
func (a *analyzer) checkAutoPathField(m *ast.Method) {
	if m == nil || m.Path == nil {
		return
	}
	view, fields, ok := a.instanceFields(m.Request)
	if !ok {
		return
	}
	pathSegs := methodRoutePathVars(m, a.pkg.Services)
	if len(pathSegs) == 0 {
		return
	}
	reqName := m.Request.Name.String()
	for _, ff := range fields {
		a.autoPathFieldRule(reqName, view, pathSegs, ff.Field)
	}
}

// pathFault is what keeps a field from binding a route variable.
type pathFault uint8

const (
	pathBinds    pathFault = iota
	pathOptional           // `T?`
	pathNullable           // @nullable
	pathDefault            // @default
	pathType               // a type no route variable parses into
)

// pathFaultOf returns what keeps f, whose type package home spells, from
// binding a route variable.
func (p *Project) pathFaultOf(home string, f *ast.Field) pathFault {
	switch {
	case f.Type.Optional:
		return pathOptional
	case ast.HasDecorator(f.Decorators, "nullable"):
		return pathNullable
	case ast.HasDecorator(f.Decorators, "default"):
		return pathDefault
	case !p.pathBindable(home, f.Type):
		return pathType
	}
	return pathBinds
}

// PathParam returns the route variable request field f binds: its @path
// name, or its own name when it carries no binding decorator and no
// @sensitive; f's type resolves in package home. ok is false when f binds
// none or binding one is an error.
func (p *Project) PathParam(home string, f *ast.Field) (name string, ok bool) {
	if f == nil || f.Type == nil {
		return "", false
	}
	if b, _ := wire.RequestFieldBinding(f, map[string]bool{f.Name: true}, false); b != wire.BindPath {
		return "", false
	}
	return wire.WireName(f, wire.BindPath), p.pathFaultOf(home, f) == pathBinds
}

// autoPathFieldRule rejects a field auto-bound to @path that
// [Project.pathFaultOf] faults; the field's type resolves in package view.
func (a *analyzer) autoPathFieldRule(reqName, view string, pathSegs map[string]bool, f *ast.Field) {
	if f == nil || f.Type == nil {
		return
	}
	if b, auto := wire.RequestFieldBinding(f, pathSegs, false); b != wire.BindPath || !auto {
		return
	}
	switch a.proj.pathFaultOf(view, f) {
	case pathOptional:
		a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeDecoratorConflict,
			"field %s.%s auto-binds to the path segment {%s}, which a matched route always supplies - drop the optional `?` (a path parameter is never absent).",
			reqName, f.Name, f.Name)
	case pathNullable:
		a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeDecoratorConflict,
			"field %s.%s auto-binds to the path segment {%s}, but @nullable makes it a pointer while the path binder writes a plain string - drop @nullable (a path parameter has no null form).",
			reqName, f.Name, f.Name)
	case pathDefault:
		a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeDecoratorConflict,
			"field %s.%s auto-binds to the path segment {%s}, which is always supplied, so @default can never apply - drop it.",
			reqName, f.Name, f.Name)
	case pathType:
		a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeBindingType,
			"field %s.%s auto-binds to the path segment {%s}, but @path requires a non-optional, non-array string/bool/int*/uint*/float* field (or a scalar/enum wrapping one) - got %s",
			reqName, f.Name, f.Name, f.Type.String())
	}
}

// checkFilePosition rejects a `file` no generated code carries: below the
// top level of a request type, which the multipart binder never reaches, or
// anywhere in a response or an error body; and a type's `file[][]` field.
// One in a JSON message is left to [analyzer.checkJSONMessage].
func (a *analyzer) checkFilePosition() {
	for _, td := range a.pkg.Types {
		a.checkFileArrayDepth(td.Name, td.Body)
	}
	a.checkRequestFiles()
	a.checkResponseFiles()
	a.checkErrorBodyFiles()
}

// msgFileArrayDepth ends a diagnostic about a `file` array of two or more
// dimensions.
const msgFileArrayDepth = "a multi-dimensional `file` array has no multipart encoding - only a single `file` or a 1-D `file[]` is supported"

// checkFileArrayDepth rejects a `file[][]` field of the body of owner.
func (a *analyzer) checkFileArrayDepth(owner string, body []ast.TypeMember) {
	for _, f := range ast.Fields(body) {
		if isFileTypeRef(f.Type) && f.Type.ArrayDepth > 1 {
			a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeFilePosition,
				"field %s.%s is `%s`: "+msgFileArrayDepth, owner, f.Name, f.Type)
		}
	}
}

// checkRequestFiles reports each field of a request, top-level fields
// excepted when they are a `file` or a `file[]`, that holds a `file`.
func (a *analyzer) checkRequestFiles() {
	reported := map[lexer.Position]bool{}
	report := func(owner string, f *ast.Field, where string) {
		if reported[f.Pos] {
			return
		}
		reported[f.Pos] = true
		a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeFilePosition,
			"field %s.%s holds a `file` the multipart binder never reads%s - it binds only a request's top-level `file` and `file[]` fields; move the `file` there (a mixin may carry it)", owner, f.Name, where)
	}
	for svcName, si := range a.pkg.httpServices() {
		for _, m := range si.Methods {
			view, fields, ok := a.instanceFields(m.Request)
			if !ok {
				continue
			}
			reqName := m.Request.Name.String()
			seen := map[string]bool{}
			for _, ff := range fields {
				f := ff.Field
				switch {
				case isFileTypeRef(f.Type):
					if ff.paramTyped && f.Type.ArrayDepth > 1 {
						a.diag(m.Request.Pos, m.Request.Pos, lexer.SeverityError, CodeFilePosition,
							"request %s of %s.%s types field %s as `%s`: "+msgFileArrayDepth, m.Request, svcName, m.Name, f.Name, f.Type)
					}
				case holdsFile(f.Type):
					report(reqName, f, "")
				default:
					a.visitFileHolders(view, f.Type, reqName+"."+f.Name, seen, func(owner string, file *ast.Field, path string) {
						report(owner, file, " (reached through "+path+")")
					})
				}
			}
		}
	}
}

// checkResponseFiles rejects each response clause whose type holds a `file`.
func (a *analyzer) checkResponseFiles() {
	for svcName, si := range a.pkg.httpServices() {
		for _, m := range si.Methods {
			if m.Response == nil || m.Response.Type == nil {
				continue
			}
			resp := m.Response.Type
			if at := a.fileAt(&ast.TypeRef{Pos: m.Response.Pos, Named: resp}, resp.String()); at != "" {
				a.diag(m.Response.Pos, m.Response.Pos, lexer.SeverityError, CodeFilePosition,
					"response %s of %s.%s holds a `file` at %s, but only a request carries an upload - send the content as `bytes`",
					resp, svcName, m.Name, at)
			}
		}
	}
}

// checkErrorBodyFiles rejects each field and mixin of an error body that
// holds a `file`.
func (a *analyzer) checkErrorBodyFiles() {
	for _, name := range slices.Sorted(maps.Keys(a.pkg.Errors)) {
		ed := a.pkg.Errors[name]
		for _, member := range ed.Body {
			var at string
			var pos lexer.Position
			switch v := member.(type) {
			case *ast.Field:
				pos, at = v.Pos, ed.Name+"."+v.Name
				if !holdsFile(v.Type) {
					at = a.fileAt(v.Type, at)
				}
			case *ast.Mixin:
				pos, at = v.Pos, a.fileAt(&ast.TypeRef{Pos: v.Pos, Named: v.Ref}, ed.Name)
			}
			if at != "" {
				a.diag(pos, pos, lexer.SeverityError, CodeFilePosition,
					"error %s holds a `file` at %s, but only a request carries an upload - send the content as `bytes`", ed.Name, at)
			}
		}
	}
}

// jsonMessage is a clause whose type crosses as one JSON message: the payload
// of an event, the request or response of a tool, or the response of a resource.
type jsonMessage struct {
	ref    *ast.NamedTypeRef
	label  string // the clause in a diagnostic, such as "payload P of event E"
	noun   string // any message like it, such as "a payload"
	owner  string // what the clause belongs to: event, tool or resource
	code   string // the code of a bound field
	noFile string // why it carries no `file`
}

// checkJSONMessage rejects a message whose type reaches a field bound to
// @path, @query, @header, @cookie or @form, which the Go type leaves out of the
// JSON or names differently, or a `file`.
func (a *analyzer) checkJSONMessage(m jsonMessage) {
	t, name := &ast.TypeRef{Named: m.ref}, m.ref.String()
	if f, at := a.firstFieldWhere(t, name, fieldBindsParam); f != nil {
		kind, _ := wire.BindingKind(f.Decorators)
		a.diag(m.ref.Pos, m.ref.Pos, lexer.SeverityError, m.code,
			"%s binds %s with @%s, but %s is one JSON message with no path, query, header, cookie or form part - drop the binding, or give the %s a type without it",
			m.label, at, kind, m.noun, m.owner)
	}
	if at := a.fileAt(t, name); at != "" {
		a.diag(m.ref.Pos, m.ref.Pos, lexer.SeverityError, CodeFilePosition,
			"%s holds a `file` at %s, but %s - send the content as `bytes`", m.label, at, m.noFile)
	}
}

// fileAt returns the path, from path, to the first field holding a `file`
// among those of the struct types t reaches and of the structs below them;
// "" when there is none. t is spelled as the analyser's package spells it.
func (a *analyzer) fileAt(t *ast.TypeRef, path string) string {
	_, at := a.firstFieldWhere(t, path, fieldHoldsFile)
	return at
}

// firstFieldWhere returns the first field hit accepts among those of the
// struct types t reaches and of the structs below them, and its path from
// path; nil and "" when there is none. t is spelled as the analyser's
// package spells it.
func (a *analyzer) firstFieldWhere(t *ast.TypeRef, path string, hit func(*ast.Field) bool) (*ast.Field, string) {
	var first *ast.Field
	at := ""
	a.visitFieldsWhere(a.pkg.Name, t, path, map[string]bool{}, hit, func(_ string, f *ast.Field, p string) {
		if first == nil {
			first, at = f, p+"."+f.Name
		}
	})
	return first, at
}

// visitFileHolders calls visit with each field that [holdsFile] among the
// fields of the struct types t reaches and of the structs below them; see
// [analyzer.visitFieldsWhere].
func (a *analyzer) visitFileHolders(view string, t *ast.TypeRef, path string, seen map[string]bool, visit func(owner string, f *ast.Field, path string)) {
	a.visitFieldsWhere(view, t, path, seen, fieldHoldsFile, visit)
}

// visitFieldsWhere calls visit with each field hit accepts among the fields
// of the struct types t reaches, mixin fields included, and of the structs
// below the fields it refuses: owner is the struct reached and path how t
// reaches it. An instance is walked with its type arguments substituted, so
// an argument is reached, and named, through the fields its type
// parameters type. t is spelled as package view spells it.
func (a *analyzer) visitFieldsWhere(view string, t *ast.TypeRef, path string, seen map[string]bool, hit func(*ast.Field) bool, visit func(owner string, f *ast.Field, path string)) {
	a.proj.visitFieldsWhere(view, t, path, seen, hit, visit)
}

// visitFieldsWhere is [analyzer.visitFieldsWhere] over p.
func (p *Project) visitFieldsWhere(view string, t *ast.TypeRef, path string, seen map[string]bool, hit func(*ast.Field) bool, visit func(owner string, f *ast.Field, path string)) {
	for _, n := range outerNamedRefs(t) {
		td, key := p.walkedStruct(view, n)
		if td == nil || seen[key] {
			continue
		}
		seen[key] = true
		for _, ff := range p.walkedFields(view, n) {
			f := ff.Field
			if hit(f) {
				visit(td.Name, f, path)
				continue
			}
			p.visitFieldsWhere(view, f.Type, path+"."+f.Name, seen, hit, visit)
		}
	}
}

// checkNestedBindings rejects, once each, a field bound to a path segment, the
// query, a header, a cookie or a form part that a request, a response or an
// error body reaches only as a nested value: only their own fields, a mixin's
// included, bind, so the field is left out of the wire.
func (c *projectChecks) checkNestedBindings() {
	reported := map[*ast.Field]bool{}
	report := func(owner string, f *ast.Field, path string) {
		if reported[f] {
			return
		}
		reported[f] = true
		kind, _ := wire.BindingKind(f.Decorators)
		c.diag(f.Pos, lexer.SeverityError, CodeBindingNested,
			"field %s.%s binds @%s, but %s holds it as a nested value, which nothing binds - only the fields of a request, a response or an error body, a mixin's included, bind; move the field there or drop @%s",
			owner, f.Name, kind, path, kind)
	}
	walk := func(view string, fields []FlatField, root string) {
		seen := map[string]bool{}
		for _, ff := range fields {
			c.proj.visitFieldsWhere(view, ff.Field.Type, root+"."+ff.Field.Name, seen, fieldBindsParam, report)
		}
	}
	for _, pkgName := range c.proj.PackageNames() {
		pkg := c.proj.Packages[pkgName]
		for _, si := range pkg.httpServices() {
			for _, m := range si.Methods {
				for _, ref := range []*ast.NamedTypeRef{m.Request, responseRef(m)} {
					if view, fields, ok := c.proj.instanceFields(pkgName, ref); ok {
						walk(view, fields, ref.String())
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(pkg.Errors)) {
			fields, _ := c.proj.flattenFields(pkgName, pkgName, pkg.Errors[name].Body, nil, nil, nil)
			walk(pkgName, fields, name)
		}
	}
}

// responseRef returns the type m's response clause names, or nil.
func responseRef(m *ast.Method) *ast.NamedTypeRef {
	if m.Response == nil {
		return nil
	}
	return m.Response.Type
}

// outerNamedRefs returns the named types t is built of outside generic
// arguments: t's own, or a map's key's and value's.
func outerNamedRefs(t *ast.TypeRef) []*ast.NamedTypeRef {
	switch {
	case t == nil:
		return nil
	case t.Map != nil:
		return append(outerNamedRefs(t.Map.Key), outerNamedRefs(t.Map.Value)...)
	case t.Named != nil:
		return []*ast.NamedTypeRef{t.Named}
	}
	return nil
}

// checkCookieAttrs rejects an attribute f's `@cookie` declares that no
// browser would keep: a path not starting with "/" or holding a ";" or a
// control character, a domain that is no host name, a lifetime of no whole
// second, a sameSite other than lax, strict and none, and sameSite none
// without secure.
func (a *analyzer) checkCookieAttrs(parent string, f *ast.Field) {
	d := ast.FindDecorator(f.Decorators, wire.BindingCookie)
	if d == nil {
		return
	}
	attrs := wire.CookieAttrsOf(f)
	for _, ag := range d.Args {
		if ag == nil || !ag.Named {
			continue
		}
		var why string
		switch ag.Name {
		case wire.CookiePath:
			if _, ok := ag.Value.(*ast.StringLit); ok && !cookiePathOK(attrs.Path) {
				why = fmt.Sprintf("path %q must start with \"/\" and hold no \";\" or control character", attrs.Path)
			}
		case wire.CookieDomain:
			if _, ok := ag.Value.(*ast.StringLit); ok && !cookieDomainOK(attrs.Domain) {
				why = fmt.Sprintf("domain %q is no host name", attrs.Domain)
			}
		case wire.CookieMaxAge:
			if age, ok := DurationArg(ag); ok && (age <= 0 || age%time.Second != 0) {
				why = fmt.Sprintf("maxAge %s is no whole number of seconds above zero - a cookie the logic deletes is a `cookie` field set with MaxAge -1", age)
			}
		case wire.CookieSameSite:
			if _, ok := ag.Value.(*ast.IdentExpr); ok && !slices.Contains(cookieSameSites(), attrs.SameSite) {
				why = fmt.Sprintf("sameSite %s is not lax, strict or none", attrs.SameSite)
			}
		}
		if why != "" {
			a.diag(ag.Pos, ag.Pos, lexer.SeverityError, CodeDecoratorArgValue, "field %s.%s: @cookie %s", parent, f.Name, why)
		}
	}
	if attrs.SameSite == wire.SameSiteNone && !attrs.Secure {
		a.diag(d.Pos, decoratorEnd(d), lexer.SeverityError, CodeDecoratorConflict,
			"field %s.%s: @cookie sameSite none needs secure, or browsers refuse the cookie - drop `secure: false`", parent, f.Name)
	}
}

// cookiePathOK reports whether p is a cookie path a browser keeps.
func cookiePathOK(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	for _, r := range p {
		if r == ';' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// cookieDomainOK reports whether d is a host name, a leading dot allowed.
func cookieDomainOK(d string) bool {
	labels := strings.Split(strings.TrimPrefix(d, "."), ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if !isHostRune(r) {
				return false
			}
		}
	}
	return true
}

// isHostRune reports whether r may stand in a label of a host name.
func isHostRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-'
}

// checkCookiePosition rejects a `cookie` that no generated code sets: one
// without `@cookie`, in an array, a map or a generic argument, and one a
// request holds, which reads a cookie's value alone. A `cookie` field nested
// below a response or an error body binds nothing, which
// [projectChecks.checkNestedBindings] reports.
func (a *analyzer) checkCookiePosition() {
	check := func(owner string, body []ast.TypeMember) {
		for _, f := range ast.Fields(body) {
			switch {
			case isCookieTypeRef(f.Type):
				// A `cookie[]` under @cookie is the binding check's to report.
				if kind, _ := wire.BindingKind(f.Decorators); kind != wire.BindCookie {
					a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeCookiePosition,
						"field %s.%s is a `cookie`, which only sets a response cookie - add @cookie(\"<name>\"), or type the field `string`", owner, f.Name)
				}
			case holdsCookie(f.Type):
				a.diag(f.Pos, f.Pos, lexer.SeverityError, CodeCookiePosition,
					"field %s.%s holds `cookie` in `%s`, but a cookie is set one per @cookie field - type the field `cookie`", owner, f.Name, f.Type)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.pkg.Types)) {
		check(name, a.pkg.Types[name].Body)
	}
	for _, name := range slices.Sorted(maps.Keys(a.pkg.Errors)) {
		check(name, a.pkg.Errors[name].Body)
	}
	for svcName, si := range a.pkg.httpServices() {
		for _, m := range si.Methods {
			if m.Request == nil {
				continue
			}
			if _, at := a.firstFieldWhere(&ast.TypeRef{Pos: m.Request.Pos, Named: m.Request}, m.Request.String(), fieldHoldsCookie); at != "" {
				a.diag(m.Request.Pos, m.Request.Pos, lexer.SeverityError, CodeCookiePosition,
					"request %s of %s.%s holds a `cookie` at %s, but a request reads a cookie's value alone - type the field `string`",
					m.Request, svcName, m.Name, at)
			}
		}
	}
}

// holdsCookie reports whether t names `cookie` itself, optional or in an
// array, or as a map key or value or a generic argument, at any depth.
func holdsCookie(t *ast.TypeRef) bool {
	found := false
	t.WalkNamedRefs(func(n *ast.NamedTypeRef) {
		found = found || (n.Name != nil && n.Name.String() == "cookie")
	})
	return found
}

// fieldHoldsCookie reports whether f's type [holdsCookie].
func fieldHoldsCookie(f *ast.Field) bool { return holdsCookie(f.Type) }

// isCookieTypeRef reports whether t names `cookie`, optional or in an array.
func isCookieTypeRef(t *ast.TypeRef) bool {
	return t != nil && t.Named != nil && t.Named.Name != nil && t.Named.Name.String() == "cookie"
}

// holdsFile reports whether t names `file` itself, optional or in an array,
// or as a map key or value or a generic argument, at any depth.
func holdsFile(t *ast.TypeRef) bool {
	found := false
	t.WalkNamedRefs(func(n *ast.NamedTypeRef) {
		found = found || (n.Name != nil && n.Name.String() == "file")
	})
	return found
}

// fieldHoldsFile reports whether f's type [holdsFile].
func fieldHoldsFile(f *ast.Field) bool { return holdsFile(f.Type) }

// isFileTypeRef reports whether t names `file`, optional or in an array.
func isFileTypeRef(t *ast.TypeRef) bool {
	return t != nil && t.Named != nil && t.Named.Name != nil && t.Named.Name.String() == "file"
}

// cookieSameSites returns the values @cookie's sameSite takes.
func cookieSameSites() []string {
	spec, _ := DecoratorSpec(wire.BindingCookie)
	return spec.Args.NamedValues[wire.CookieSameSite]
}

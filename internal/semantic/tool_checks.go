package semantic

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/prims"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// maxMemberName is the longest name the Model Context Protocol gives a tool,
// which each member of an mcp block keeps to.
const maxMemberName = 128

// argumentName matches the names the Claude API accepts for the arguments of a
// tool, the top-level fields of its request. It refuses every message that
// offers a tool with another one.
var argumentName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// checkMCPBlocks runs the rules on what each member of an mcp block is to an AI
// client: a name to know it by, a @doc to pick it by, and what its kind takes
// and answers. What the types packages share tell the client is checked by
// [projectChecks.checkToolArguments] and [projectChecks.checkToolTexts].
func (a *analyzer) checkMCPBlocks() {
	for name, si := range a.pkg.blocks(true) {
		a.checkMemberNames(name, si)
		a.checkResourceURIs(name, si)
		for _, m := range si.Methods {
			// The parser reported a member without a name.
			if m.Name != "" {
				a.checkMember(name, si, m)
			}
		}
	}
}

// checkMemberNames rejects a member of block whose [idents.ToolName] an earlier
// one, of any kind, has or is over [maxMemberName]. Two members that write one
// file are left to the file-name rule, and two of one DSL name to the
// duplicate-name rule.
func (a *analyzer) checkMemberNames(block string, si *ServiceInfo) {
	first := map[string]*ast.Method{}
	for _, m := range si.Methods {
		name := idents.ToolName(m.Name)
		if len(name) > maxMemberName {
			a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeToolNameLength,
				"%s %q of mcp %s has a name of %d characters for an AI client, which takes at most %d - shorten it", m.Noun(), m.Name, block, len(name), maxMemberName)
		}
		prev, taken := first[name]
		switch {
		case !taken:
			first[name] = m
		case a.memberFile(block, si, prev) != a.memberFile(block, si, m):
			d := a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeToolNameClash,
				"%ss %q and %q of mcp %s are both %s to an AI client - rename one", commonNoun(prev, m), prev.Name, m.Name, block, name)
			d.Related = related(prev.Pos, "first declared here")
		}
	}
}

// memberFile returns the file member m of mcp block si, called block, writes,
// with its output directory.
func (a *analyzer) memberFile(block string, si *ServiceInfo, m *ast.Method) string {
	return route.OutputSegment(block, MethodGroupOf(si, m), a.opts.FileCase) + "/" + idents.FileName(m.Name, a.opts.FileCase)
}

// pickers holds who picks a member of each kind by its @doc, and what to tell
// them there.
var pickers = map[string]struct{ who, say string }{
	ast.VerbTool:     {"an AI", "what it does and when to use it"},
	ast.VerbPrompt:   {"a user", "what it is for"},
	ast.VerbResource: {"a client", "what it holds"},
}

// checkMember rejects member m of mcp block si, called block, without a @doc, and
// runs the rules of its kind.
func (a *analyzer) checkMember(block string, si *ServiceInfo, m *ast.Method) {
	name := block + "." + m.Name
	if !documented(m.Decorators) {
		picker := pickers[m.Verb]
		a.diag(m.Pos, m.Pos, lexer.SeverityError, CodeToolDocMissing,
			"%s %s has no @doc - %s picks a %[1]s by its description, so say %[4]s", m.Noun(), name, picker.who, picker.say)
	}
	switch m.Verb {
	case ast.VerbTool:
		a.checkTool(name, m)
	case ast.VerbPrompt:
		a.checkPrompt(name, m)
	case ast.VerbResource:
		a.checkResource(block, si, m)
	}
}

// checkTool rejects tool m, called name in a diagnostic, with a request or
// response that is no JSON message or with an ask that is no form.
func (a *analyzer) checkTool(name string, m *ast.Method) {
	a.checkMemberMessage(name, "request", m, m.Request, CodeToolBinding)
	a.checkMemberMessage(name, "response", m, responseRef(m), CodeToolBinding)
	if m.Request != nil {
		a.checkToolRequest(name, m.Request)
	}
	if m.Ask != nil {
		a.checkToolForm(name, m.Ask)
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
		if key := wire.JSONName(ff.Field); isArgument(ast.VerbTool, ff.Field) && !argumentName.MatchString(key) {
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

// checkToolForm rejects ref, the type tool name asks the user with, when it has
// no fields as it is no `type`, and each field of it that has a [Project.formFault].
func (a *analyzer) checkToolForm(name string, ref *ast.NamedTypeRef) {
	pkg, sym := a.proj.resolve(a.pkg.Name, ref.Name)
	if kind := bareRequestKind(pkg, ref, sym); kind != "" {
		value := "string"
		if a.proj.formValue(a.pkg.Name, &ast.TypeRef{Named: ref}) {
			value = ref.String()
		}
		a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodeToolForm,
			"the ask of tool %s names the %s %s, which has no fields to fill in - wrap it in a type (`type Form { value %s }`)", name, kind, ref, value)
		return
	}
	view, fields, _ := a.instanceFields(ref)
	for _, ff := range fields {
		if fault := a.proj.formFault(view, ff.Field); fault != "" {
			a.diag(ref.Pos, ref.Pos, lexer.SeverityError, CodeToolForm, "ask %s of tool %s: %s.%s %s", ref, name, ref, ff.Field.Name, fault)
		}
	}
}

// IsForm reports whether a tool can ask the user with d, a declaration of package
// home: a type without a [Project.formFault] in a field of its own or of a mixin.
func (p *Project) IsForm(home string, d ast.Decl) bool {
	td, ok := d.(*ast.TypeDecl)
	if !ok {
		return false
	}
	fields, _ := p.flattenFields(home, home, td.Body, td.TypeParams, nil, nil)
	return !slices.ContainsFunc(fields, func(ff FlatField) bool { return p.formFault(home, ff.Field) != "" })
}

// formFault says why the user cannot be asked for f, whose type package home
// spells, or returns "".
func (p *Project) formFault(home string, f *ast.Field) string {
	kind, _ := wire.BindingKind(f.Decorators)
	switch {
	case wire.HasSensitive(f.Decorators):
		return "is @sensitive, but a form must not ask for a secret, as the answer passes through the user's AI client - leave the field out"
	case kind.IsParam():
		return fmt.Sprintf("binds @%s, but an answer is one JSON message with no path, query, header, cookie or form part - drop the binding, or ask with a type without it", kind)
	case p.formValue(home, f.Type), p.namesNoType(home, f.Type):
		return ""
	case !f.Type.Array && p.elemFacts(home, f.Type).Category == CatEnum:
		if value := p.emptyValue(home, f.Type); value != "" {
			return fmt.Sprintf("is `%s`, whose value %s is empty, but a form has no empty value to pick - give %[2]s a text, or ask with an enum without it", f.Type, value)
		}
		return fmt.Sprintf("is `%s`, an enum of numbers, but a form offers strings to pick from - give the enum string values", f.Type)
	}
	return fmt.Sprintf("is `%s`, but a field of a form is one value: a string, a bool, a number, a datetime, an enum of strings or a scalar over one of these", f.Type)
}

// formValue reports whether t, as package home spells it, is one value a user
// fills in: a string, a bool, a number, a datetime, an enum of strings, none
// empty, or a scalar over one of these.
func (p *Project) formValue(home string, t *ast.TypeRef) bool {
	if t.Array {
		return false
	}
	switch rt := p.elemFacts(home, t); rt.Category {
	case CatPrimitive:
		return true
	case CatScalar:
		return prims.IsWireParseable(rt.ResolvedPrim)
	case CatEnum:
		return rt.ResolvedPrim == "string" && p.emptyValue(home, t) == ""
	}
	return false
}

// emptyValue returns the name of the first value whose text is empty of the enum
// t, as package home spells it, names, or "".
func (p *Project) emptyValue(home string, t *ast.TypeRef) string {
	ed, _ := p.Lookup(home, t.Named.Name.String(), EnumDecls).(*ast.EnumDecl)
	for _, v := range ed.EnumValues() {
		if EnumMemberWireString(v) == "" {
			return v.Name
		}
	}
	return ""
}

// isArgument reports whether a client gives f, a field of the request of a verb
// member: a @sensitive one is in no message, and [analyzer.checkMemberMessage]
// refuses a bound one of a tool.
func isArgument(verb string, f *ast.Field) bool {
	return !wire.HasSensitive(f.Decorators) && (verb != ast.VerbTool || !fieldBindsParam(f))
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

// checkMemberMessage runs [analyzer.checkJSONMessage] on ref, the type the clause
// of m, called name in a diagnostic, names, or nil; code is that of a bound field.
func (a *analyzer) checkMemberMessage(name, clause string, m *ast.Method, ref *ast.NamedTypeRef, code string) {
	if ref == nil {
		return
	}
	noun := "a " + m.Noun() + "'s " + clause
	a.checkJSONMessage(jsonMessage{
		ref:    ref,
		label:  clause + " " + ref.String() + " of " + m.Noun() + " " + name,
		noun:   noun,
		owner:  m.Noun(),
		code:   code,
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

// listed returns the members of mcp block svc a client is told of: all but the
// @hidden.
func (svc *ServiceInfo) listed() []*ast.Method {
	return slices.DeleteFunc(slices.Clone(svc.Methods), svc.Hidden)
}

// visitArguments calls visit with each argument member m of package view takes, a
// nested one too, and its path from the request type; see [isArgument].
func (p *Project) visitArguments(view string, m *ast.Method, visit func(f *ast.Field, path string)) {
	if m.Request == nil {
		return
	}
	seen := map[string]bool{}
	every := func(*ast.Field) bool { return true }
	var field func(owner string, f *ast.Field, path string)
	field = func(_ string, f *ast.Field, path string) {
		if !isArgument(m.Verb, f) {
			return
		}
		path += "." + f.Name
		visit(f, path)
		p.visitFieldsWhere(view, f.Type, path, seen, every, field)
	}
	p.visitFieldsWhere(view, &ast.TypeRef{Named: m.Request}, m.Request.String(), seen, every, field)
}

// valueSites returns the decorator sites of the type, enum or scalar that t, or
// the values of map t, is of: the declaration's own, then an enum's values'. A
// built-in has none.
func (p *Project) valueSites(view string, t *ast.TypeRef) []decoratorSite {
	for t != nil && t.Map != nil {
		t = t.Map.Value
	}
	if t == nil || t.Named == nil {
		return nil
	}
	d := p.Lookup(view, t.Named.Name.String(), TypeRefDecls)
	return slices.DeleteFunc(appendDeclSites(nil, d), func(s decoratorSite) bool { return s.field != nil })
}

// checkToolArguments warns, once at its field, of each argument of a listed tool
// that has no @doc and whose type has none.
func (c *projectChecks) checkToolArguments() {
	warned := map[lexer.Position]bool{}
	for pkgName, si := range c.proj.MCPBlocks() {
		for _, m := range si.listed() {
			if m.Verb != ast.VerbTool {
				continue
			}
			c.proj.visitArguments(pkgName, m, func(f *ast.Field, path string) {
				sites := c.proj.valueSites(pkgName, f.Type)
				if warned[f.Pos] || documented(f.Decorators) || len(sites) > 0 && documented(sites[0].decs) {
					return
				}
				warned[f.Pos] = true
				c.diag(f.Pos, lexer.SeverityWarning, CodeToolArgumentDocMissing,
					"argument %s of tool %s.%s has no @doc, so an AI sees only its name and type - say what to send", path, si.Primary.Name, m.Name)
			})
		}
	}
}

// checkToolTexts warns of a text an AI client reads of an mcp block that names
// a tool the client cannot call: a listed one as the design spells it, or, as
// [namesTool] has it, one the block does not list. The name of another member it
// lists and a word of [Project.blockNames] name no tool.
func (c *projectChecks) checkToolTexts() {
	var tools []string
	for _, si := range c.proj.MCPBlocks() {
		for _, m := range si.Methods {
			if m.Verb == ast.VerbTool {
				tools = append(tools, idents.ToolName(m.Name))
			}
		}
	}
	for pkgName, si := range c.proj.MCPBlocks() {
		known, listed := c.proj.blockNames(pkgName, si), map[string]bool{}
		for _, m := range si.listed() {
			known[idents.ToolName(m.Name)], listed[m.Name] = true, m.Verb == ast.VerbTool
		}
		for _, d := range c.proj.blockTexts(pkgName, si) {
			text, _ := ast.StringArg([]*ast.Decorator{d}, d.Name)
			for _, word := range textWords(text) {
				name := idents.ToolName(word)
				switch {
				case known[word] || !strings.Contains(name, "_"):
				case listed[word]:
					c.diag(d.Pos, lexer.SeverityWarning, CodeToolUnknownName,
						"@%s names the tool %s, which an AI knows as %s - write that", d.Name, word, name).End = decoratorEnd(d)
				case word == name && slices.ContainsFunc(tools, func(tool string) bool { return namesTool(word, tool) }):
					c.diag(d.Pos, lexer.SeverityWarning, CodeToolUnknownName,
						"@%s names %s, but mcp %s lists no tool of that name - an AI that reads it would try to call it", d.Name, word, si.Primary.Name).End = decoratorEnd(d)
				}
			}
		}
	}
}

// namesTool reports whether word, two or more in snake_case, is tool's name, or
// that name with a slip or from before a rename: at most two letters apart, or
// another first word, or another last one after two or more of the same.
func namesTool(word, tool string) bool {
	w, t := strings.Split(word, "_"), strings.Split(tool, "_")
	return idents.EditDistance(word, tool) <= 2 || slices.Equal(w[1:], t[1:]) ||
		len(w) > 2 && slices.Equal(w[:len(w)-1], t[:len(t)-1])
}

var (
	// textToken matches a run of ASCII without a space or a parenthesis: a script
	// written without spaces may stand right beside a name.
	textToken = regexp.MustCompile(`[!-'*-~]+`)
	// noProse matches a token that is a URL, a path, a flag, an address, an
	// assignment, a file name or a dotted path.
	noProse = regexp.MustCompile(`://|^\W*[/-]|[=\\]|\.\w`)
	// nameWord matches what a DSL name could spell, without the underscores
	// Markdown sets round a word.
	nameWord = regexp.MustCompile(`[0-9A-Za-z]+(?:_[0-9A-Za-z]+)*`)
)

// textWords returns the distinct words of text a DSL name could spell; those of
// a token that is [noProse] name no tool.
func textWords(text string) []string {
	var words []string
	for _, token := range textToken.FindAllString(text, -1) {
		if !noProse.MatchString(token) {
			words = append(words, nameWord.FindAllString(token, -1)...)
		}
	}
	slices.Sort(words)
	return slices.Compact(words)
}

// blockTexts returns each @doc and @deprecated an AI client reads of mcp block si
// of package view: the block's, and of each listed member its own and those of its
// arguments, their types, the errors it names and, of a tool, its request type. A
// client is told no more of the variables of a resource than their names.
func (p *Project) blockTexts(view string, si *ServiceInfo) []*ast.Decorator {
	var out []*ast.Decorator
	seen := map[*ast.Decorator]bool{}
	read := func(ds []*ast.Decorator) {
		for _, d := range ds {
			if (d.Name == "doc" || d.Name == "deprecated") && !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	readType := func(t *ast.TypeRef) {
		for _, n := range outerNamedRefs(t) {
			for _, s := range p.valueSites(view, &ast.TypeRef{Named: n}) {
				read(s.decs)
			}
		}
	}
	if len(si.Methods) > 0 {
		read(si.Primary.Decorators)
	}
	for _, m := range si.listed() {
		decs := si.Decorators(m)
		read(decs)
		for _, name := range ErrorRefs(decs) {
			if ed, ok := p.Lookup(view, name, ErrorDecls).(*ast.ErrorDecl); ok {
				read(ed.Decorators)
			}
		}
		switch m.Verb {
		case ast.VerbTool:
			readType(&ast.TypeRef{Named: m.Request})
		case ast.VerbResource:
			continue
		}
		p.visitArguments(view, m, func(f *ast.Field, _ string) {
			read(f.Decorators)
			readType(f.Type)
		})
	}
	return out
}

// blockNames returns the [textWords] of the names the types and errors of the
// members of mcp block si of package view declare: each field's, its JSON key,
// its names in a query and in a path, and each enum value's.
func (p *Project) blockNames(view string, si *ServiceInfo) map[string]bool {
	var names []string
	seen := map[ast.Decl]bool{}
	var add func(home string, d ast.Decl)
	add = func(home string, d ast.Decl) {
		if seen[d] {
			return
		}
		seen[d] = true
		for _, s := range appendDeclSites(nil, d) {
			if s.field != nil {
				names = append(names, s.field.Name, wire.JSONName(s.field), wire.WireName(s.field, wire.BindQuery), wire.WireName(s.field, wire.BindPath))
			}
		}
		if ed, ok := d.(*ast.EnumDecl); ok {
			for _, v := range ed.EnumValues() {
				names = append(names, v.Name, EnumMemberWireString(v))
			}
		}
		walkTypeRefs(d, func(n *ast.NamedTypeRef, _ []string, _ bool) {
			if pkg, sym := p.resolve(home, n.Name); pkg != nil {
				add(pkg.Name, pkg.Decl(sym, TypeRefDecls))
			}
		})
	}
	for _, b := range si.blocks() {
		add(view, b)
	}
	for _, m := range si.Methods {
		for _, name := range ErrorRefs(si.Decorators(m)) {
			if pkg, ed := p.find(view, name, ErrorDecls); pkg != nil {
				add(pkg.Name, ed)
			}
		}
	}
	words := map[string]bool{}
	for _, word := range textWords(strings.Join(names, " ")) {
		words[word] = true
	}
	return words
}

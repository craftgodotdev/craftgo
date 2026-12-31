package lsp

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/errcat"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// decoratorArgItems offers the argument candidates of `@name(...)`, or nil
// when the slot has no closed set.
func (r *request) decoratorArgItems(c cursor, name string) []protocol.CompletionItem {
	if spec, ok := semantic.DecoratorSpec(name); ok && len(spec.Args.Named) > 0 {
		if items, ok := r.namedArgItems(c, spec.Args); ok {
			return items
		}
	}
	if name == "middlewares" {
		return withoutListed(r.view(), c, r.middlewareNameCompletions())
	}
	if name == "errors" {
		return withoutListed(r.view(), c, r.errorNameCompletions())
	}
	if name == "roles" {
		return withoutListed(r.view(), c, enumValueCompletions(r.project().roles))
	}
	if name == "status" {
		return httpStatusCompletions()
	}
	if name == "security" {
		if items := r.securitySchemeCompletions(); items != nil {
			return items
		}
	}
	if name == "default" {
		if items := r.defaultValueCompletions(c); items != nil {
			return items
		}
	}
	if spec, ok := semantic.DecoratorSpec(name); ok && len(spec.Args.Kinds) > 0 {
		switch spec.Args.Kinds[0] {
		case semantic.ArgDuration:
			return durationCompletions(r.view(), c)
		case semantic.ArgSize:
			return sizeCompletions(r.view(), c)
		}
	}
	return decoratorArgCompletions(name)
}

// namedArgItems offers, in an argument list whose decorator takes named
// arguments, the names it does not give yet right after `(` or `,`, and a
// name's values right after its `:`; the bool reports either slot.
func (r *request) namedArgItems(c cursor, rule semantic.ArgsRule) ([]protocol.CompletionItem, bool) {
	view := r.view()
	before := c.prev
	if view.kind(c.at) == lexer.Colon || view.kind(c.at) == lexer.Comma || view.kind(c.at) == lexer.LParen {
		before = c.at
	}
	switch view.kind(before) {
	case lexer.Colon:
		name := view.token(before - 1)
		if name == nil || name.Kind != lexer.Ident {
			return nil, false
		}
		switch rule.Named[name.Text] {
		case semantic.ArgBool:
			return boolLiteralCompletions(), true
		case semantic.ArgDuration:
			return unitCompletions(view, c, "duration", lexer.DurationUnits, maxAgePresets), true
		case semantic.ArgIdent:
			var out []protocol.CompletionItem
			for _, v := range rule.NamedValues[name.Text] {
				out = append(out, protocol.CompletionItem{Label: v, Kind: protocol.CompletionItemKindEnumMember, Detail: name.Text, InsertText: v})
			}
			return out, true
		}
		return nil, true
	case lexer.LParen, lexer.Comma:
		_, paren, ok := decoratorArgContext(view, c)
		if !ok {
			return nil, false
		}
		given := map[string]bool{}
		for i := paren + 1; i+1 < view.argEnd(paren); i++ {
			if view.kind(i) == lexer.Ident && view.kind(i+1) == lexer.Colon {
				given[view.tokens[i].Text] = true
			}
		}
		var out []protocol.CompletionItem
		for _, name := range slices.Sorted(maps.Keys(rule.Named)) {
			if given[name] {
				continue
			}
			out = append(out, protocol.CompletionItem{
				Label:      name,
				Kind:       protocol.CompletionItemKindProperty,
				Detail:     rule.Named[name].String(),
				InsertText: name + ": ",
			})
		}
		return out, true
	}
	return nil, false
}

// maxAgePresets fill an empty cookie lifetime.
var maxAgePresets = []string{"1h", "24h", "168h", "720h", "8760h"}

// withoutListed returns the items whose names the argument list holding the
// cursor does not name yet, the word under the cursor aside.
func withoutListed(view snapshotView, c cursor, items []protocol.CompletionItem) []protocol.CompletionItem {
	_, paren, ok := decoratorArgContext(view, c)
	if !ok {
		return items
	}
	listed := map[string]bool{}
	for i := paren + 1; i < view.argEnd(paren); i++ {
		if t := view.tokens[i]; t.Kind == lexer.Ident && i != c.at {
			listed[t.Text] = true
		}
	}
	out := items[:0]
	for _, it := range items {
		if !listed[it.Label] {
			out = append(out, it)
		}
	}
	return out
}

// successStatuses are the success and redirect codes `@status(...)` offers
// beside the statuses of the error categories.
var successStatuses = []int{200, 201, 202, 204, 301, 302, 304, 307, 308}

// httpStatusCompletions offers [successStatuses] and each error category's
// status for `@status(...)`, with the reason phrase as detail.
func httpStatusCompletions() []protocol.CompletionItem {
	codes := slices.Clone(successStatuses)
	for _, c := range errcat.Categories {
		codes = append(codes, c.Status)
	}
	slices.Sort(codes)
	codes = slices.Compact(codes)
	out := make([]protocol.CompletionItem, 0, len(codes))
	for _, code := range codes {
		label := strconv.Itoa(code)
		out = append(out, protocol.CompletionItem{
			Label:      label,
			Kind:       protocol.CompletionItemKindValue,
			Detail:     "HTTP " + label + " " + http.StatusText(code),
			InsertText: label,
		})
	}
	return out
}

// decoratorArgContext reports whether the cursor is inside a `@name(...)`
// argument list, one whose `(` starts before the cursor and whose end, as
// [snapshotView.argEnd] places it, does not, and returns name and the index
// of the `(`.
func decoratorArgContext(view snapshotView, c cursor) (string, int, bool) {
	depth := 0
	last := view.lastBefore(c)
	for i := last; i >= 0; i-- {
		switch view.tokens[i].Kind {
		case lexer.RParen:
			depth++
		case lexer.LParen:
			if depth > 0 {
				depth--
				continue
			}
			// The unmatched `(`: a decorator when `@` is two tokens back (the
			// name may be spelt like a keyword).
			if i >= 2 && view.tokens[i-2].Kind == lexer.At && last <= view.argEnd(i) {
				return view.tokens[i-1].Text, i, true
			}
			return "", 0, false
		}
	}
	return "", 0, false
}

// decoratorArgCompletions offers the registry's argument values of @name (the
// formats of @format, for one), or nil when it declares none.
func decoratorArgCompletions(name string) []protocol.CompletionItem {
	spec, ok := semantic.DecoratorSpec(name)
	if !ok {
		return nil
	}
	values := spec.Args.Enum
	if len(values) == 0 {
		return nil
	}
	out := make([]protocol.CompletionItem, 0, len(values))
	for _, v := range values {
		out = append(out, protocol.CompletionItem{
			Label:      v,
			Kind:       protocol.CompletionItemKindEnumMember,
			Detail:     "@" + name + " value",
			InsertText: v,
		})
	}
	return out
}

// decoratorCompletions offers the registered decorators legal at the site
// level of the cursor whose name starts with prefix.
func (r *request) decoratorCompletions(c cursor, prefix string) []protocol.CompletionItem {
	view := r.view()
	level := guessLevel(view, c)
	// On a field or scalar, the type's primitive category must meet the
	// decorator's AppliesTo; 0 on either side means no filter.
	fieldPrim := r.primsAt(level, c)
	below, extend := siteBelow(view, c)
	extendSite := extend && level == below.self
	var out []protocol.CompletionItem
	for _, name := range semantic.Names() {
		spec, _ := semantic.DecoratorSpec(name)
		allowed := spec.Levels&level != 0
		if extendSite {
			allowed = semantic.ExtendAllows(name, below.member)
		}
		if !allowed {
			continue
		}
		if fieldPrim != 0 && spec.AppliesTo != 0 && spec.AppliesTo&fieldPrim == 0 {
			continue
		}
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		insert := name
		if needsArgs(spec.Args) {
			insert = name + "($0)"
		}
		out = append(out, protocol.CompletionItem{
			Label:            name,
			Kind:             protocol.CompletionItemKindFunction,
			Detail:           argsRuleSummary(spec.Args),
			Documentation:    spec.Doc,
			InsertText:       insert,
			InsertTextFormat: protocol.InsertTextFormatSnippet,
		})
	}
	return out
}

// needsArgs reports whether a decorator requires arguments; its completion then
// inserts `name($0)`.
func needsArgs(r semantic.ArgsRule) bool {
	return r.Min > 0 || r.Variadic != 0
}

// errorCategoryCompletions offers each of [errcat.Categories] for `error |`,
// with its HTTP status as detail.
func errorCategoryCompletions() []protocol.CompletionItem {
	out := make([]protocol.CompletionItem, 0, len(errcat.Categories))
	for _, c := range errcat.Categories {
		detail := fmt.Sprintf("HTTP %d", c.Status)
		doc := protocol.MarkupContent{
			Kind:  protocol.Markdown,
			Value: fmt.Sprintf("**`%s`** - built-in error category (HTTP %d).\n\nUse as `error %s YourErrorName` to declare an error of this kind.", c.Name, c.Status, c.Name),
		}
		out = append(out, protocol.CompletionItem{
			Label:         c.Name,
			Kind:          protocol.CompletionItemKindEnumMember,
			Detail:        detail,
			Documentation: doc,
		})
	}
	return out
}

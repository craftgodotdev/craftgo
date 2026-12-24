package lsp

import (
	"strings"

	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/errcat"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// identBefore returns the text of the token before token i when it is an
// identifier.
func identBefore(view snapshotView, i int) (string, bool) {
	if i <= 0 || view.tokens[i-1].Kind != lexer.Ident {
		return "", false
	}
	return view.tokens[i-1].Text, true
}

// durationPresets and sizePresets fill an argument with no digits typed.
var durationPresets = []string{"100ms", "500ms", "1s", "5s", "10s", "30s", "1m", "5m"}
var sizePresets = []string{"1KB", "10KB", "100KB", "1MB", "10MB", "100MB"}

// durationCompletions is [unitCompletions] for a duration argument.
func durationCompletions(view snapshotView, c cursor) []protocol.CompletionItem {
	return unitCompletions(view, c, "duration", lexer.DurationUnits, durationPresets)
}

// sizeCompletions is the byte-size analogue of [durationCompletions].
func sizeCompletions(view snapshotView, c cursor) []protocol.CompletionItem {
	return unitCompletions(view, c, "size", lexer.SizeSuffixes(), sizePresets)
}

// unitCompletions offers the typed digits joined with each suffix, as edits
// replacing the digits, or the presets when no digits are typed.
func unitCompletions(view snapshotView, c cursor, detail string, suffixes, presets []string) []protocol.CompletionItem {
	intTok := pickIntForUnit(view.token(c.prev), view.token(c.at))
	if intTok != nil {
		editRange := rangeOf(view.src, *intTok)
		out := make([]protocol.CompletionItem, 0, len(suffixes))
		for _, u := range suffixes {
			value := intTok.Text + u
			edit := protocol.TextEdit{Range: editRange, NewText: value}
			out = append(out, protocol.CompletionItem{
				Label:    value,
				Kind:     protocol.CompletionItemKindValue,
				Detail:   detail,
				TextEdit: &edit,
			})
		}
		return out
	}
	out := make([]protocol.CompletionItem, 0, len(presets))
	for _, p := range presets {
		out = append(out, protocol.CompletionItem{
			Label:      p,
			Kind:       protocol.CompletionItemKindValue,
			Detail:     detail,
			InsertText: p,
		})
	}
	return out
}

// pickIntForUnit returns the Int token under or before the cursor; at
// `@timeout(10|)` the cursor's token is the `)` and the digits are prev.
func pickIntForUnit(prev, mid *lexer.Token) *lexer.Token {
	if mid != nil && mid.Kind == lexer.Int {
		return mid
	}
	if prev != nil && prev.Kind == lexer.Int {
		return prev
	}
	return nil
}

// extendTarget returns the kind of block the cursor names in the name slot of
// `extend service |` or `extend mcp |`, a partly typed name included; 0
// elsewhere. In a body the parser takes `mcp` for a name, which only a field's
// type or an enum value can be.
func extendTarget(view snapshotView, c cursor) semantic.DeclKind {
	if view.kind(c.prev-1) != lexer.KwExtend {
		return 0
	}
	block := blockAt(view, c)
	switch word := view.tokens[c.prev]; {
	case word.Kind == lexer.KwService:
		return semantic.ServiceDecls
	case word.Kind == lexer.KwMCP, word.Text == "mcp" && block != blockType && block != blockEnum:
		return semantic.MCPDecls
	}
	return 0
}

// keywordCompletions offers the keywords in want, in catalogue order, as
// snippets where the keyword has one.
func keywordCompletions(want ...string) []protocol.CompletionItem {
	type entry struct {
		label   string
		snippet string // empty: plain insert
	}
	categories := make([]string, len(errcat.Categories))
	for i, c := range errcat.Categories {
		categories[i] = c.Name
	}
	entries := []entry{
		{"package", "package $1"},
		{"type", "type ${1:Name} {\n\t$0\n}"},
		{"enum", "enum ${1:Name} {\n\t$0\n}"},
		{"error", "error ${1|" + strings.Join(categories, ",") + "|} ${2:Name}"},
		{"scalar", "scalar ${1:Name} ${2|" + strings.Join(semantic.ScalarPrimitives(), ",") + "|}"},
		{"service", "service ${1:Name} {\n\t$0\n}"},
		{"mcp", "mcp ${1:Name} {\n\t$0\n}"},
		{"extend", "extend ${1|service,mcp|} ${2:Name} {\n\t$0\n}"},
		{"middleware", "middleware ${1:Name}"},
		{"event", "event ${1:Name} {\n\tpayload ${2:Payload}\n}"},
		{"request", "request ${1:Type}"},
		{"ask", "ask ${1:Type}"},
		{"response", "response ${1:Type}"},
		{"payload", "payload ${1:Type}"},
		{"map", "map<${1:string}, ${2:string}>"},
		{"get", "get ${1:Name} /${2:path} {\n\trequest  ${3:Req}\n\tresponse ${4:Resp}\n}"},
		{"post", "post ${1:Name} /${2:path} {\n\trequest  ${3:Req}\n\tresponse ${4:Resp}\n}"},
		{"put", "put ${1:Name} /${2:path} {\n\trequest  ${3:Req}\n\tresponse ${4:Resp}\n}"},
		{"patch", "patch ${1:Name} /${2:path} {\n\trequest  ${3:Req}\n\tresponse ${4:Resp}\n}"},
		{"delete", "delete ${1:Name} /${2:path} {\n\trequest  ${3:Req}\n\tresponse ${4:Resp}\n}"},
		{"head", "head ${1:Name} /${2:path} {\n\tresponse ${3:Resp}\n}"},
		{"options", "options ${1:Name} /${2:path} {\n\tresponse ${3:Resp}\n}"},
		{"tool", "tool ${1:Name} {\n\trequest  ${2:Req}\n\tresponse ${3:Resp}\n}"},
		{"prompt", "prompt ${1:Name} {\n\trequest  ${2:Req}\n\tresponse ${3:Text}\n}"},
		{"resource", "resource ${1:Name} /${2:path}/{${3:id}} {\n\trequest  ${4:Req}\n\tresponse ${5:Resp}\n}"},
		{"true", ""},
		{"false", ""},
		{"null", ""},
	}
	keep := make(map[string]bool, len(want))
	for _, w := range want {
		keep[w] = true
	}
	out := make([]protocol.CompletionItem, 0, len(want))
	for _, e := range entries {
		if !keep[e.label] {
			continue
		}
		item := protocol.CompletionItem{
			Label: e.label,
			Kind:  protocol.CompletionItemKindKeyword,
		}
		if e.snippet != "" {
			item.InsertText = e.snippet
			item.InsertTextFormat = protocol.InsertTextFormatSnippet
		}
		out = append(out, item)
	}
	return out
}

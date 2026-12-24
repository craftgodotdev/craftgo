package lsp

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"

	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// blockForms spell a design once with a service and once with an mcp block of
// each kind of member: BLOCK is the word of the block, MEMBER what declares a
// member of it, WORD that member's word, UPPER the word in upper case and OTHER
// the other block's.
var blockForms = []*strings.Replacer{
	strings.NewReplacer("BLOCK", "service", "MEMBER", "post", "WORD", "post", "UPPER", "POST", "OTHER", "tool"),
	strings.NewReplacer("BLOCK", "mcp", "MEMBER", `@doc("d") tool`, "WORD", "tool", "UPPER", "TOOL", "OTHER", "post"),
	strings.NewReplacer("BLOCK", "mcp", "MEMBER", `@doc("d") prompt`, "WORD", "prompt", "UPPER", "PROMPT", "OTHER", "post"),
	strings.NewReplacer("BLOCK", "mcp", "MEMBER", `@doc("d") resource`, "WORD", "resource", "UPPER", "RESOURCE", "OTHER", "post"),
}

// renameAt answers `textDocument/rename` at the cursor mark of marked, as
// [openMarked] opens it, with the new text of each file it edits, by base name.
func renameAt(t *testing.T, path, marked, name string) (map[string]string, error) {
	t.Helper()
	s, u, pos := openMarked(t, path, marked)
	res, err := callHandler(t, s, protocol.MethodTextDocumentRename, protocol.RenameParams{TextDocumentPositionParams: docAt(u, pos), NewName: name})
	edit, _ := res.(*protocol.WorkspaceEdit)
	if edit == nil {
		return nil, err
	}
	after := map[string]string{}
	for file, edits := range edit.Changes {
		p := uriToPath(string(file))
		after[filepath.Base(p)] = edited(readFileT(t, p), edits)
	}
	return after, err
}

// edited returns src with edits made, which stand in source order.
func edited(src string, edits []protocol.TextEdit) string {
	for _, e := range slices.Backward(edits) {
		start, end := e.Range.Start, e.Range.End
		src = src[:offsetFromLSP(src, start.Line, start.Character)] + e.NewText + src[offsetFromLSP(src, end.Line, end.Character):]
	}
	return src
}

// A block, and a type its members name, is found and renamed in every file that
// names it, from an extend header too.
func TestABlockAcrossFiles(t *testing.T) {
	for _, form := range blockForms {
		files := map[string]string{
			"types.craftgo": "package shop\n\ntype Req { id string }\n",
			"desk.craftgo":  form.Replace("package shop\n\nBLOCK Desk {\n\tMEMBER Track { request Req }\n}\n"),
			"late.craftgo":  form.Replace("package shop\n\nextend BLOCK Desk {\n\tMEMBER Late { request Req }\n}\n"),
		}
		design := designProject(t, files)
		for _, c := range []struct{ file, name, declared string }{
			{"desk.craftgo", "Desk", "desk.craftgo"},
			{"late.craftgo", "Desk", "desk.craftgo"},
			{"types.craftgo", "Req", "types.craftgo"},
			{"desk.craftgo", "Req", "types.craftgo"},
		} {
			path, marked := filepath.Join(design, c.file), strings.Replace(files[c.file], c.name, cursorMark+c.name, 1)
			locs := definitionAt(t, path, marked)
			if len(locs) != 1 || filepath.Base(uriToPath(string(locs[0].URI))) != c.declared {
				t.Errorf("%q: definition = %+v, want one in %s", marked, locs, c.declared)
			}
			want := map[string]string{}
			for file, src := range files {
				if strings.Contains(src, c.name) {
					want[file] = strings.ReplaceAll(src, c.name, "Renamed")
				}
			}
			if got, err := renameAt(t, path, marked, "Renamed"); err != nil || !maps.Equal(got, want) {
				t.Errorf("%q: renamed to %q, %v, want %q", marked, got, err, want)
			}
		}
	}
}

// A word of an mcp block says what it means there, in an `extend mcp` too; a
// service's clauses keep their own text, under an `extend` without its word too.
func TestHoverOnTheWordsOfAnMCPBlock(t *testing.T) {
	const src = "package x\n\ntype Req { id string }\n\nservice S { get A /a { request Req } }\n\n" +
		"mcp M {\n\ttool T {\n\t\trequest Req\n\t\tresponse Req\n\t}\n}\n\nextend mcp M { tool U { response Req } }\n\n" +
		"extend S { get B /b { response Req } }\n"
	for at, want := range map[string]string{
		"|mcp M {\n":       "Model Context Protocol",
		"|tool T":          "by its snake_case name",
		"|request Req\n":   "the arguments the AI gives the tool",
		"|response Req\n":  "the AI gets its JSON as text",
		"extend |mcp":      "Model Context Protocol",
		"U { |response":    "the AI gets its JSON as text",
		"A /a { |request":  "the type a method binds and validates",
		"B /b { |response": "the type a method returns",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); !strings.Contains(got, want) {
			t.Errorf("hover at %q = %q, want it to mention %q", at, got, want)
		}
	}
}

// `ask` says what it means where a clause of a tool starts, below a clause
// without its type too, and nothing where it is a name.
func TestHoverOnAsk(t *testing.T) {
	const src = "package x\n\ntype Req { ask string }\n\nenum E { ask }\n\nservice S { get A /ask {} }\n\n" +
		"mcp M {\n\ttool ask {\n\t\trequest ask.Req\n\t\task Req\n\t}\n}\n\nextend mcp M { tool U { ask Req } }\n"
	for at, want := range map[string]string{
		"|ask Req\n":     "the form the logic of a tool can put to the user",
		"U { as|k Req":   "the form the logic of a tool can put to the user",
		"ask R|eq }":     "```craftgo\ntype Req\n```",
		"|tool ask":      "`tool Name { request Type ask Type response Type }`",
		"tool |ask":      "**`ask`**",
		"{ a|sk string":  "**field `Req.ask`**\n\n```craftgo\nask string\n```\n",
		"enum E { |ask":  "",
		"get A /|ask":    "",
		"request |ask.R": "",
	} {
		got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1))
		if got != want && (want == "" || !strings.Contains(got, want)) {
			t.Errorf("hover at %q = %q, want %q", at, got, want)
		}
	}
	if got := hoverAt(t, "", "package x\n\nmcp M {\n\ttool T {\n\t\trequest\n\t\task| Req\n"); !strings.Contains(got, "`ask Type`") {
		t.Errorf("hover below a request without its type = %q", got)
	}
}

// The words of a prompt say what they mean there, whatever member stands before
// it, and those of a tool beside it keep their text.
func TestHoverOnTheWordsOfAPrompt(t *testing.T) {
	const src = "package x\n\ntype Req { q string }\nscalar Text string\n\nmcp M {\n\tprompt P {\n\t\trequest Req\n\t\tresponse Text\n\t}\n\n" +
		"\ttool T { request Req response Req }\n}\n\nextend mcp M { prompt Q { response Text } }\n"
	for at, want := range map[string]string{
		"|prompt P":          "a text the user of an AI client picks",
		"|request Req\n":     "the arguments the user gives the prompt",
		"|response Text\n":   "the text the prompt puts into the conversation",
		"T { |request":       "the arguments the AI gives the tool",
		"Req |response Req":  "the AI gets its JSON as text",
		"M { |prompt Q":      "a text the user of an AI client picks",
		"Q { |response Text": "the text the prompt puts into the conversation",
		"|mcp M {\n":         "tools, prompts and resources for AI clients",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); !strings.Contains(got, want) {
			t.Errorf("hover at %q = %q, want it to mention %q", at, got, want)
		}
	}
}

// The name of a prompt shows what a client is told of it, as a tool's does.
func TestHoverOnAPrompt(t *testing.T) {
	const src = "package x\n\nscalar Text string\n\nmcp M {\n\t// Not told.\n\t@doc(\"Find a gift.\")\n\tprompt GiftIdeas { response Text }\n}\n\n" +
		"@deprecated\nextend mcp M {\n\tprompt Text { response Text }\n}\n"
	for at, want := range map[string]string{
		"prompt Gift|Ideas": "**`gift_ideas`** - Find a gift.",
		"prompt T|ext":      "**`text`** - Deprecated.",
		"response T|ext":    "```craftgo\nscalar Text string\n```",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); got != want {
			t.Errorf("hover at %q = %q, want %q", at, got, want)
		}
	}
}

// The words of a resource say what they mean there, those of its path nothing.
func TestHoverOnTheWordsOfAResource(t *testing.T) {
	const src = "package x\n\ntype Req { id string }\n\nmcp M {\n\tresource R /resource/{id} {\n\t\trequest Req\n\t\tresponse Req\n\t}\n\n" +
		"\tprompt P { request Req }\n}\n\nextend mcp M { resource Q { response Req } }\n"
	for at, want := range map[string]string{
		"|resource R":       "the path, which is `/` and the resource's kebab-cased name when it has none",
		"|request Req\n":    "the variables of the resource's path",
		"|response Req\n":   "of a scalar or an enum over `string` the text itself",
		"P { |request":      "the arguments the user gives the prompt",
		"M { |resource Q":   "data an AI client reads by its URI",
		"Q { |response Req": "what the resource holds",
		"/|resource/":       "",
		"{|id}":             "",
	} {
		got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1))
		if !strings.Contains(got, want) || want == "" && got != "" {
			t.Errorf("hover at %q = %q, want it to mention %q", at, got, want)
		}
	}
}

// The name of a resource shows its URI too, whatever routes the block.
func TestHoverOnAResource(t *testing.T) {
	const src = "package x\n\nscalar Text string\n\n@prefix(\"/ai\")\nmcp ShopDesk {\n\t// Not told.\n\t@doc(\"One product.\")\n\tresource ProductPage /products/{id}/ {}\n}\n\n" +
		"@deprecated\nextend mcp ShopDesk {\n\tresource ReturnPolicy { response Text }\n\n\tresource Text /{lang}/text {}\n}\n"
	for at, want := range map[string]string{
		"resource Product|Page": "**`product_page`** at `shop-desk://products/{id}` - One product.",
		"resource |Return":      "**`return_policy`** at `shop-desk://return-policy` - Deprecated.",
		"resource T|ext":        "**`text`** at `shop-desk://{lang}/text` - Deprecated.",
		"response T|ext":        "```craftgo\nscalar Text string\n```",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); got != want {
			t.Errorf("hover at %q = %q, want %q", at, got, want)
		}
	}
}

// A tool's name shows the name, the `@doc` and the deprecation an AI client is
// told, never a comment, whatever else is spelt like it; a method's name shows
// nothing.
func TestHoverOnATool(t *testing.T) {
	const src = "package x\n\ntype Req { id string }\n\nservice S { get Fetch /f {} }\n\n" +
		"mcp M {\n\t// Not told.\n\t@doc(\"Lists them.\")\n\ttool ListSKUs { request Req }\n\n\t// Not told.\n\ttool string {}\n}\n\n" +
		"@deprecated(\"Call list_skus.\")\nextend mcp M {\n\t@doc(\"Another.\")\n\ttool Req {}\n\n\ttool {}\n}\n"
	for at, want := range map[string]string{
		"tool List|SKUs": "**`list_skus`** - Lists them.",
		"tool str|ing":   "**`string`**",
		"tool R|eq":      "**`req`** - Another.\n\nDeprecated: Call list_skus.",
		"request R|eq":   "```craftgo\ntype Req\n```",
		"get Fe|tch":     "",
		"tool |{":        "",
	} {
		if got := hoverAt(t, "", strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)); got != want {
			t.Errorf("hover at %q = %q, want %q", at, got, want)
		}
	}
}

// The type a member names after its word is found and renamed in every file
// that names it, from the clause too; a word, a member and a package spelt like
// it stay.
func TestAClauseAcrossFiles(t *testing.T) {
	files := map[string]string{
		"ask/ask.craftgo": "package ask\n\ntype Ask { ask string }\n",
		"shop/a.craftgo":  "package shop\n\ntype Ask { ask ask.Ask }\n",
		"shop/b.craftgo": "package shop\n\nmcp Desk {\n\t@doc(\"d\")\n\ttool Ask { ask Ask }\n}\n\n" +
			"extend mcp Desk {\n\t@doc(\"d\")\n\ttool AskAgain {\n\t\task ask.Ask\n\t\tresponse Ask\n\t}\n\n\t@doc(\"d\")\n\tprompt Ask {\n\t\trequest Ask\n\t}\n}\n",
	}
	design := designProject(t, files)
	path := filepath.Join(design, "shop", "b.craftgo")
	for at, c := range map[string]struct {
		declared string
		renamed  map[string]string
	}{
		"ask |Ask }": {"a.craftgo", map[string]string{
			"a.craftgo": strings.Replace(files["shop/a.craftgo"], "type Ask", "type Sure", 1),
			"b.craftgo": strings.NewReplacer("ask Ask", "ask Sure", "request Ask", "request Sure", "response Ask", "response Sure").Replace(files["shop/b.craftgo"]),
		}},
		"ask.|Ask": {"ask.craftgo", map[string]string{
			"ask.craftgo": strings.Replace(files["ask/ask.craftgo"], "type Ask", "type Sure", 1),
			"a.craftgo":   strings.Replace(files["shop/a.craftgo"], "ask.Ask", "ask.Sure", 1),
			"b.craftgo":   strings.Replace(files["shop/b.craftgo"], "ask.Ask", "ask.Sure", 1),
		}},
	} {
		src := files["shop/b.craftgo"]
		marked := strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1)
		if locs := definitionAt(t, path, marked); len(locs) != 1 || filepath.Base(uriToPath(string(locs[0].URI))) != c.declared || locs[0].Range.Start.Line != 2 {
			t.Errorf("%s: definition = %+v, want line 3 of %s", at, locs, c.declared)
		}
		if got, err := renameAt(t, path, marked, "Sure"); err != nil || !maps.Equal(got, c.renamed) {
			t.Errorf("%s: renamed to %q, %v, want %q", at, got, err, c.renamed)
		}
	}
}

// The outline spells a block with its own word and lists its tools.
func TestOutlineOfAnMCPBlock(t *testing.T) {
	view := parseSnapshot("t.craftgo", "package x\n\nmcp Desk {\n\ttool Track { request Req response Resp }\n\ttool Ask {}\n}\n\nextend mcp Desk {}\n")
	var got []string
	for _, sym := range documentSymbols(view) {
		got = append(got, fmt.Sprintf("%s: %s", sym.Kind, sym.Detail))
		for _, tool := range sym.Children {
			got = append(got, fmt.Sprintf("%s: %s", tool.Kind, tool.Detail))
		}
	}
	want := []string{"Interface: mcp Desk", "Method: tool Track (Req → Resp)", "Method: tool Ask", "Interface: extend mcp Desk"}
	if !slices.Equal(got, want) {
		t.Errorf("outline = %q, want %q", got, want)
	}
}

// The outline spells a prompt with its own word, and rename takes no member and
// no word, whatever it is spelt like.
func TestPromptsInTheOutlineAndRename(t *testing.T) {
	const src = "package x\n\nscalar Text string\n\nmcp Desk {\n\ttool Text { response Text }\n\tprompt GiftIdeas { request Req response Text }\n\tprompt prompt {}\n}\n"
	var got []string
	for _, m := range documentSymbols(parseSnapshot("t.craftgo", src))[1].Children {
		got = append(got, m.Detail)
	}
	if want := []string{"tool Text (→ Text)", "prompt GiftIdeas (Req → Text)", "prompt prompt"}; !slices.Equal(got, want) {
		t.Errorf("outline = %q, want %q", got, want)
	}
	for _, at := range []string{"tool |Text", "|prompt GiftIdeas", "prompt |GiftIdeas", "|prompt prompt", "prompt |prompt"} {
		if got, err := renameAt(t, filepath.Join(t.TempDir(), "t.craftgo"), strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1), "Other"); got != nil || err != nil {
			t.Errorf("rename at %q = %q, %v, want none", at, got, err)
		}
	}
}

// The outline spells a resource with its own word, and rename takes no member
// and no word of a path, and leaves them alone when it renames the type they are
// spelt like.
func TestResourcesInTheOutlineAndRename(t *testing.T) {
	const src = "package x\n\ntype page { id string }\n\nmcp Desk {\n\tresource page /page/{page} { request page response page }\n\tresource resource {}\n}\n"
	var got []string
	for _, m := range documentSymbols(parseSnapshot("t.craftgo", src))[1].Children {
		got = append(got, m.Detail)
	}
	if want := []string{"resource page (page → page)", "resource resource"}; !slices.Equal(got, want) {
		t.Errorf("outline = %q, want %q", got, want)
	}
	path := filepath.Join(t.TempDir(), "t.craftgo")
	for _, at := range []string{"|resource page", "resource |page", "/|page/", "{|page}", "|resource resource", "resource |resource"} {
		if got, err := renameAt(t, path, strings.Replace(src, strings.Replace(at, cursorMark, "", 1), at, 1), "Other"); got != nil || err != nil {
			t.Errorf("rename at %q = %q, %v, want none", at, got, err)
		}
	}
	mustWrite(t, path, src)
	want := strings.NewReplacer("type page", "type Other", "request page", "request Other", "response page", "response Other").Replace(src)
	if got, err := renameAt(t, path, strings.Replace(src, "request page", "request |page", 1), "Other"); err != nil || got["t.craftgo"] != want {
		t.Errorf("renamed to %q, %v, want %q", got, err, want)
	}
}

// A block with a resource, in an `extend mcp` too, takes no name the analyser
// refuses as the scheme of its URIs; one without takes it, beside such a block too.
func TestRenameOfABlockWithResources(t *testing.T) {
	const src = "package x\n\nscalar Text string\n\nmcp |Desk {\n\ttool Track {}\n}\n\nextend mcp Desk { MEMBER Policy { response Text } }\n\n" +
		"mcp Other { resource Page { response Text } }\n"
	for member, taken := range map[string][]string{
		"resource": {"Files", "Http2"},
		"prompt":   {"File", "HTTP", "Https", "Files", "Http2"},
	} {
		var got []string
		for _, name := range []string{"File", "HTTP", "Https", "Files", "Http2"} {
			_, err := renameAt(t, filepath.Join(t.TempDir(), "t.craftgo"), strings.Replace(src, "MEMBER", member, 1), name)
			var refusal *jsonrpc2.Error
			switch {
			case err == nil:
				got = append(got, name)
			case !errors.As(err, &refusal) || refusal.Code != jsonrpc2.InvalidParams || !strings.Contains(err.Error(), "URIs the scheme"):
				t.Errorf("rename of a block with a %s to %s: %v, want an InvalidParams error that names the scheme", member, name, err)
			}
		}
		if !slices.Equal(got, taken) {
			t.Errorf("a block with a %s takes %q, want %q", member, got, taken)
		}
	}
}

// The outline of a tool shows its form between its request and its response,
// and nothing for a clause without its type.
func TestOutlineOfAnAsk(t *testing.T) {
	view := parseSnapshot("t.craftgo", "package x\n\nmcp Desk {\n\ttool Refund { request Req response Order ask forms.Refund }\n"+
		"\ttool Close { ask Sure }\n\ttool Open { ask Sure response Resp }\n\ttool Half { request Req ask }\n}\n")
	var got []string
	for _, tool := range documentSymbols(view)[0].Children {
		got = append(got, tool.Detail)
	}
	want := []string{"tool Refund (Req ask forms.Refund → Order)", "tool Close (ask Sure)", "tool Open (ask Sure → Resp)", "tool Half (Req)"}
	if !slices.Equal(got, want) {
		t.Errorf("outline = %q, want %q", got, want)
	}
}

// A buffer being typed has as many syntax errors, the same outline and the same
// references with an mcp block as with a service in its place.
func TestHalfTypedBlocksReadAlike(t *testing.T) {
	const (
		head  = "package x\n\ntype Req {\n\tid string\n}\n\n"
		block = "BLOCK B {\n\tMEMBER T { request Req }\n}\n"
	)
	for label, src := range map[string]string{
		"stray brace above":           "}\n\n" + block,
		"type open above":             "type Open {\n\ta string\n\n" + block,
		"event open above":            "event Ev {\n\tpayload Req\n\n" + block,
		"service open above":          "service S {\n\tget A /z {}\n\n" + block,
		"method open above":           "service S {\n\tget A /z {\n\n}\n\n" + block,
		"no name":                     "BLOCK {\n}\n",
		"word alone":                  "BLOCK",
		"word above a type":           "BLOCK\n\ntype Z { a Req }\n",
		"extend alone":                "extend BLOCK\n",
		"extend above a type":         "extend BLOCK\n\ntype Z { a Req }\n",
		"extend without a name":       "extend BLOCK {\n}\n",
		"member alone":                "BLOCK B {\n\tWORD\n}\n",
		"member without a name":       "BLOCK B {\n\tMEMBER {\n\t\trequest Req\n\t}\n}\n",
		"member half typed":           "BLOCK B {\n\tpo\n}\n",
		"member above a member":       "BLOCK B {\n\tWORD\n\tMEMBER T { request Req }\n}\n",
		"member open above a member":  "BLOCK B {\n\tMEMBER A {\n\t\trequest Req\n\tMEMBER T { request Req }\n}\n",
		"block open above a type":     "BLOCK B {\n\tMEMBER T { request Req }\n\ntype Z { a Req }\n",
		"upper-case member":           "BLOCK B {\n\tUPPER T { request Req }\n}\n",
		"member of the other block":   "BLOCK B {\n\tOTHER T { request Req }\n}\n",
		"request without its type":    "BLOCK B {\n\tMEMBER T {\n\t\trequest\n\t}\n\tMEMBER U { request Req }\n}\n",
		"clause cut in the middle":    "BLOCK B {\n\tMEMBER T {\n\t\trequ\n\t}\n\tMEMBER U { request Req }\n}\n",
		"decorator without arguments": "@middlewares(\nBLOCK B {\n\tMEMBER T { request Req }\n}\n",
	} {
		t.Run(label, func(t *testing.T) {
			var got []string
			for _, form := range blockForms {
				src := form.Replace(head + src)
				broken := 0
				for _, d := range bufferDiagnostics(src) {
					if code, _ := d.Code.(string); strings.HasPrefix(code, "syntax/") {
						broken++
					}
				}
				var names []string
				for _, sym := range documentSymbols(parseSnapshot("t.craftgo", src)) {
					names = append(names, sym.Name)
					for _, member := range sym.Children {
						names = append(names, sym.Name+"."+member.Name)
					}
				}
				s, u, pos := openMarked(t, "", strings.Replace(src, "Req", cursorMark+"Req", 1))
				uses, err := callHandler(t, s, protocol.MethodTextDocumentReferences, protocol.ReferenceParams{TextDocumentPositionParams: docAt(u, pos)})
				if err != nil {
					t.Fatal(err)
				}
				if broken == 0 {
					t.Errorf("%q has no syntax error", src)
				}
				got = append(got, fmt.Sprintf("%d syntax errors, symbols %q, Req named %d times", broken, names, len(uses.([]protocol.Location))))
			}
			for _, mcp := range got[1:] {
				if got[0] != mcp {
					t.Errorf("with a service: %s\nwith an mcp block: %s", got[0], mcp)
				}
			}
		})
	}
}

// `mcp` and `tool` still name what a design names: a package, a field, an enum
// value, a service, beside an mcp block too.
func TestMCPWordsStayNames(t *testing.T) {
	const desk = "package mcp\n\nmcp Desk {\n\t@doc(\"d\")\n\ttool Track {\n\t\trequest tool.Item\n\t\tresponse\n\t\ttool.Item\n\t}\n}\n\n" +
		"service mcp { get A /mcp/{tool} { request Q } }\n\nextend service mcp { get B /tool {} }\n\n" +
		"type Q {\n\ttool string\n\tmcp tool.Item @query\n}\n\nenum E {\n\tmcp\n\ttool\n}\n"
	view := parseSnapshot("t.craftgo", desk)
	for _, c := range []struct {
		text string
		nth  int
		want semantic.DeclKind
	}{
		{"mcp", 1, 0}, {"Desk", 1, semantic.MCPDecls}, {"tool", 2, semantic.TypeRefDecls}, {"tool", 3, semantic.TypeRefDecls},
		{"mcp", 3, semantic.ServiceDecls}, {"tool", 4, 0}, {"mcp", 5, semantic.ServiceDecls},
		{"tool", 6, 0}, {"mcp", 6, 0}, {"tool", 7, semantic.TypeRefDecls}, {"mcp", 7, 0}, {"tool", 8, 0},
	} {
		if got := lookupKindAt(view, nthToken(t, view, c.text, c.nth)); got != c.want {
			t.Errorf("%s #%d resolves among %v, want %v", c.text, c.nth, got, c.want)
		}
	}
	if diags := bufferDiagnostics("package x\n\nscalar mcp string\n"); len(diags) != 1 || !strings.Contains(diags[0].Message, `"Mcp"`) {
		t.Errorf("diagnostics of a scalar mcp = %+v, want one that asks for Mcp", diags)
	}
}

// So do the words of the members and `ask`, below a member that takes them for
// a type as well.
func TestMemberWordsStayNames(t *testing.T) {
	const design = "package WORD\n\nmcp Desk {\n\t@doc(\"d\")\n\ttool Track {\n\t\trequest WORD.Item\n\t\tresponse\n\t\tWORD.Item\n\t}\n}\n\n" +
		"service WORD { get A /WORD/{WORD} { request Q } }\n\nextend service WORD { get B /WORD {} }\n\n" +
		"type Q {\n\tWORD string\n\tid WORD.Item @query\n}\n\nenum E {\n\tWORD\n}\n\nscalar Item string\n"
	kinds := []semantic.DeclKind{
		0, semantic.TypeRefDecls, semantic.TypeRefDecls, semantic.ServiceDecls, 0, 0, semantic.ServiceDecls, 0, 0, semantic.TypeRefDecls, 0,
	}
	for _, word := range []string{"ask", "prompt", "resource"} {
		src := strings.ReplaceAll(design, "WORD", word)
		view := parseSnapshot("t.craftgo", src)
		for i, want := range kinds {
			if got := lookupKindAt(view, nthToken(t, view, word, i+1)); got != want {
				t.Errorf("%s #%d resolves among %v, want %v", word, i+1, got, want)
			}
		}
		for _, d := range bufferDiagnostics(src) {
			if code, _ := d.Code.(string); strings.HasPrefix(code, "syntax/") {
				t.Errorf("a design that names things %s: %s", word, d.Message)
			}
		}
	}
}

// cutDSL is a design with every word of an mcp block, in the places they stand
// as names too.
const cutDSL = `package ask

type Form { ask bool }

mcp Desk {
	@doc("Refund an order.")
	@middlewares(tool, ask)
	tool Refund {
		request  ask.Order
		ask      Form
		response Order
	}

	@timeout(5s)
	prompt GiftIdeas { request prompt.Req response Text }

	resource Product /products/{id}/resource {
		request  resource.Key
		response catalog.Product
	}
}

extend mcp Desk { @doc("d") tool ask { ask ask.Form } prompt prompt { response prompt } resource resource { response tool } }
`

// No request panics or fails at any byte of a design that ends there, nor at any
// byte of the whole one.
func TestRequestsAtEveryByteOfADesign(t *testing.T) {
	ask := func(method, marked string) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s at the mark of %q panicked: %v", method, marked, r)
			}
		}()
		s, u, pos := openMarked(t, "", marked)
		if _, err := callHandler(t, s, method, docAt(u, pos)); err != nil {
			t.Errorf("%s at the mark of %q: %v", method, marked, err)
		}
	}
	for i := range len(cutDSL) + 1 {
		for _, method := range []string{
			protocol.MethodTextDocumentCompletion, protocol.MethodTextDocumentHover, protocol.MethodTextDocumentDefinition,
			protocol.MethodTextDocumentReferences, protocol.MethodTextDocumentPrepareRename, protocol.MethodTextDocumentDocumentSymbol,
		} {
			ask(method, cutDSL[:i]+cursorMark)
			ask(method, cutDSL[:i]+cursorMark+cutDSL[i:])
		}
	}
}

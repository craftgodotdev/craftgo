package lsp

import (
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Renaming a declaration rewrites it and every use in the buffer.
func TestRenameRewritesEveryUse(t *testing.T) {
	u := uri.New("file:///t.craftgo")
	src := "package x\n\ntype Greeter {\n\tid string\n}\n\ntype Holder {\n\tg Greeter\n}\n"
	s := &server{docs: map[uri.URI]string{u: src}}
	res, err := callHandler(t, s, protocol.MethodTextDocumentRename, protocol.RenameParams{
		TextDocumentPositionParams: docAt(u, protocol.Position{Line: 2, Character: 5}),
		NewName:                    "Welcomer",
	})
	if err != nil {
		t.Fatal(err)
	}
	edit, _ := res.(*protocol.WorkspaceEdit)
	if edit == nil || len(edit.Changes[u]) != 2 {
		t.Fatalf("rename = %+v, want the declaration and the use", res)
	}
	for _, e := range edit.Changes[u] {
		if got := rangeText(src, e.Range); got != "Greeter" || e.NewText != "Welcomer" {
			t.Errorf("edit replaces %q with %q", got, e.NewText)
		}
	}
}

// Rename takes a new name only when it lexes as one identifier the
// declaration may hold: no reserved word, no built-in, no name another
// declaration holds, and an upper-case one but for a service or an mcp block. A
// refusal is an InvalidParams error.
func TestRenameAcceptsOnlyANameTheDeclarationMayHold(t *testing.T) {
	u := uri.New("file:///t.craftgo")
	src := "package x\n\ntype Greeter { id string }\n\ntype Holder { g Greeter }\n\nmiddleware Auth\n\nservice Api { get A /a {} }\n\nmcp Desk {}\n"
	s := &server{docs: map[uri.URI]string{u: src}}
	rename := func(line, char uint32, newName string) error {
		t.Helper()
		_, err := callHandler(t, s, protocol.MethodTextDocumentRename, protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentURI(u)},
				Position:     protocol.Position{Line: line, Character: char},
			},
			NewName: newName,
		})
		return err
	}
	for _, name := range []string{"Welcomer", "X1", "Greeter"} {
		if err := rename(2, 5, name); err != nil {
			t.Errorf("rename to %q refused: %v", name, err)
		}
	}
	for _, name := range []string{"service", "get", "payload", "1x", "a-b", " Welcomer", "", "_x", "x1", "string", "datetime", "Holder", "Auth", "Api"} {
		err := rename(2, 5, name)
		var rpcErr *jsonrpc2.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc2.InvalidParams {
			t.Errorf("rename to %q: error %v, want an InvalidParams error", name, err)
		}
	}
	if err := rename(8, 8, "api"); err != nil {
		t.Errorf("a service takes a lower-case name, refused: %v", err)
	}
	if err := rename(10, 4, "desk"); err != nil {
		t.Errorf("an mcp block takes a lower-case name, refused: %v", err)
	}
	if err := rename(10, 4, "Api"); err == nil {
		t.Error("an mcp block renamed to a service's name was accepted")
	}
	if err := rename(6, 11, "Greeter"); err == nil {
		t.Error("a middleware renamed to a type's name was accepted")
	}
}

// Renaming a role, from its enum, from an `@roles` or from a field's value,
// rewrites the member and every name of it, and nothing else spelt like it. It
// takes no name another member holds. A member of any other enum is not renamed.
func TestRenameOfARole(t *testing.T) {
	want := map[string]string{
		"account.craftgo": strings.ReplaceAll(rolesDSL["account/account.craftgo"], "Seller", "Vendor"),
		"orders.craftgo": strings.NewReplacer("@example(Seller)", "@example(Vendor)", "@roles(Admin, Seller)", "@roles(Admin, Vendor)", "[Seller]", "[Vendor]").
			Replace(rolesDSL["orders/orders.craftgo"]),
	}
	rename := func(manifest, file, at, name string) (map[string]string, error) {
		t.Helper()
		path, _ := rolesProject(t, manifest)
		return renameAt(t, filepath.Join(filepath.Dir(path), "..", filepath.FromSlash(file)), strings.Replace(rolesDSL[file], strings.Replace(at, cursorMark, "", 1), at, 1), name)
	}
	for at, file := range map[string]string{
		"Sel|ler = ":             "account/account.craftgo",
		"@default(Sel|ler)":      "account/account.craftgo",
		"@roles(Admin, Sel|ler)": "orders/orders.craftgo",
		"@example(Sel|ler)":      "orders/orders.craftgo",
	} {
		if got, err := rename(rolesManifest, file, at, "Vendor"); err != nil || !maps.Equal(got, want) {
			t.Errorf("%s: renamed to %q, %v, want %q", at, got, err, want)
		}
		var refusal *jsonrpc2.Error
		if _, err := rename(rolesManifest, file, at, "Admin"); !errors.As(err, &refusal) || refusal.Code != jsonrpc2.InvalidParams {
			t.Errorf("%s: rename to another member's name: %v, want an InvalidParams error", at, err)
		}
		if got, err := rename(layoutOnly, file, at, "Vendor"); got != nil || err != nil {
			t.Errorf("%s: without security.roles renamed to %q, %v, want none", at, got, err)
		}
	}
	if got, err := rename(rolesManifest, "orders/orders.craftgo", "@default(Sel|ler)", "Vendor"); got != nil || err != nil {
		t.Errorf("a member of another enum renamed to %q, %v, want none", got, err)
	}
}

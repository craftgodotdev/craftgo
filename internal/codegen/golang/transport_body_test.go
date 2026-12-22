package golang

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bodySrc holds a body whose members the handler checks, one it decodes straight, a route-filled
// member and a type-parameter field over a list.
const bodySrc = `package design
type Item { sku string  qty int? }
type Box<T> { v T  opt T? }
type Make { name string  items Item[]  boxed Box<Item[]> }
type Loose { note string?  size int? @default(3) }
type Plain { note string? }
type Rename { id string  name string }
service S {
	post Make /make { request Make }
	post Loose /loose { request Loose }
	post Plain /plain { request Plain }
	put Rename /things/{id} { request Rename }
}`

// generateBodies writes bodySrc's handlers and returns the segment's transport directory.
func generateBodies(t *testing.T) string {
	t.Helper()
	pkg := analyze(t, bodySrc)
	root := t.TempDir()
	if err := generateTransport(pkg, sampleConfig(), root, nil); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "internal/transport/s")
}

// A body with a required or defaulted member decodes into its wire struct; one with optional
// members only, none defaulted, decodes straight into the request.
func TestBodyDecodesThroughItsWireStruct(t *testing.T) {
	dir := generateBodies(t)
	mk := readGen(t, dir, "make.go")
	mustParseGo(t, mk)
	mustContainAll(t, mk,
		"var _b makeWire",
		"if _m := _b.to(&req); _m != \"\" {",
		"server.WriteValidationError(w, r, server.MissingMember(_m))",
	)
	mustContainNone(t, mk, "Decode(r.Body, &req)")
	loose := readGen(t, dir, "loose.go")
	mustContainAll(t, loose, "var _b looseWire")
	mustContainNone(t, loose, "__d")
	plain := readGen(t, dir, "plain.go")
	mustContainNone(t, plain, "Wire")
	mustContainAll(t, plain, "server.JSON().Decode(r.Body, &req)")
}

// The wire struct checks each required member at its JSON path, decodes a type-parameter `T?`
// over a list behind a pointer as the request type holds it, and leaves a member the route fills
// unchecked.
func TestBodyWireStructs(t *testing.T) {
	dir := generateBodies(t)
	src := readGen(t, dir, bodyFile)
	mustParseGo(t, src)
	mustContainAll(t, collapseSpace(src),
		"type makeWire struct {",
		"Items []itemWire `json:\"items\"`",
		"Boxed *boxItemListWire `json:\"boxed\"`",
		"Opt *[]itemWire `json:\"opt\"`",
		"func (w *boxItemListWire) to(dst *types.Box[[]types.Item]) string {",
		"dst.Opt = new([]types.Item)",
		"return \"items.\" + _p",
		"return \"name\"",
	)
	_, rename, ok := strings.Cut(src, "func (w *renameWire) to")
	if !ok {
		t.Fatalf("no renameWire:\n%s", src)
	}
	mustContainNone(t, rename, `return "id"`)
	mustContainAll(t, rename, `return "name"`)
}

// A required member typed by a parameter whose argument is a raw scalar is checked as a raw member
// is: null is no value.
func TestBodyRawTypeArgument(t *testing.T) {
	pkg := analyze(t, `package design
scalar RawBlob bytes @format(raw)
type Box<T> { v T }
type Req { b Box<RawBlob>  c Box<int> }
service S { post Make /make { request Req } }`)
	root := t.TempDir()
	if err := generateTransport(pkg, sampleConfig(), root, nil); err != nil {
		t.Fatal(err)
	}
	src := readGen(t, filepath.Join(root, "internal/transport/s"), bodyFile)
	mustParseGo(t, src)
	_, raw, ok := strings.Cut(src, "func (w *boxRawBlobWire) to")
	if !ok {
		t.Fatalf("no boxRawBlobWire:\n%s", src)
	}
	raw, _, _ = strings.Cut(raw, "\n}\n")
	mustContainAll(t, collapseSpace(raw), `if len(w.V) == 0 || string(w.V) == "null" { return "v" }`)
}

// A text with a backquote, which would end a raw string, is spelled as a quoted one.
func TestRawString(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":1}`:  "`{\"a\":1}`",
		"a `word`": "\"a `word`\"",
	} {
		if got := rawString(in); got != want {
			t.Errorf("rawString(%q) = %s, want %s", in, got, want)
		}
	}
}

// A segment whose bodies all decode straight writes no wire file.
func TestBodyFileOnlyWhenAWireStructIs(t *testing.T) {
	pkg := analyze(t, `package design
type Loose { note string? }
service S { post Loose /loose { request Loose } }`)
	root := t.TempDir()
	if err := generateTransport(pkg, sampleConfig(), root, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal/transport/s", bodyFile)); !os.IsNotExist(err) {
		t.Errorf("want no %s: %v", bodyFile, err)
	}
}

// Services a @group puts in one directory share one bodyFile, holding the wire structs of every
// one of their handlers, a type they share declared once.
func TestBodyFileOfServicesSharingADirectory(t *testing.T) {
	pkg := analyze(t, `package design
type Item { sku string }
type Order { items Item[] }
type Session { items Item[]  token string }
@group("checkout")
service Orders { post Create /orders { request Order } }
@group("checkout")
service Sessions { post Open /sessions { request Session } }`)
	root := t.TempDir()
	if err := generateTransport(pkg, sampleConfig(), root, nil); err != nil {
		t.Fatal(err)
	}
	src := readGen(t, filepath.Join(root, "internal/transport/checkout"), bodyFile)
	mustParseGo(t, src)
	mustContainAll(t, src, "type orderWire struct {", "type sessionWire struct {")
	if n := strings.Count(src, "type itemWire struct {"); n != 1 {
		t.Errorf("itemWire declared %d times:\n%s", n, src)
	}
}

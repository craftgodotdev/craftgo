package docs

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// hiddenDesign hides a method, a service and an extend block. Secret, Filter,
// Level, Missing, PageOfSecret and the Internal scheme reach only hidden
// methods; Shared and Bearer reach a visible one too, Token is reached by the
// unused Keep, and Orphan by nothing.
const hiddenDesign = `package app
type Shared { id string }
type Secret { key string }
type Token { v string }
type Keep { tok Token }
type Orphan { note string }
type Page<T> { items T[] }
enum Level {
    Low
    High
}
type Filter { level Level @query }
error NotFound Missing
error Conflict Clash

@security(Bearer)
service Public {
    get List /items { response Page<Shared> }
    @errors(Clash)
    post Make /items { request Shared  response Shared }
    @hidden
    @security(Internal)
    @errors(Missing)
    get Peek /peek { request Filter  response Page<Secret> }
}

@hidden
@security(Internal)
service Ops {
    post Rotate /rotate { request Secret  response Shared }
    post Mint /mint { response Token }
}

@hidden
extend service Public {
    post Drop /drop { request Secret }
}`

// A hidden method leaves the document with each schema and security scheme
// only hidden methods use; what a visible method or no method uses stays.
func TestHiddenMethodsLeaveTheDocument(t *testing.T) {
	doc := genDoc(t, map[string]string{"app/app.craftgo": hiddenDesign}, &config.Config{})
	paths := slices.Sorted(maps.Keys(doc.Paths.Map()))
	if !slices.Equal(paths, []string{"/items"}) {
		t.Errorf("paths = %v, want only /items", paths)
	}
	schemas := slices.Sorted(maps.Keys(doc.Components.Schemas))
	want := []string{"ClashErr", "Keep", "ListRespBody", "MakeReqBody", "MakeRespBody", "Orphan", "PageOfShared", "Shared", "Token"}
	if !slices.Equal(schemas, want) {
		t.Errorf("schemas = %v\nwant      %v", schemas, want)
	}
	schemes := slices.Sorted(maps.Keys(doc.Components.SecuritySchemes))
	if !slices.Equal(schemes, []string{"Bearer"}) {
		t.Errorf("security schemes = %v, want [Bearer]", schemes)
	}
}

// The document of hidden methods refs no schema it lacks.
func TestHiddenMethodsLeaveNoDanglingRef(t *testing.T) {
	body := generateOpenAPIToString(t, hiddenDesign)
	declared := declaredSchemaNames(body)
	for _, ref := range schemaRefNames(body) {
		if !declared[ref] {
			t.Errorf("$ref %q has no component schema\n%s", ref, body)
		}
	}
	mustContainNone(t, body, "Peek", "Rotate", "Mint", "Drop", "Internal", "Secret", "Missing")
}

// A hidden method shares an OpenAPI path with a visible one without an error:
// the document holds only the visible one.
func TestHiddenMethodSharesAPathWithAVisibleOne(t *testing.T) {
	doc := genDoc(t, map[string]string{
		"app/app.craftgo": `package app
type Resp { ok bool }
@prefix("/{$}")
service S { get A / { response Resp } }
@hidden
service T { get B / { response Resp } }`,
	}, &config.Config{})
	op := doc.Paths.Value("/").Get
	if op == nil || op.OperationID != "A" {
		t.Fatalf("GET / = %+v, want operation A", op)
	}
}

// Hiding every method leaves an empty document of the unused declarations.
func TestEveryMethodHidden(t *testing.T) {
	doc := genDoc(t, map[string]string{
		"app/app.craftgo": `package app
type Req { id string }
type Unused { id string }
@hidden
service S { post Make /m { request Req } }`,
	}, &config.Config{})
	if n := doc.Paths.Len(); n != 0 {
		t.Errorf("paths = %d, want none", n)
	}
	schemas := slices.Sorted(maps.Keys(doc.Components.Schemas))
	if !slices.Equal(schemas, []string{"Unused"}) {
		t.Errorf("schemas = %v, want [Unused]", schemas)
	}
	if body, err := marshalDocument(doc); err != nil || !strings.Contains(string(body), "paths: {}") {
		t.Errorf("document = %s (%v), want empty paths", body, err)
	}
}

// A declaration a hidden method reaches only where the document writes it
// in place - a map key, a response cookie, a basePath variable - leaves with it.
func TestHiddenInlineUsesLeave(t *testing.T) {
	const basePath = "/api/{tenant}"
	root, files := projectFiles(t, map[string]string{
		"app/app.craftgo": `package app
enum Key {
    A
    B
}
enum Mood {
    Glad
    Sad
}
enum Region {
    Eu
    Us
}
type Counts { counts map<Key, int> }
type Tagged {
    ok   bool
    mood Mood @cookie("mood")
}
type Ten { tenant string @path }
type Scoped { tenant Region @path }
type Resp { ok bool }
service S {
    get Shown /shown { request Ten  response Resp }
    @hidden
    get Count /count { request Ten  response Counts }
    @hidden
    get Tag /tag { request Ten  response Tagged }
    @hidden
    get Scope /scope { request Scoped  response Resp }
}`,
	})
	proj, diags := semantic.AnalyzeProject(files, semantic.Options{DesignRoot: root, BasePath: basePath})
	for _, d := range diags {
		if d.Severity == lexer.SeverityError {
			t.Fatalf("semantic: %v", d)
		}
	}
	doc, err := buildProjectDocument(proj, &config.Config{OpenAPI: config.OpenAPI{BasePath: basePath}})
	if err != nil {
		t.Fatal(err)
	}
	schemas := slices.Sorted(maps.Keys(doc.Components.Schemas))
	if want := []string{"Resp", "ShownRespBody"}; !slices.Equal(schemas, want) {
		t.Errorf("schemas = %v, want %v", schemas, want)
	}
}

// A mixin a documented method's generic request reaches stays, though the
// request writes its fields in place and a hidden method answers it.
func TestHiddenKeepsMixinOfShownGeneric(t *testing.T) {
	doc := genDoc(t, map[string]string{
		"app/app.craftgo": `package app
type Base { b string }
type Item { v string }
type R { ok bool }
type Box<T> {
    Base
    q    string @query
    item T
}
service S {
    post V /v { request Box<Item>  response R }
    @hidden
    get H /h { response Base }
}`,
	}, &config.Config{})
	if _, ok := doc.Components.Schemas["Base"]; !ok {
		t.Errorf("Base dropped; schemas = %v", slices.Sorted(maps.Keys(doc.Components.Schemas)))
	}
}

// A tool is no operation: the document of a design with an mcp block is, byte for byte, the one it
// has without the block and what only its tools use - a type, an enum, a scalar, a map key, a
// generic instance, a mixin, an error - whatever the names of the block and its tools.
func TestToolsLeaveTheDocument(t *testing.T) {
	const app = `package shop
type Shared { id string }
type Orphan { note string }
type Page<T> { items T[] }
error Conflict Clash
@doc("Orders.")
service Orders {
	@errors(Clash)
	post Find /find { request Shared  response Page<Shared> }
	get Track /track { response Shared }
}`
	const toolTypes = `package shop
enum Kind { Big  Small }
enum Key { A  B }
scalar Code string
type Base { base string }
type Only {
	Base
	kind   Kind
	code   Code
	by     map<Key, int>
	kinds  Page<Kind>
	shared Shared
}
type Hint { text string }
error NotFound Missing { hint Hint }
`
	document := func(src map[string]string) string {
		t.Helper()
		doc, err := buildProjectDocument(analyzeFiles(t, src), &config.Config{})
		if err != nil {
			t.Fatal(err)
		}
		body, err := marshalDocument(doc)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	want := document(map[string]string{"shop/shop.craftgo": app})
	mustContainAll(t, want, "title: shop", "ClashErr:", "Orphan:", "PageOfShared:", "FindReqBody:", "operationId: Find\n", "- Orders")
	for name, tools := range map[string]map[string]string{
		"in the services' package": {"shop/tools.craftgo": toolTypes + `
@doc("Shopping.")
mcp Assistant {
	@doc("Find.") @errors(Missing, Clash) tool Find { request Only  response Page<Only> }
}
extend mcp Assistant {
	@doc("Track.") tool Track { request Shared  response Shared }
}`},
		"in a package before it": {"ai/ai.craftgo": `package ai
@doc("Shopping.")
mcp Assistant { @doc("Find.") tool Find { request shop.Shared  response shop.Page<shop.Shared> } }`},
	} {
		tools["shop/shop.craftgo"] = app
		if got := document(tools); got != want {
			t.Errorf("tools %s change the document:\n%s", name, firstDiff(want, got))
		}
	}
}

// A design of tools and no method has an empty document of the unused declarations, named after its
// first package that holds more than mcp blocks, else after its first.
func TestDocumentOfToolsAlone(t *testing.T) {
	const (
		block = "@doc(\"A.\") mcp %s { @doc(\"Do.\") tool Do { %s } }"
		app   = "package app\ntype Req { id string }\ntype Unused { id string }"
	)
	for _, c := range []struct {
		ai, app, title string
		schemas        []string
	}{
		{"package ai\n" + fmt.Sprintf(block, "A", "request app.Req"), app, "app", []string{"Unused"}},
		{"package ai\n" + fmt.Sprintf(block, "A", ""), "package app\n" + fmt.Sprintf(block, "B", ""), "ai", nil},
		{"package ai\ntype Kept { id string }\n" + fmt.Sprintf(block, "A", "request app.Req"), app, "ai", []string{"Kept", "Unused"}},
		{"package ai", app, "ai", []string{"Req", "Unused"}},
	} {
		doc, err := buildProjectDocument(analyzeFiles(t, map[string]string{"ai/ai.craftgo": c.ai, "app/app.craftgo": c.app}), &config.Config{})
		if err != nil {
			t.Fatal(err)
		}
		schemas := slices.Sorted(maps.Keys(doc.Components.Schemas))
		if doc.Info.Title != c.title || doc.Paths.Len() != 0 || !slices.Equal(schemas, c.schemas) {
			t.Errorf("%s: title %q, %d paths, schemas %v; want %q, none, %v", c.ai, doc.Info.Title, doc.Paths.Len(), schemas, c.title, c.schemas)
		}
	}
}

// documentOf returns the document of the design in src.
func documentOf(t *testing.T, src map[string]string) string {
	t.Helper()
	doc, err := buildProjectDocument(analyzeFiles(t, src), &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	body, err := marshalDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// What a tool asks the user for is in no operation: a type, an enum, a scalar, a mixin or a generic
// instance only a form uses leaves the document, one of another package too, and what a method uses
// as well stays as it is.
func TestFormsLeaveTheDocument(t *testing.T) {
	const app = `package shop
scalar Note string @maxLength(80)
enum Why { Broken  Late }
type Base { note Note }
type Orphan { id string }
type TrackReq { why Why }
service Orders {
	post Find /find { request Base }
	get Track /track/{why} { request TrackReq  response Base }
}`
	want := documentOf(t, map[string]string{"shop/shop.craftgo": app})
	mustContainAll(t, want, "Base:", "Note:", "Why:", "Orphan:", "FindReqBody:")
	got := documentOf(t, map[string]string{
		"shop/shop.craftgo": app,
		"shop/assistant.craftgo": `package shop
scalar Cents int64
enum Pay { Card  Cash }
type Form<T> { Base  why Why  more T }
type Refund { Form<Cents>  pay Pay }
@doc("Shopping.")
mcp Assistant { @doc("Refund.") tool Refund { ask Refund } }
extend mcp Assistant {
	@doc("Swap.") tool Swap { ask Form<support.Size> }
	@doc("Say.") tool Say { ask support.Reply }
}`,
		"support/s.craftgo": `package support
scalar Text string
enum Size { Big  Small }
type Reply { text Text  base shop.Note }`,
	})
	if got != want {
		t.Errorf("the forms change the document:\n%s", firstDiff(want, got))
	}
}

// A prompt is no operation: a type, an enum, a scalar, a mixin or a generic instance only a prompt
// uses leaves the document, and what a method uses as well stays as it is.
func TestPromptsLeaveTheDocument(t *testing.T) {
	const app = `package shop
scalar Note string @maxLength(80)
enum Why { Broken  Late }
type Base { note Note? }
service Orders {
	get Find /find { request Base }
	get Track /track/{why} { request Track  response Base }
}
type Track { why Why }`
	want := documentOf(t, map[string]string{"shop/shop.craftgo": app})
	mustContainAll(t, want, "Base:", "Note:", "Why:")
	got := documentOf(t, map[string]string{
		"shop/shop.craftgo": app,
		"shop/assistant.craftgo": `package shop
enum Pay { Card  Cash }
type Ask<T> { Base  why Why  more T }
@doc("Shopping.")
mcp Assistant { @doc("Greet.") prompt Greet { request Ask<Pay>  response support.Text } }
extend mcp Assistant {
	@doc("Bye.") prompt Bye { request Base  response Note }
	@doc("Find.") prompt Find { response support.Text }
}`,
		"support/s.craftgo": "package support\nscalar Text string",
	})
	if got != want {
		t.Errorf("the prompts change the document:\n%s", firstDiff(want, got))
	}
}

// A resource is no operation, though it has a path as a method has: what only a resource uses leaves
// the document, and what a method uses as well stays as it is.
func TestResourcesLeaveTheDocument(t *testing.T) {
	const app = `package shop
scalar Slug string @maxLength(80)
type Product { slug Slug }
type Lookup { slug Slug }
service Orders {
	get Find /products/{slug} { request Lookup  response Product }
}`
	want := documentOf(t, map[string]string{"shop/shop.craftgo": app})
	mustContainAll(t, want, "Slug:", "FindRespBody:", "/products/{slug}:")
	got := documentOf(t, map[string]string{
		"shop/shop.craftgo": app,
		"shop/assistant.craftgo": `package shop
enum Mood { Good  Bad }
type Page<T> { Product  more T[] }
type Of { slug Slug  mood Mood }
@doc("Shopping.")
mcp Assistant {
	@doc("A product.") resource Find /products/{slug} { request Lookup  response Product }
	@doc("A page.") resource Page /pages/{slug}/{mood} { request Of  response Page<support.Note> }
}
extend mcp Assistant { @doc("The mood.") resource Mood { response Mood } }`,
		"support/s.craftgo": "package support\nscalar Note string",
	})
	if got != want {
		t.Errorf("the resources change the document:\n%s", firstDiff(want, got))
	}
}

// A form is dropped under the name the document gives it where two packages share one.
func TestAFormOfASharedNameLeavesTheDocument(t *testing.T) {
	doc := genDoc(t, map[string]string{
		"shop/shop.craftgo": `package shop
type Form { id string }
service Orders { get Find /find { response Form } }
@doc("Shopping.")
mcp Assistant { @doc("Refund.") tool Refund { ask forms.Form } }`,
		"forms/forms.craftgo": "package forms\ntype Form { why string }",
	}, &config.Config{})
	if got, want := slices.Sorted(maps.Keys(doc.Components.Schemas)), []string{"FindRespBody", "ShopForm"}; !slices.Equal(got, want) {
		t.Errorf("schemas = %v, want %v", got, want)
	}
}

package docs

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// analyzeFiles analyses the design in src, which may have warnings: an argument without a `@doc` is one.
func analyzeFiles(t *testing.T, src map[string]string) *semantic.Project {
	t.Helper()
	root, files := projectFiles(t, src)
	proj, diags := semantic.AnalyzeProject(files, semantic.Options{DesignRoot: root})
	for _, d := range diags {
		if d.Severity == lexer.SeverityError {
			t.Fatalf("semantic: %v", d)
		}
	}
	return proj
}

// toolSchemas returns the schema of each tool of proj by the tool's name.
func toolSchemas(t *testing.T, proj *semantic.Project) map[string]string {
	t.Helper()
	schemas, err := ToolSchemas(proj)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, block := range proj.MCPBlocks() {
		for _, tool := range block.Methods {
			out[tool.Name] = schemas[tool]
		}
	}
	return out
}

// schemaKeywordsOf adds to seen every keyword of the JSON Schema v, those of the schemas in it too.
func schemaKeywordsOf(v any, seen map[string]bool) {
	s, _ := v.(map[string]any)
	for keyword, value := range s {
		seen[keyword] = true
		switch keyword {
		case "properties":
			for _, p := range value.(map[string]any) {
				schemaKeywordsOf(p, seen)
			}
		case "allOf":
			for _, member := range value.([]any) {
				schemaKeywordsOf(member, seen)
			}
		case "items", "additionalProperties", "propertyNames":
			schemaKeywordsOf(value, seen)
		}
	}
}

// Each kind of field is written in place with the limits of its type and its own, and described by
// its `@doc` and its type's, never by a comment.
func TestToolArgumentOfEachKind(t *testing.T) {
	const decls = `package a
// The comment of Color.
@doc("A colour.")
enum Color {
	Red @doc("As a <rose> & more.")
	// The comment of Green.
	Green
}
enum Level {
	Low = 1 @doc("The\nlowest.")
	Mid = 3
	High = 5 @deprecated("use Mid")
}
// The comment of Slug.
@doc("Lower case.")
scalar Slug string @length(2, 40) @pattern("^[a-z]+$") @format(email)
scalar Money int64 @gte(0) @multipleOf(5)
scalar Ratio float32 @gt(0.1)
scalar Key bytes @maxLength(32)
@doc("A stored file.")
scalar Stored bytes @format(raw)
@doc("A place.")
@mutuallyExclusive(lat, code)
type Point {
	// The comment of lat.
	lat  float64? @doc("Degrees north.")
	code string?  @json("plus_code")
}
type Page<T> { items T[]  next T? }
type Stamp { by string  @doc("Who did it.") }
type Tagged { Stamp  id int }
type Node { id string  parent Node? @sensitive }
`
	const (
		color = `"description":"A colour.\n\nRed: As a <rose> & more.","enum":["Red","Green"],"type":"string"`
		level = `"description":"1 = Low: The lowest.\n3 = Mid\n5 = High: Deprecated: use Mid"`
		slug  = `"description":"Lower case.","format":"email","maxLength":40,"minLength":2,"pattern":"^[a-z]+$","type":"string"`
		point = `"properties":{"lat":{"description":"Degrees north.","format":"double","type":["number","null"]},"plus_code":{"type":["string","null"]}}`
		group = `At most one of the parameters lat, plus_code may be set.`
	)
	rows := []struct {
		key, typed, want string
		optional         bool
	}{
		{"str", `string`, `{"type":"string"}`, false},
		{"flag", `bool`, `{"type":"boolean"}`, false},
		{"i", `int`, `{"type":"integer"}`, false},
		{"i8", `int8`, `{"maximum":127,"minimum":-128,"type":"integer"}`, false},
		{"i32", `int32`, `{"format":"int32","maximum":2147483647,"minimum":-2147483648,"type":"integer"}`, false},
		{"i64", `int64`, `{"format":"int64","type":"integer"}`, false},
		{"u64", `uint64`, `{"maximum":18446744073709551615,"minimum":0,"type":"integer"}`, false},
		{"f32", `float32`, `{"exclusiveMaximum":340282356779733661637539395458142568448,"exclusiveMinimum":-340282356779733661637539395458142568448,"format":"float","type":"number"}`, false},
		{"f64", `float64`, `{"format":"double","type":"number"}`, false},
		{"when", `datetime`, `{"format":"date-time","type":"string"}`, false},
		{"blob", `bytes`, `{"contentEncoding":"base64","type":"string"}`, false},
		{"free", `any`, `{}`, false},
		{"raw", `bytes? @format(raw)`, `{"description":"raw encoded value"}`, true},

		{"opt", `string?`, `{"type":["string","null"]}`, true},
		{"nul", `string @nullable`, `{"type":["string","null"]}`, false},
		{"def", `int @default(5)`, `{"default":5,"type":"integer"}`, true},
		{"doc", "string @doc(`\nTwo\nlines.\n`)", `{"description":"Two\nlines.","type":"string"}`, false},
		{"blank", `string @doc("  ")`, `{"type":"string"}`, false},
		{"old", `string @doc("Old.") @deprecated("use str")`, `{"deprecated":true,"description":"Old.\n\nDeprecated: use str","type":"string"}`, false},
		{"other-name", `string @json("other-name")`, `{"type":"string"}`, false},

		{"color", `Color`, `{` + color + `}`, false},
		{"level", `Level? @doc("How high.")`, `{"description":"How high.\n\n1 = Low: The lowest.\n3 = Mid\n5 = High: Deprecated: use Mid","enum":[1,3,5,null],"type":["integer","null"]}`, true},
		{"far", `b.Color @default(Blue)`, `{"default":"BLUE","enum":["RED","BLUE"],"type":"string"}`, true},
		{"slug", `Slug`, `{` + slug + `}`, false},
		{"narrow", `Slug @minLength(3) @maxLength(50) @pattern("^x") @format(uuid)`, `{"allOf":[{"pattern":"^x"},{"format":"uuid"}],"description":"Lower case.","format":"email","maxLength":40,"minLength":3,"pattern":"^[a-z]+$","type":"string"}`, false},
		{"price", `Money? @gte(10) @multipleOf(2) @lte(9007199254740993)`, `{"allOf":[{"multipleOf":2}],"format":"int64","maximum":9007199254740993,"minimum":10,"multipleOf":5,"type":["integer","null"]}`, true},
		{"ratio", `Ratio @lte(0.7)`, `{"exclusiveMinimum":0.10000000149011612,"format":"float","maximum":0.7,"type":"number"}`, false},
		{"key", `Key @minLength(2) @doc("The key.")`, `{"contentEncoding":"base64","description":"The key.\n\nDecodes to at most 32 bytes.\n\nDecodes to at least 2 bytes.","type":"string"}`, false},
		{"stored", `Stored?`, `{"description":"A stored file.\n\nraw encoded value"}`, true},

		{"big", `int64 @range(-9223372036854775808.0, 9223372036854775807.0) @multipleOf(9007199254740993) @default(9007199254740993)`, `{"default":9007199254740993,"format":"int64","maximum":9223372036854775807,"minimum":-9223372036854775808,"multipleOf":9007199254740993,"type":"integer"}`, true},
		{"example", `Color @example(Green)`, `{"description":"A colour.\n\nRed: As a <rose> & more.","enum":["Red","Green"],"examples":["Green"],"type":"string"}`, false},
		{"example_list", `Level[] @example([High])`, `{"examples":[[5]],"items":{` + level + `,"enum":[1,3,5],"type":"integer"},"type":"array"}`, false},
		{"example_null", `any @example(null)`, `{"examples":[null]}`, false},

		{"list", `Slug[] @minItems(1) @maxItems(9) @uniqueItems @doc("Slugs.")`, `{"description":"Slugs.","items":{` + slug + `},"maxItems":9,"minItems":1,"type":"array","uniqueItems":true}`, false},
		{"grid", `int8[][]?`, `{"items":{"items":{"maximum":127,"minimum":-128,"type":"integer"},"type":"array"},"type":["array","null"]}`, true},
		{"by_name", `map<string, int?> @minItems(2)`, `{"additionalProperties":{"type":["integer","null"]},"minProperties":2,"type":"object"}`, false},
		{"by_number", `map<uint8, Color?>`, `{"additionalProperties":{"description":"A colour.\n\nRed: As a <rose> & more.","enum":["Red","Green",null],"type":["string","null"]},"propertyNames":{"pattern":"^[0-9]+$","type":"string"},"type":"object"}`, false},
		{"by_money", `map<Money, bool>`, `{"additionalProperties":{"type":"boolean"},"propertyNames":{"pattern":"^[+-]?[0-9]+$","type":"string"},"type":"object"}`, false},
		{"by_slug", `map<Slug, bool>`, `{"additionalProperties":{"type":"boolean"},"propertyNames":{` + slug + `},"type":"object"}`, false},
		{"by_color", `map<Color, bool>`, `{"additionalProperties":{"type":"boolean"},"propertyNames":{` + color + `},"type":"object"}`, false},
		{"by_level", `map<Level, bool>`, `{"additionalProperties":{"type":"boolean"},"propertyNames":{` + level + `,"enum":["1","3","5"],"type":"string"},"type":"object"}`, false},

		{"at", `Point? @doc("Where.")`, `{"additionalProperties":false,"description":"Where.\n\nA place.\n\n` + group + `",` + point + `,"type":["object","null"]}`, true},
		{"places", `map<string, Point?>`, `{"additionalProperties":{"additionalProperties":false,"description":"A place.\n\n` + group + `",` + point + `,"type":["object","null"]},"type":"object"}`, false},
		{"page", `Page<bool[]>`, `{"additionalProperties":false,"properties":{"items":{"items":{"items":{"type":"boolean"},"type":"array"},"type":"array"},"next":{"items":{"type":"boolean"},"type":["array","null"]}},"required":["items"],"type":"object"}`, false},
		{"tagged", `Tagged`, `{"additionalProperties":false,"properties":{"by":{"description":"Who did it.","type":"string"},"id":{"type":"integer"}},"required":["by","id"],"type":"object"}`, false},
		{"node", `Node`, `{"additionalProperties":false,"properties":{"id":{"type":"string"}},"required":["id"],"type":"object"}`, false},
	}
	var fields strings.Builder
	want := map[string]string{}
	var required []string
	for _, r := range rows {
		fields.WriteString("\t// A comment.\n\t" + strings.ReplaceAll(r.key, "-", "_") + " " + r.typed + "\n")
		want[r.key] = r.want
		if !r.optional {
			required = append(required, r.key)
		}
	}
	schema := toolSchemas(t, analyzeFiles(t, map[string]string{
		"a/a.craftgo": decls + "type Req {\n" + fields.String() + "\tsecret string @sensitive\n}\n@doc(\"A.\")\nmcp A { @doc(\"Do.\") tool Do { request Req } }",
		"b/b.craftgo": "package b\nenum Color { Red = \"RED\"  Blue = \"BLUE\" }",
	}))["Do"]

	var got struct {
		Properties map[string]json.RawMessage
		Required   []string
	}
	if err := json.Unmarshal([]byte(schema), &got); err != nil {
		t.Fatalf("%v: %s", err, schema)
	}
	for key, w := range want {
		if g := string(got.Properties[key]); g != w {
			t.Errorf("%s = %s\nwant %s", key, g, w)
		}
	}
	if len(got.Properties) != len(want) {
		t.Errorf("arguments = %v, want %v", slices.Sorted(maps.Keys(got.Properties)), slices.Sorted(maps.Keys(want)))
	}
	if !slices.Equal(got.Required, required) {
		t.Errorf("required = %v, want %v", got.Required, required)
	}

	// Keywords of JSON Schema 2020-12 alone, without `$ref`, `anyOf` and `oneOf`.
	var tree any
	if err := json.Unmarshal([]byte(schema), &tree); err != nil {
		t.Fatal(err)
	}
	keywords := map[string]bool{}
	schemaKeywordsOf(tree, keywords)
	if got, want := slices.Sorted(maps.Keys(keywords)), []string{
		"additionalProperties", "allOf", "contentEncoding", "default", "deprecated", "description", "enum", "examples",
		"exclusiveMaximum", "exclusiveMinimum", "format", "items", "maxItems", "maxLength", "maximum", "minItems",
		"minLength", "minProperties", "minimum", "multipleOf", "pattern", "properties", "propertyNames", "required",
		"type", "uniqueItems",
	}; !slices.Equal(got, want) {
		t.Errorf("keywords = %v\nwant %v", got, want)
	}
}

// The root is a closed object that always lists its properties, described by the request type's
// `@doc`, then the groups its fields are in, those of a mixin of another package included.
func TestToolSchemaRoot(t *testing.T) {
	got := toolSchemas(t, analyzeFiles(t, map[string]string{
		"a/a.craftgo": `package a
type Empty {}
@doc("Find an order.")
@deprecated("use Get")
@requiresOneOf(id, number)
type Find {
	b.Stamp
	id     string?
	number int?    @json("order_number")
}
type Box<T> { value T }
@doc("A.")
mcp A {
	@doc("None.") tool None {}
	@doc("Empty.") tool Nothing { request Empty }
	@doc("Find.") tool Find { request Find }
}
extend mcp A { @doc("Boxed.") tool Boxed { request Box<b.Stamp> } }`,
		"b/b.craftgo": `package b
@mutuallyExclusive(trace, span)
type Meta { trace string?  span string? }
type Stamp { Meta }`,
	}))
	const (
		none  = `{"additionalProperties":false,"properties":{},"type":"object"}`
		text  = `{"type":["string","null"]}`
		meta  = `"span":` + text + `,"trace":` + text
		group = `At most one of the parameters trace, span may be set.`
	)
	for name, want := range map[string]string{
		"None":    none,
		"Nothing": none,
		"Find": `{"additionalProperties":false,"deprecated":true,"description":"Find an order.\n\nDeprecated: use Get\n\n` + group +
			`\n\nAt least one of the parameters id, order_number must be set.","properties":{"id":` + text +
			`,"order_number":{"type":["integer","null"]},` + meta + `},"type":"object"}`,
		"Boxed": `{"additionalProperties":false,"properties":{"value":{"additionalProperties":false,"description":"` + group +
			`","properties":{` + meta + `},"type":"object"}},"required":["value"],"type":"object"}`,
	} {
		if got[name] != want {
			t.Errorf("%s = %s\nwant %s", name, got[name], want)
		}
	}
}

// Each tool gets the types its own package names, where the document cannot tell them apart: two of
// one name, one named like another's component, two generic instances of one component name.
func TestToolSchemasNeedNoComponentNames(t *testing.T) {
	proj := analyzeFiles(t, map[string]string{
		"shared/s.craftgo": `package shared
type User { a string }
type Page<T> { items T[] }
@doc("Shared.")
mcp Shared { @doc("Get.") tool Get { request User } }`,
		"api/a.craftgo": `package api
type User { b int }
type SharedUser { c bool }
type IntArray { d int }
type Req {
	mine   User
	theirs shared.User
	other  SharedUser
	lists  shared.Page<int[]>
	types  shared.Page<IntArray>
}
@doc("Api.")
mcp Api { @doc("Do.") tool Do { request Req } }`,
	})
	if len(projectMergeCollisions(proj)) == 0 {
		t.Error("the document tells the types apart, so the design shows nothing")
	}
	object := func(property, schema string) string {
		return `{"additionalProperties":false,"properties":{"` + property + `":` + schema + `},"required":["` + property + `"],"type":"object"}`
	}
	list := func(items string) string { return object("items", `{"items":`+items+`,"type":"array"}`) }
	const integer = `{"type":"integer"}`
	want := map[string]string{
		"Get": object("a", `{"type":"string"}`),
		"Do": `{"additionalProperties":false,"properties":{"lists":` + list(`{"items":`+integer+`,"type":"array"}`) +
			`,"mine":` + object("b", integer) + `,"other":` + object("c", `{"type":"boolean"}`) +
			`,"theirs":` + object("a", `{"type":"string"}`) + `,"types":` + list(object("d", integer)) +
			`},"required":["mine","theirs","other","lists","types"],"type":"object"}`,
	}
	if got := toolSchemas(t, proj); !maps.Equal(got, want) {
		t.Errorf("schemas = %v\nwant      %v", got, want)
	}
}

// A JSON Schema validator reads a tool's schema as the handler reads its arguments.
func TestToolSchemaAdmitsWhatTheToolTakes(t *testing.T) {
	text := toolSchemas(t, analyzeFiles(t, map[string]string{"a/a.craftgo": `package a
enum Level { Low = 1  High = 5 }
scalar Code string @length(2, 4) @pattern("^[a-z]+$")
type Point { x int  y int? }
type Req {
	code  Code   @pattern("^x")
	level Level?
	at    Point?
	seen  map<Level, Point>?
	many  int8[]? @maxItems(2)
}
@doc("A.")
mcp A { @doc("Do.") tool Do { request Req } }`}))["Do"]
	var schema openapi3.Schema
	if err := json.Unmarshal([]byte(text), &schema); err != nil {
		t.Fatal(err)
	}
	for args, valid := range map[string]bool{
		`{"code":"xy"}`:                       true,
		`{"code":"xyzwv"}`:                    false,
		`{"code":"x1"}`:                       false,
		`{"code":"ab"}`:                       false,
		`{"code":null}`:                       false,
		`{}`:                                  false,
		`{"code":"xy","other":1}`:             false,
		`{"code":"xy","level":5}`:             true,
		`{"code":"xy","level":null}`:          true,
		`{"code":"xy","level":2}`:             false,
		`{"code":"xy","at":{"x":1,"y":null}}`: true,
		`{"code":"xy","at":null,"seen":null,"many":null}`: true,
		`{"code":"xy","at":{"y":1}}`:                      false,
		`{"code":"xy","at":{"x":1,"z":1}}`:                false,
		`{"code":"xy","seen":{"1":{"x":1},"5":{"x":2}}}`:  true,
		`{"code":"xy","seen":{"2":{"x":1}}}`:              false,
		`{"code":"xy","seen":{"1":{"x":1,"deep":{}}}}`:    false,
		`{"code":"xy","many":[-128,127]}`:                 true,
		`{"code":"xy","many":[128]}`:                      false,
		`{"code":"xy","many":[1,2,3]}`:                    false,
	} {
		var v any
		if err := json.Unmarshal([]byte(args), &v); err != nil {
			t.Fatal(err)
		}
		if err := schema.VisitJSON(v, openapi3.EnableJSONSchema2020()); (err == nil) != valid {
			t.Errorf("%s: valid = %v, want %v (%v)", args, err == nil, valid, err)
		}
	}
}

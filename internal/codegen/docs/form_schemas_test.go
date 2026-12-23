package docs

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// formSchemas returns the schema of the form of each tool of proj by the tool's name.
func formSchemas(t *testing.T, proj *semantic.Project) map[string]string {
	t.Helper()
	schemas, err := FormSchemas(proj)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for tool, schema := range schemas {
		out[tool.Name] = schema
	}
	return out
}

// askUser has the SDK's client put a form of schema to a user who accepts it with content, and
// returns what the client sends back: the client refuses a type, a format or a value to pick that no
// form may have, and an answer that breaks the schema.
func askUser(t *testing.T, schema string, content map[string]any) (string, error) {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "ask", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		answer, ok := req.Params.InputResponses["q"].(*sdk.ElicitResult)
		if !ok {
			return &sdk.CallToolResult{InputRequests: sdk.InputRequestMap{"q": &sdk.ElicitParams{Mode: "form", Message: "?", RequestedSchema: json.RawMessage(schema)}}}, nil
		}
		text, err := json.Marshal(answer.Content)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(text)}}}, err
	})
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ClientOptions{
		ElicitationHandler: func(context.Context, *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
			return &sdk.ElicitResult{Action: "accept", Content: content}, nil
		},
	})
	here, there := sdk.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), there, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := client.Connect(t.Context(), here, &sdk.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "ask"})
	if err != nil {
		return "", err
	}
	return res.Content[0].(*sdk.TextContent).Text, nil
}

// Each kind of field a form takes says what it is in the keywords of a form alone, and an answer the
// type takes passes the SDK's client.
func TestFormFieldOfEachKind(t *testing.T) {
	const decls = `package a
// The comment of Way.
@doc("How to pay.")
enum Way {
	// The comment of CashOnDelivery.
	CashOnDelivery = "cod" @doc("Pay the\ncourier.")
	bank_transfer  = "<bank>"
	ViaPOS         = "pos" @deprecated("use Card")
}
enum Bare { Red  dark_red }
@doc("Lower case.")
scalar Slug string @length(2, 40) @pattern("^[a-z]+$") @format(uuid)
scalar Email string @format(email)
scalar Agreed bool
scalar Cents int64 @gt(0) @multipleOf(5)
scalar Ratio float32 @gt(0.1) @lte(0.9)
`
	const way = `"oneOf":[{"const":"cod","title":"Cash on delivery: Pay the courier."},{"const":"<bank>","title":"Bank transfer"},{"const":"pos","title":"Via POS: Deprecated: use Card"}]`
	rows := []struct {
		name, typed, want string
		optional          bool
		answer            any
	}{
		{"str", `string`, `{"type":"string","title":"Str"}`, false, "a"},
		{"flag", `bool`, `{"type":"boolean","title":"Flag"}`, false, false},
		{"whole", `int`, `{"type":"integer","title":"Whole"}`, false, 1},
		{"i8", `int8`, `{"type":"integer","title":"I8","minimum":-128,"maximum":127}`, false, -128},
		{"i64", `int64`, `{"type":"integer","title":"I64"}`, false, 1},
		{"u64", `uint64`, `{"type":"integer","title":"U64","minimum":0,"maximum":18446744073709551615}`, false, 0},
		{"f32", `float32`, `{"type":"number","title":"F32"}`, false, 0.5},
		{"f64", `float64`, `{"type":"number","title":"F64"}`, false, 0.5},
		{"when", `datetime`, `{"type":"string","title":"When","format":"date-time"}`, false, "2026-07-28T10:00:00Z"},

		{"opt", `string?`, `{"type":"string","title":"Opt"}`, true, nil},
		{"nul", `string @nullable`, `{"type":"string","title":"Nul"}`, true, nil},
		{"def", `int? @default(5)`, `{"type":"integer","title":"Def","default":5}`, true, nil},
		{"def_only", `string @default("a & b")`, `{"type":"string","title":"Def only","default":"a & b"}`, true, nil},
		{"off", `bool? @default(false)`, `{"type":"boolean","title":"Off","default":false}`, true, nil},
		{"blank", `string? @default("")`, `{"type":"string","title":"Blank","default":""}`, true, nil},
		{"zero", `float64? @default(0)`, `{"type":"number","title":"Zero","default":0}`, true, nil},
		{"huge", `int64? @default(9007199254740993)`, `{"type":"integer","title":"Huge","default":9007199254740993}`, true, 1},

		{"doc", "string @doc(` Two\n<lines>. `)", `{"type":"string","title":"Doc","description":"Two\n<lines>."}`, false, "a"},
		{"old", `string @doc("Old.") @deprecated("use str")`, `{"type":"string","title":"Old","description":"Old.\n\nDeprecated: use str"}`, false, "a"},
		{"older", `string? @deprecated @example("x")`, `{"type":"string","title":"Older","description":"Deprecated."}`, true, nil},
		{"giftWrap", `bool`, `{"type":"boolean","title":"Gift wrap"}`, false, true},
		{"orderIDs", `string`, `{"type":"string","title":"Order IDs"}`, false, "a"},
		{"renamed", `string @json("re-named <it>")`, `{"type":"string","title":"Renamed"}`, false, "a"},

		{"short", `string @minLength(2) @maxLength(9) @length(3, 12)`, `{"type":"string","title":"Short","minLength":3,"maxLength":9}`, false, "abc"},
		{"code", `string @pattern("^[a-z]+$")`, `{"type":"string","title":"Code"}`, false, "a"},
		{"mail", `string @format(email)`, `{"type":"string","title":"Mail","format":"email"}`, false, "a@b.co"},
		{"link", `string @format(uri)`, `{"type":"string","title":"Link","format":"uri"}`, false, "https://a.co"},
		{"site", `string @format(url)`, `{"type":"string","title":"Site"}`, false, "https://a.co"},
		{"day", `string @format(date)`, `{"type":"string","title":"Day","format":"date"}`, false, "2026-07-28"},
		{"moment", `string @format(datetime)`, `{"type":"string","title":"Moment","format":"date-time"}`, false, "2026-07-28T10:00:00Z"},
		{"phone", `string @format(phone)`, `{"type":"string","title":"Phone"}`, false, "+4912345678"},

		{"range", `int @range(1, 50) @multipleOf(5)`, `{"type":"integer","title":"Range","minimum":1,"maximum":50}`, false, 5},
		{"inside", `int @gt(0) @lt(10)`, `{"type":"integer","title":"Inside","minimum":1,"maximum":9}`, false, 9},
		{"tight", `uint8 @gt(3) @gte(2) @lte(9) @lt(9)`, `{"type":"integer","title":"Tight","minimum":4,"maximum":8}`, false, 4},
		{"above", `int64 @positive`, `{"type":"integer","title":"Above","minimum":1}`, false, 1},
		{"below", `int8 @negative`, `{"type":"integer","title":"Below","minimum":-128,"maximum":-1}`, false, -1},
		{"far", `int64 @gt(9007199254740993)`, `{"type":"integer","title":"Far","minimum":9007199254740994}`, false, int64(9007199254740994)},
		{"part", `float64 @range(0.5, 2)`, `{"type":"number","title":"Part","minimum":0.5,"maximum":2}`, false, 0.5},
		{"open", `float64 @gt(0) @lte(1)`, `{"type":"number","title":"Open","maximum":1}`, false, 1},
		{"tenth", `float32 @lte(0.1)`, `{"type":"number","title":"Tenth","maximum":0.10000000149011612}`, false, 0.1},
		{"open32", `float32 @gte(0) @positive @lt(1)`, `{"type":"number","title":"Open32"}`, false, 0.5},

		{"way", `Way`, `{"type":"string","title":"Way","description":"How to pay.",` + way + `}`, false, "<bank>"},
		{"way_def", `Way? @default(CashOnDelivery) @doc("Pick.")`, `{"type":"string","title":"Way def","description":"Pick.",` + way + `,"default":"cod"}`, true, nil},
		{"bare", `Bare?`, `{"type":"string","title":"Bare","oneOf":[{"const":"Red","title":"Red"},{"const":"dark_red","title":"Dark red"}]}`, true, "dark_red"},
		{"agreed", `Agreed`, `{"type":"boolean","title":"Agreed"}`, false, true},
		{"slug", `Slug @minLength(3)`, `{"type":"string","title":"Slug","description":"Lower case.","minLength":3,"maxLength":40}`, false, "abc"},
		{"slug_doc", `Slug @doc("The slug.")`, `{"type":"string","title":"Slug doc","description":"The slug.","minLength":2,"maxLength":40}`, false, "abc"},
		{"to", `Email? @default("a@b.co")`, `{"type":"string","title":"To","format":"email","default":"a@b.co"}`, true, nil},
		{"cents", `Cents @lte(500)`, `{"type":"integer","title":"Cents","minimum":1,"maximum":500}`, false, 5},
		{"ratio", `Ratio`, `{"type":"number","title":"Ratio","maximum":0.9}`, false, 0.5},
	}
	names := map[string]string{"renamed": "re-named <it>"}
	var fields strings.Builder
	var order, required []string
	answer := map[string]any{}
	for _, r := range rows {
		fields.WriteString("\t// A comment.\n\t" + r.name + " " + r.typed + "\n")
		name := names[r.name]
		if name == "" {
			name = r.name
		}
		order = append(order, `"`+name+`":`+r.want)
		if !r.optional {
			required = append(required, `"`+name+`"`)
		}
		if r.answer != nil {
			answer[name] = r.answer
		}
	}
	got := formSchemas(t, analyzeFiles(t, map[string]string{"a/a.craftgo": decls + "@doc(\"No form tells this.\")\ntype Form {\n" + fields.String() + "}\n@doc(\"A.\")\nmcp A { @doc(\"Do.\") tool Do { ask Form } }"}))["Do"]

	var properties struct{ Properties map[string]json.RawMessage }
	if err := json.Unmarshal([]byte(got), &properties); err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	for _, r := range rows {
		name := r.name
		if names[name] != "" {
			name = names[name]
		}
		if p := string(properties.Properties[name]); p != r.want {
			t.Errorf("%s = %s\nwant %s", name, p, r.want)
		}
	}
	if want := `{"type":"object","properties":{` + strings.Join(order, ",") + `},"required":[` + strings.Join(required, ",") + `]}`; got != want && !t.Failed() {
		t.Errorf("schema = %s\nwant %s", got, want)
	}

	if _, err := askUser(t, got, answer); err != nil {
		t.Errorf("the client refuses the form: %v", err)
	}
	for name := range answer {
		if !slices.Contains(required, `"`+name+`"`) {
			continue
		}
		less := maps.Clone(answer)
		delete(less, name)
		if _, err := askUser(t, got, less); err == nil {
			t.Errorf("the client takes an answer without %s", name)
		}
	}
}

// The fields are those of the type and its mixins where the design has them, of an instance of a
// generic type and of a type of another package, whose names are its own; a type without any is the
// form of a yes or no. A tool without an ask has no form, and one may ask with what another reads.
func TestFormSchemaOfEachType(t *testing.T) {
	proj := analyzeFiles(t, map[string]string{
		"shared/s.craftgo": `package shared
enum Why { Broken  Late }
scalar Note string @maxLength(80)
type Base { why Why  note Note? }
type Form<T> {
	extra T
	Base
	also T?
}`,
		"a/a.craftgo": `package a
enum Why { Mine }
type Refund {
	zone string
	shared.Form<shared.Note>
	amount int @doc("In cents.")
	Sure
	mine Why
}
type Sure { sure bool }
type None {}
@doc("A.")
mcp A {
	@doc("Mixed.") tool Mixed { ask Refund }
	@doc("Instance.") tool Instance { ask shared.Form<Why> }
	@doc("None.") tool Plain { request Refund  ask None  response Refund }
	@doc("No form.") tool Silent { request Refund }
}
@group("more")
extend mcp A { @doc("Extended.") tool Extended { request Sure  ask Sure } }`,
	})
	const (
		note   = `"type":"string","title":"%","maxLength":80}`
		broken = `"why":{"type":"string","title":"Why","oneOf":[{"const":"Broken","title":"Broken"},{"const":"Late","title":"Late"}]}`
		mine   = `"type":"string","title":"%","oneOf":[{"const":"Mine","title":"Mine"}]}`
	)
	property := func(name, schema string) string {
		return `"` + name + `":{` + strings.Replace(schema, "%", strings.ToUpper(name[:1])+name[1:], 1)
	}
	want := map[string]string{
		"Mixed": `{"type":"object","properties":{"zone":{"type":"string","title":"Zone"},` + property("extra", note) + `,` + broken + `,` + property("note", note) + `,` + property("also", note) +
			`,"amount":{"type":"integer","title":"Amount","description":"In cents."},"sure":{"type":"boolean","title":"Sure"},` + property("mine", mine) + `},"required":["zone","extra","why","amount","sure","mine"]}`,
		"Instance": `{"type":"object","properties":{` + property("extra", mine) + `,` + broken + `,` + property("note", note) + `,` + property("also", mine) + `},"required":["extra","why"]}`,
		"Plain":    `{"type":"object","properties":{}}`,
		"Extended": `{"type":"object","properties":{"sure":{"type":"boolean","title":"Sure"}},"required":["sure"]}`,
	}
	got := formSchemas(t, proj)
	if !maps.Equal(got, want) {
		t.Errorf("forms = %v\nwant    %v", got, want)
	}
	for name, answer := range map[string]map[string]any{
		"Mixed":    {"zone": "z", "extra": "e", "why": "Late", "amount": 1, "sure": true, "mine": "Mine"},
		"Instance": {"extra": "Mine", "why": "Broken", "also": "Mine"},
		"Plain":    {},
		"Extended": {"sure": false},
	} {
		if _, err := askUser(t, got[name], answer); err != nil {
			t.Errorf("%s: the client refuses the form: %v", name, err)
		}
	}
}

// The client gives a field the user leaves out its default, and refuses an answer a keyword of the
// form rules out.
func TestFormIsWhatTheClientHoldsTheUserTo(t *testing.T) {
	form := formSchemas(t, analyzeFiles(t, map[string]string{"a/a.craftgo": `package a
enum Way { Card = "card"  Cash = "cash" }
type Form {
	amount int @gt(0)
	reason string? @default("damaged") @maxLength(9)
	way    Way?    @default(Card)
}
@doc("A.")
mcp A { @doc("Do.") tool Do { ask Form } }`}))["Do"]
	if got, err := askUser(t, form, map[string]any{"amount": 1}); err != nil || got != `{"amount":1,"reason":"damaged","way":"card"}` {
		t.Errorf("the client answers %s, %v", got, err)
	}
	for _, wrong := range []map[string]any{{}, {"amount": 0}, {"amount": 1, "reason": "long enough"}, {"amount": 1, "way": "Card"}} {
		if got, err := askUser(t, form, wrong); err == nil {
			t.Errorf("the client takes %v as %s", wrong, got)
		}
	}
}

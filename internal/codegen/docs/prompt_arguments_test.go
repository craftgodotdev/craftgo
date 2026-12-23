package docs

import (
	"slices"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// promptArguments returns the arguments of each prompt of proj by the prompt's name.
func promptArguments(t *testing.T, proj *semantic.Project) map[string][]PromptArgument {
	t.Helper()
	arguments, err := PromptArguments(proj)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]PromptArgument{}
	for prompt, args := range arguments {
		out[prompt.Name] = args
	}
	return out
}

// Each kind of argument says what it means, with the values of its enum and its default, and never
// a comment. An empty value is one of them where giving the argument empty gives that value.
func TestPromptArgumentOfEachKind(t *testing.T) {
	const decls = `package a
scalar Text string
enum Tone { Warm  Formal @doc("As to a\nstranger.")  Old @deprecated("use Formal") }
enum Gift { None = ""  Card = "c" }
enum Wrap { Plain = "" @doc("No paper.")  Paper = "p" }
@doc("How hard to look.")
enum Effort { Low = 1 @doc("A glance.")  High = 2 }
@doc("A product's code.")
scalar SKU string @maxLength(12)
scalar Cents int64
`
	for field, want := range map[string]PromptArgument{
		`q string`: {"q", "", true},
		`// The comment of q.
		q string @doc("  What to\nlook for. ")`: {"q", "What to\nlook for.", true},
		`q string?`:                                  {"q", "", false},
		`q string? @default("red")`:                  {"q", "Default: red", false},
		`q string? @default("")`:                     {"q", "", false},
		`q int? @default(0)`:                         {"q", "Default: 0", false},
		`q Cents? @default(1500) @doc("At most.")`:   {"q", "At most.\n\nDefault: 1500", false},
		`q float64? @default(0.5)`:                   {"q", "Default: 0.5", false},
		`q bool? @default(false)`:                    {"q", "Default: false", false},
		`q SKU`:                                      {"q", "A product's code.", true},
		`q SKU @doc("What was bought.")`:             {"q", "What was bought.", true},
		`q string @deprecated("use tone")`:           {"q", "Deprecated: use tone", true},
		`q Tone`:                                     {"q", "One of:\nWarm\nFormal: As to a stranger.\nOld: Deprecated: use Formal", true},
		`q Tone? @default(Warm) @doc("How to say.")`: {"q", "How to say.\n\nOne of:\nWarm\nFormal: As to a stranger.\nOld: Deprecated: use Formal\n\nDefault: Warm", false},
		`q Gift`:                    {"q", "One of:\n(empty) = None\nc", true},
		`q Gift?`:                   {"q", "One of:\nc", false},
		`q Gift? @default(None)`:    {"q", "One of:\n(empty) = None\nc", false},
		`q Gift? @default(Card)`:    {"q", "One of:\nc\n\nDefault: c", false},
		`q Wrap`:                    {"q", "One of:\n(empty) = Plain: No paper.\np", true},
		`q Effort`:                  {"q", "How hard to look.\n\nOne of:\n1 = Low: A glance.\n2 = High", true},
		`q Effort? @default(High)`:  {"q", "How hard to look.\n\nOne of:\n1 = Low: A glance.\n2 = High\n\nDefault: 2", false},
		`q string @query("search")`: {"search", "", true},
		`q string @json("search")`:  {"q", "", true},
	} {
		got := promptArguments(t, analyzeFiles(t, map[string]string{"a/a.craftgo": decls + "type Req { " + field + " }\n@doc(\"d\")\nmcp B { @doc(\"d\") prompt P { request Req  response Text } }"}))["P"]
		if !slices.Equal(got, []PromptArgument{want}) {
			t.Errorf("%s\n got %#v\nwant %#v", field, got, want)
		}
	}
}

// The arguments of a prompt keep the order of the design, a mixin's in its place, a generic one's of
// the type it is used with and another package's read there; a @sensitive one is in none. They are all
// a prompt has: only a tool has a schema.
func TestPromptArgumentsOfEachType(t *testing.T) {
	proj := analyzeFiles(t, map[string]string{
		"a/a.craftgo": `package a
enum Tone { Warm }
type Ask<T> { zone string  b.Who  tone T  apple int?  secret string @sensitive }
@doc("d")
mcp B {
	@doc("d") prompt Greet { request Ask<Tone>  response b.Text }
	@doc("d") prompt Plain { response b.Text }
	@doc("d") tool Look { request b.Who  response b.Text }
	@doc("d") resource Rules { response b.Text }
}
extend mcp B { @doc("d") prompt Bye { request b.Who  response b.Text } }`,
		"b/b.craftgo": `package b
scalar Text string
enum Tone { Cold }
type Who { name string  mood Tone? }`,
	})
	got := promptArguments(t, proj)
	want := map[string][]PromptArgument{
		"Greet": {
			{"zone", "", true},
			{"name", "", true},
			{"mood", "One of:\nCold", false},
			{"tone", "One of:\nWarm", true},
			{"apple", "", false},
		},
		"Bye": {{"name", "", true}, {"mood", "One of:\nCold", false}},
	}
	if len(got) != len(want) {
		t.Errorf("prompts with arguments: %v, want %v", got, want)
	}
	for prompt, args := range want {
		if !slices.Equal(got[prompt], args) {
			t.Errorf("%s\n got %#v\nwant %#v", prompt, got[prompt], args)
		}
	}
	for member, schema := range toolSchemas(t, proj) {
		if (schema != "") != (member == "Look") {
			t.Errorf("the schema of %s is %q", member, schema)
		}
	}
}

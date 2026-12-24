package semantic

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/wire"
)

// A field of a prompt's request that is no single value of a query is refused at
// the request, whether the type, a mixin of it or a type argument spells it.
func TestPromptArgumentRejected(t *testing.T) {
	const (
		value = ", but an argument is one value: a string, a bool, a number, an enum or a scalar over one of these"
		bound = ", but a client gives a prompt its arguments by name alone - drop the binding, or give the prompt a type without it"
		null  = " is @nullable, but an argument has no null form - use `?` to make it optional"
	)
	for name, c := range map[string]struct {
		types, ref string
		want       []string
	}{
		"array":             {"type R { v string[] }", "R", []string{"R.v is `string[]`" + value}},
		"bound array":       {"type R { v string[] @query }", "R", []string{"R.v is `string[]`" + value}},
		"map":               {"type R { v map<string, int> }", "R", []string{"R.v is `map<string, int>`" + value}},
		"struct":            {"type N { v int } type R { n N? }", "R", []string{"R.n is `N?`" + value}},
		"any":               {"type R { v any }", "R", []string{"R.v is `any`" + value}},
		"bytes":             {"type R { v bytes }", "R", []string{"R.v is `bytes`" + value}},
		"scalar over bytes": {"scalar B bytes type R { v B }", "R", []string{"R.v is `B`" + value}},
		"datetime":          {"type R { v datetime }", "R", []string{"R.v is `datetime`" + value}},
		"file":              {"type R { v file }", "R", []string{"R.v is `file`" + value}},
		"enum array":        {"enum E { V } type R { v E[] }", "R", []string{"R.v is `E[]`" + value}},
		"path":              {"type R { v string @path }", "R", []string{"R.v binds @path" + bound}},
		"header":            {`type R { v string @header("X-V") }`, "R", []string{"R.v binds @header" + bound}},
		"cookie":            {`type R { v string @cookie("v") }`, "R", []string{"R.v binds @cookie" + bound}},
		"body":              {"type R { v string @body }", "R", []string{"R.v binds @body" + bound}},
		"form":              {"type R { v string @form }", "R", []string{"R.v binds @form" + bound}},
		"nullable":          {"type R { v string @nullable }", "R", []string{"R.v" + null}},
		"mixin":             {"type In { v int[] } type R { In  id string }", "R", []string{"R.v is `int[]`" + value}},
		"argument":          {"type Box<T> { v T  w T }", "Box<int[]>", []string{"Box<int[]>.v is `int[]`" + value, "Box<int[]>.w is `int[]`" + value}},
		"cookie argument":   {"type Box<T> { v T }", "Box<cookie>", []string{"Box<cookie>.v is `cookie`" + value}},
		"two fields":        {"type R { v string @body  id string  tags string[] }", "R", []string{"R.tags is `string[]`" + value, "R.v binds @body" + bound}},
		"name of an array":  {"type R { tags string[]  tag string @query(\"tags\") }", "R", []string{"R.tags is `string[]`" + value}},
	} {
		t.Run(name, func(t *testing.T) {
			_, diags := Analyze(parseFiles(t, c.types+"\nscalar Text string mcp A { @doc(\"x\") prompt One {\nrequest "+c.ref+" response Text } }"))
			var got []string
			for _, d := range diags {
				if !d.IsError() || d.Code != CodePromptArgument || d.Pos.Line != 3 || d.Pos.Column != 9 {
					t.Errorf("unexpected %+v", d)
				}
				got = append(got, strings.Replace(strings.TrimPrefix(d.Msg, "argument "), " of prompt A.One", "", 1))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("errors = %q, want %q", got, c.want)
			}
		})
	}
}

// Two arguments a client knows by one name are refused once, at the type when it
// binds both names itself.
func TestPromptArgumentNameClash(t *testing.T) {
	for types, want := range map[string]string{
		`type R { who string  for string @query("who") }`:             CodePromptArgument + ` arguments R.who and R.for of prompt A.One are both "who" to a client - rename one`,
		`type In { for string @query("who") } type R { In  who int }`: CodePromptArgument + ` arguments R.for and R.who of prompt A.One are both "who" to a client - rename one`,
		`type R { a string @query("who")  b string @query("who") }`:   CodeDuplicateWireName,
	} {
		_, diags := Analyze(parseFiles(t, types+" scalar Text string mcp A { @doc(\"x\") prompt One { request R response Text } }"))
		if len(diags) != 1 || !strings.HasPrefix(diags[0].Code+" "+diags[0].Msg, want) {
			t.Errorf("%s: diagnostics = %v, want one %s", types, diags, want)
		}
	}
}

// A prompt takes every single value a query carries, optional or not, under the
// name it binds, and answers with a scalar over string. Its arguments need no
// @doc, a @sensitive field is none of them, and a tool may share its types.
func TestPromptAccepted(t *testing.T) {
	mustClean(t, `scalar Markdown string
scalar Name string @maxLength(80)
enum Mood { Merry  Calm }
enum Level { One = 1 }
type Base { sure bool  budget float64? }
type Ideas<T> {
	Base
	who Name
	count uint8? @default(3)
	mood Mood
	level Level?
	extra T
	giftFor string @query("gift_for")
	seen string[] @sensitive
}
type Given { @doc("The name.") who Name }
mcp A {
	@doc("x") tool Zero { request Given }
	@doc("x") prompt One { request Ideas<Mood> response Markdown }
	@doc("x") prompt Two { request Given response Markdown }
	@doc("x") @summary("Three") @deprecated("Use Two.") @hidden @timeout(5s) prompt Three { response Name }
}`)
}

// A prompt answers with one text: anything but a scalar over string is refused
// at the response, and one without any at the prompt.
func TestPromptResponseRejected(t *testing.T) {
	const (
		advice = " - declare `scalar Text string` and respond with it"
		noText = " of prompt A.One is no text, but a prompt answers with a scalar over string" + advice
	)
	for clause, want := range map[string]string{
		"":                 "3:11 prompt A.One has no response, but a prompt answers with the text to put into the conversation" + advice,
		"response string":  "3:33 response string of prompt A.One is a built-in primitive, which names no generated type" + advice,
		"response int":     "3:33 response int" + noText,
		"response any":     "3:33 response any" + noText,
		"response T":       "3:33 response T" + noText,
		"response Box<T>":  "3:33 response Box<T>" + noText,
		"response Mood":    "3:33 response Mood" + noText,
		"response Cents":   "3:33 response Cents" + noText,
		"response Blob":    "3:33 response Blob" + noText,
		"response Missing": "",
	} {
		_, diags := Analyze(parseFiles(t, "type T { v string } type Box<T> { v T } enum Mood { Merry } scalar Cents int64 scalar Blob bytes\nmcp A {\n@doc(\"x\") prompt One { "+clause+" } }"))
		if want == "" {
			if len(diags) != 1 || diags[0].Code != CodeRefUnknownSymbol {
				t.Errorf("%s: diagnostics = %v, want one %s", clause, diags, CodeRefUnknownSymbol)
			}
			continue
		}
		if len(diags) != 1 || !diags[0].IsError() || diags[0].Code != CodePromptResponse ||
			fmt.Sprintf("%d:%d %s", diags[0].Pos.Line, diags[0].Pos.Column, diags[0].Msg) != want {
			t.Errorf("%q: diagnostics = %v, want one %s: %s", clause, diags, CodePromptResponse, want)
		}
	}
}

// Only a `type` has fields to be a prompt's arguments; the type that would hold
// the value of another is told, or a string for one no query carries.
func TestPromptRequestMustBeAType(t *testing.T) {
	const decls = "scalar Text string scalar Blob bytes enum Mood { Merry }\n"
	for ref, c := range map[string]struct{ kind, value string }{
		"int": {"built-in primitive", "int"}, "file": {"built-in primitive", "string"}, "datetime": {"built-in primitive", "string"},
		"Text": {"scalar", "Text"}, "Blob": {"scalar", "string"}, "Mood": {"enum", "Mood"},
	} {
		_, diags := Analyze(parseFiles(t, decls+"mcp A { @doc(\"x\") prompt One { request "+ref+" response Text } }"))
		want := fmt.Sprintf("request type %q is a %s, which has no fields to take a prompt's arguments - wrap it in a type (`type Req { value %s }`)", ref, c.kind, c.value)
		if len(diags) != 1 || diags[0].Code != CodeBindingType || diags[0].Msg != want {
			t.Errorf("request %s: diagnostics = %v, want one %s: %s", ref, diags, CodeBindingType, want)
		}
	}
}

// The arguments and the text of a prompt are resolved where they are declared,
// and what is wrong with them is told where the prompt names them.
func TestPromptAcrossPackages(t *testing.T) {
	got := projectReport(t, map[string]string{
		"shared/s.craftgo": `package shared
scalar Text string
scalar Cents int64
enum Mood { Merry }
type Base<T> { mood Mood  budget Cents  extra T }
type Bad { Base<Text[]>  who Text @header }`,
		"a.craftgo": `package a
type Ideas { shared.Base<shared.Text> }
type Mood { v int }
mcp A {
	@doc("x") prompt One { request Ideas response shared.Text }
	@doc("x") prompt Two { request shared.Base<shared.Mood> response shared.Text }
	@doc("x") prompt Three { request shared.Bad response shared.Cents }
	@doc("x") prompt Four { request shared.Base<Mood> response shared.Mood }
}`,
	})
	want := []string{
		"a.craftgo:7 prompt/argument argument shared.Bad.extra of prompt A.Three is `Text[]`",
		"a.craftgo:7 prompt/argument argument shared.Bad.who of prompt A.Three binds @header",
		"a.craftgo:7 prompt/response response shared.Cents of prompt A.Three is no text",
		"a.craftgo:8 prompt/argument argument shared.Base<Mood>.extra of prompt A.Four is `a.Mood`",
		"a.craftgo:8 prompt/response response shared.Mood of prompt A.Four is no text",
	}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %q, want %q", got, want)
	}
}

// An argument of a type nothing declares is reported as that alone.
func TestPromptArgumentOfAnUnknownType(t *testing.T) {
	for _, src := range []string{
		"type R { v Nope }", "type R { v Nope[] }", "type R { v string }\ntype Box<T> { v T }",
	} {
		ref := "R"
		if strings.Contains(src, "Box") {
			ref = "Box<Nope>"
		}
		_, diags := Analyze(parseFiles(t, src+` scalar Text string mcp A { @doc("x") prompt One { request `+ref+` response Text } }`))
		if len(diags) != 1 || diags[0].Code != CodeRefUnknownSymbol {
			t.Errorf("%s: diagnostics = %v, want one %s", src, diags, CodeRefUnknownSymbol)
		}
	}
}

// The arguments of a prompt ride the query of a GET, one named like a variable
// of the block's route too.
func TestPromptArgumentsBindTheQuery(t *testing.T) {
	pkg := mustClean(t, `scalar Text string
type R { store string  who string @query("for")  seen int @sensitive }
@prefix("/stores/{store}") mcp A { @doc("x") prompt One { request R response Text } }`)
	want := map[string]struct {
		binding wire.Binding
		auto    bool
	}{"store": {wire.BindQuery, true}, "who": {wire.BindQuery, false}, "seen": {wire.BindSensitive, false}}
	fields := RequestFields(pkg.Services["A"].Methods[0], pkg, PackageResolver(pkg), nil)
	if len(fields) != len(want) {
		t.Fatalf("prompt One has %d fields, want %d", len(fields), len(want))
	}
	for _, rf := range fields {
		if w := want[rf.Field.Name]; rf.Binding != w.binding || rf.AutoBound != w.auto {
			t.Errorf("%s binds %s (auto %v), want %s (auto %v)", rf.Field.Name, rf.Binding, rf.AutoBound, w.binding, w.auto)
		}
	}
}

// The texts a client reads of a listed prompt and of its arguments are searched
// for the tools they name, as a tool's are.
func TestPromptTextsRead(t *testing.T) {
	const prompt = " mcp A { @doc(\"x\") prompt One { request R response Text } }"
	for name, c := range map[string]struct {
		src  string
		read bool
	}{
		"block":           {"\n@doc(TEXT)\nmcp A { @doc(\"x\") prompt One { response Text } }", true},
		"prompt":          {"mcp A {\n@doc(TEXT)\nprompt One { response Text } }", true},
		"old prompt":      {"mcp A { @doc(\"x\")\n@deprecated(TEXT)\nprompt One { response Text } }", true},
		"argument":        {"type R {\n@doc(TEXT)\nid string }" + prompt, true},
		"named argument":  {"type R {\n@doc(TEXT)\nid string @query(\"no\") }" + prompt, true},
		"request":         {"\n@doc(TEXT)\ntype R { id string }" + prompt, false},
		"argument's type": {"enum E { V\n@doc(TEXT)\nW } type R { e E }" + prompt, true},
		"summary":         {"mcp A { @doc(\"x\")\n@summary(TEXT)\nprompt One { response Text } }", false},
		"hidden prompt":   {"mcp A {\n@doc(TEXT)\n@hidden prompt One { response Text } }", false},
		"sensitive":       {"type R {\n@doc(TEXT)\nid string @sensitive }" + prompt, false},
		"response":        {"\n@doc(TEXT)\nscalar Note string mcp A { @doc(\"x\") prompt One { response Note } }", false},
	} {
		t.Run(name, func(t *testing.T) {
			src := strings.Replace(c.src, "TEXT", `"Call open_ticket."`, 1) + ` scalar Text string mcp Desk { @doc("x") tool OpenTicket {} }`
			_, diags := Analyze(parseFiles(t, src))
			var want []string
			if c.read {
				kind := "doc"
				if strings.Contains(c.src, "@deprecated(TEXT)") {
					kind = "deprecated"
				}
				want = []string{"2 @" + kind + " names open_ticket, but mcp A lists no tool of that name - an AI that reads it would try to call it"}
			}
			if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) || len(diags) != len(want) {
				t.Errorf("diagnostics = %v, want %q", diags, want)
			}
		})
	}
}

// A listed prompt and an argument of one are names a text may use, near the name
// of a tool elsewhere or not; a @hidden prompt is none, and no prompt is a tool
// another block's text could name.
func TestPromptNamesInTexts(t *testing.T) {
	const design = `scalar Text string
type R { giftFor string @query("gift_for") }
@doc(TEXT)
mcp A {
	@doc("x") tool ListGifts {}
	@doc("x") prompt GiftIdeas { request R response Text }
	@doc("x") @hidden prompt CardIdeas { response Text }
}
mcp B { @doc("x") tool GiftIdea {} @doc("x") tool LookFor {} @doc("x") tool CardIdea {} @doc("x") prompt WrapGift { response Text } }`
	for text, want := range map[string][]string{
		"Start with gift_ideas, or GiftIdeas, then list_gifts.": nil,
		"Say who it is gift_for.":                               nil,
		"Start with wrap_gift.":                                 nil,
		"Start with card_ideas.":                                {"3 @doc names card_ideas, but mcp A lists no tool of that name - an AI that reads it would try to call it"},
	} {
		_, diags := Analyze(parseFiles(t, strings.Replace(design, "TEXT", fmt.Sprintf("%q", text), 1)))
		if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) || len(diags) != len(want) {
			t.Errorf("%s: diagnostics = %v, want %q", text, diags, want)
		}
	}
}

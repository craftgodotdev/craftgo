package mcp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// What the handler of a prompt writes is the text of one message of the user's.
func TestTextOfAPrompt(t *testing.T) {
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		want string // as JSON
	}{
		"a string":          {returning("Say \"sorry\"\nfor order 7."), `"Say \"sorry\"\nfor order 7."`},
		"an empty string":   {returning(""), `""`},
		"a string of JSON":  {returning(`"7"`), `"\"7\""`},
		"text":              {answering(200, "Say sorry.\n"), `"Say sorry."`},
		"what is no string": {returning(map[string]int{"order": 7}), `"{\"order\":7}"`},
		"nothing":           {answering(204, ""), `""`},
	} {
		block, _ := serveMembers(t, server.New(nil), Prompt{Name: "apology", Handler: tc.h})
		for _, version := range versions {
			_, body := send(t, message(t.Context(), block, version, "prompts/get", "1", map[string]any{"name": "apology"}))
			var answer struct {
				Result struct{ Messages json.RawMessage }
			}
			want := `[{"content":{"type":"text","text":` + tc.want + `},"role":"user"}]`
			if err := json.Unmarshal([]byte(body), &answer); err != nil || string(answer.Result.Messages) != want {
				t.Errorf("%s, %s: answered %s, want the messages %s", name, version, body, want)
			}
		}
	}
}

// A prompt gets its arguments for the query, as the user gave them, and nothing of the block's own,
// though a middleware of the block has parsed that.
func TestPromptGetsItsArguments(t *testing.T) {
	var got url.Values
	var form, target string
	apology := Prompt{Name: "apology", Arguments: []Argument{{Name: "order", Required: true}, {Name: "tone"}}}
	apology.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, form, target = r.URL.Query(), r.FormValue("order"), r.RequestURI
		returning("Sorry.")(w, r)
	})
	block, _ := serveMembers(t, server.New(nil).Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.FormValue("token")
			next.ServeHTTP(w, r)
		})
	}), apology)
	for name, arguments := range map[string]map[string]string{
		"all":                        {"order": "7", "tone": "kind"},
		"one":                        {"order": "7"},
		"empty ones":                 {"order": "", "tone": ""},
		"characters a query escapes": {"order": "7&tone=x;8 +%2B#é/?", "tone": "\"<b>\"\n\x00"},
	} {
		for _, version := range versions {
			got = nil
			r := message(t.Context(), block+"?token=t&order=8&tone=x", version, "prompts/get", "1", map[string]any{"name": "apology", "arguments": arguments})
			_, body := send(t, r)
			want := url.Values{}
			for name, value := range arguments {
				want.Set(name, value)
			}
			if !reflect.DeepEqual(got, want) || form != arguments["order"] || target != "/mcp/shop?"+want.Encode() {
				t.Errorf("%s, %s: got %q and order %q of %s, want %q; answered %s", name, version, got, form, target, want, body)
			}
		}
	}
	cs := dial(t, block)
	res, err := cs.GetPrompt(t.Context(), &sdk.GetPromptParams{Name: "apology", Arguments: map[string]string{"order": "7 & 8"}})
	if err != nil || len(res.Messages) != 1 || res.Messages[0].Content.(*sdk.TextContent).Text != "Sorry." || got.Get("order") != "7 & 8" {
		t.Errorf("the SDK's client: %+v, %v for order %q", res, err, got.Get("order"))
	}
}

// An optional argument given as null is one left out.
func TestNullArgument(t *testing.T) {
	var got url.Values
	block, _ := serveMembers(t, server.New(nil), Prompt{Name: "apology", Arguments: []Argument{{Name: "order", Required: true}, {Name: "tone"}}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		returning("Sorry.")(w, r)
	})})
	for _, version := range versions {
		got = nil
		_, body := send(t, message(t.Context(), block, version, "prompts/get", "1", map[string]any{"name": "apology", "arguments": map[string]any{"order": "", "tone": nil}}))
		if want := (url.Values{"order": {""}}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q, want %q; answered %s", version, got, want, body)
		}
	}
}

// JSON names are exact: what a message holds as `Arguments` is no argument.
func TestArgumentsOfAnotherCase(t *testing.T) {
	var got url.Values
	block, _ := serveMembers(t, server.New(nil), Prompt{Name: "apology", Arguments: []Argument{{Name: "order", Required: true}, {Name: "tone"}}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		returning("Sorry.")(w, r)
	})})
	for _, version := range versions {
		got = nil
		_, body := send(t, message(t.Context(), block, version, "prompts/get", "1", map[string]any{"name": "apology", "arguments": map[string]any{"order": "7"}, "Arguments": map[string]any{"tone": "kind"}}))
		if want := (url.Values{"order": {"7"}}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q, want %q; answered %s", version, got, want, body)
		}
	}
}

// Arguments that a prompt has not, or that it has and are not there, are refused before it runs.
func TestInvalidArgumentsDoNotReachThePrompt(t *testing.T) {
	apology := Prompt{Name: "apology", Hidden: true, Arguments: []Argument{{Name: "order", Required: true}, {Name: "tone"}}}
	apology.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the prompt ran") })
	block, _ := serveMembers(t, server.New(nil), apology)
	for name, tc := range map[string]struct {
		prompt    string
		arguments map[string]any
		want      string
	}{
		"one it has not":      {"apology", map[string]any{"order": "7", "Tone": "kind"}, "Tone: unknown argument"},
		"two it has not":      {"apology", map[string]any{"order": "7", "b": "", "a": ""}, "a: unknown argument"},
		"a required one gone": {"apology", map[string]any{"tone": "kind"}, `invalid params: missing required argument "order" for prompt "apology"`},
		"a required null":     {"apology", map[string]any{"order": nil}, `invalid params: missing required argument "order" for prompt "apology"`},
		"a null it has not":   {"apology", map[string]any{"order": "7", "Tone": nil}, "Tone: unknown argument"},
		"no such prompt":      {"farewell", map[string]any{"order": "7"}, `unknown prompt "farewell"`},
	} {
		for _, version := range versions {
			_, body := send(t, message(t.Context(), block, version, "prompts/get", "1", map[string]any{"name": tc.prompt, "arguments": tc.arguments}))
			if code, text := errorIn(t, body); code != -32602 || !strings.Contains(text, tc.want) {
				t.Errorf("%s, %s: error %d %q, want -32602 %q", name, version, code, text, tc.want)
			}
		}
	}
}

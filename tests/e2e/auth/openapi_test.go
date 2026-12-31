package auth

import (
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// operation is the part of an operation of docs/openapi.yaml its guard decides.
type operation struct {
	Security  []map[string][]string `yaml:"security"`
	Roles     []string              `yaml:"x-roles"`
	Responses map[string]struct {
		Content map[string]struct {
			Schema struct {
				Ref string `yaml:"$ref"`
			} `yaml:"schema"`
		} `yaml:"content"`
	} `yaml:"responses"`
}

// readOperations returns the operations of docs/openapi.yaml by path; the fixture has one per path.
func readOperations(t *testing.T) map[string]operation {
	t.Helper()
	data, err := os.ReadFile("docs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]operation `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]operation{}
	for path, item := range doc.Paths {
		for _, op := range item {
			out[path] = op
		}
	}
	return out
}

// requirements renders the security of op, one string per requirement: its schemes in name order,
// each with the roles it lists, as `apiKey+jwt[reader writer]`.
func requirements(op operation) []string {
	var out []string
	for _, req := range op.Security {
		var schemes []string
		for _, name := range slices.Sorted(maps.Keys(req)) {
			if roles := req[name]; len(roles) > 0 {
				name += "[" + strings.Join(roles, " ") + "]"
			}
			schemes = append(schemes, name)
		}
		out = append(out, strings.Join(schemes, "+"))
	}
	return out
}

// A requirement of the document holds every scheme a request needs at once, whichever place asks for
// it, and there is one per way in that a request can take. The roles of every place are listed on each scheme, or in x-roles
// beside an oauth2 one, whose names are scopes.
func TestOpenAPI_RequirementsOfEveryPlace(t *testing.T) {
	ops := readOperations(t)
	for path, want := range map[string][]string{
		"/schemes/jwt":                {"jwt"},
		"/schemes/pair":               {"apiKey+jwt"},
		"/schemes/open":               nil,
		"/places/service":             {"jwt"},
		"/places/service-method":      {"apiKey+jwt"},
		"/places/repeated":            {"jwt"},
		"/places/public":              nil,
		"/places/replaced":            {"basic"},
		"/places/block-method":        {"apiKey+feed_key+jwt"},
		"/places/block-public":        nil,
		"/places/own-block-method":    {"apiKey+basic"},
		"/places/own-block-public":    nil,
		"/alternatives/either":        {"jwt", "apiKey"},
		"/alternatives/pair-or-one":   {"apiKey+feed_key", "basic"},
		"/both-places/either-of-each": {"feed_key+jwt", "jwt+session", "apiKey+feed_key", "apiKey+session"},
		"/narrowing/narrowed":         {"opaque"},
		"/roles/one":                  {"jwt[reader]"},
		"/roles/two":                  {"jwt[reader writer admin]"},
		"/roles/three":                {"apiKey[reader writer admin]+feed_key[reader writer admin]+jwt[reader writer admin]"},
		"/roles/overlap":              {"jwt[reader admin]"},
		"/roles/either-scheme":        {"jwt[writer]", "apiKey[writer]"},
		"/roles/scoped":               {"github"},
		"/roles/own-block":            {"apiKey[writer]"},
		"/roles/no-roles":             {"jwt"},
	} {
		op, ok := ops[path]
		if !ok {
			t.Errorf("%s is not documented", path)
			continue
		}
		if got := requirements(op); !slices.Equal(got, want) {
			t.Errorf("%s requires %q, want %q", path, got, want)
		}
	}
	if got := ops["/roles/scoped"].Roles; !slices.Equal(got, []string{"reader"}) {
		t.Errorf("/roles/scoped: x-roles = %q, want reader", got)
	}
	if _, ok := ops["/schemes/hidden"]; ok {
		t.Error("the @hidden route is documented")
	}
}

// Every guarded operation documents the 401 of its guard and one with an @roles the 403, each with
// the error of the design when @errors declares one; a public one documents neither.
func TestOpenAPI_GuardResponses(t *testing.T) {
	for path, op := range readOperations(t) {
		_, has401 := op.Responses["401"]
		if guarded := len(op.Security) > 0; has401 != guarded {
			t.Errorf("%s: documents a 401: %v, guarded: %v", path, has401, guarded)
		}
		_, has403 := op.Responses["403"]
		if asksRoles := strings.HasPrefix(path, "/roles/") && path != "/roles/no-roles"; has403 != asksRoles {
			t.Errorf("%s: documents a 403: %v, asks for roles: %v", path, has403, asksRoles)
		}
	}
	ops := readOperations(t)
	for _, c := range []struct{ path, status, schema string }{
		{"/schemes/opaque", "401", "TokenRevokedErr"},
		{"/schemes/header", "429", "ThrottledErr"},
		{"/roles/owned/{owner}", "403", "NotOwnerErr"},
	} {
		if got := ops[c.path].Responses[c.status].Content["application/json"].Schema.Ref; got != "#/components/schemas/"+c.schema {
			t.Errorf("%s: the %s is %q, want %s", c.path, c.status, got, c.schema)
		}
	}
}

// Every documented route refuses a request without a credential exactly when the document says it
// has a guard.
func TestOpenAPI_TheServerGuardsWhatTheDocumentSays(t *testing.T) {
	f := boot(t)
	for path, op := range readOperations(t) {
		method, body := http.MethodGet, ""
		if path == "/bodies" {
			method, body = http.MethodPost, `{"text":"a note"}`
		}
		a := f.do(t, method, strings.ReplaceAll(path, "{owner}", "ann"), body)
		if refused := a.status == http.StatusUnauthorized; refused != (len(op.Security) > 0) {
			t.Errorf("%s %s without a credential answered %d, and its document lists %v", method, path, a.status, op.Security)
		}
	}
}

package docs

import (
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/designopts"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// guardConfig is a manifest with security.enforce as enforce says, and schemes
// whose requirements list roles (bearer, ops, key) or scopes (sso, oidc).
func guardConfig(enforce bool) *config.Config {
	cfg := &config.Config{OpenAPI: config.OpenAPI{SecuritySchemes: map[string]config.SecurityScheme{
		"bearer": {Type: "http", Scheme: "bearer", BearerFormat: "JWT"},
		"ops":    {Type: "apiKey", In: "header", Name: "X-Ops-Token"},
		"key":    {Type: "apiKey", In: "query", Name: "key"},
		"sso": {Type: "oauth2", Flows: &config.OAuthFlows{ClientCredentials: &config.OAuthFlow{
			TokenURL: "https://example.com/token",
		}}},
		"oidc": {Type: "openIdConnect", OpenIDConnectURL: "https://example.com/.well-known/openid-configuration"},
	}}}
	if enforce {
		cfg.Security = config.Security{Enforce: true, Roles: "account.Role"}
	}
	return cfg
}

// guardedOperations returns the operations of the design in src by their
// operationId, analysed and documented under cfg.
func guardedOperations(t *testing.T, src map[string]string, cfg *config.Config) map[string]*openapi3.Operation {
	t.Helper()
	root, files := projectFiles(t, src)
	proj, diags := semantic.AnalyzeProject(files, designopts.For(root, cfg))
	if len(diags) > 0 {
		t.Fatalf("semantic: %v", diags)
	}
	doc, err := buildProjectDocument(proj, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]*openapi3.Operation{}
	for _, item := range doc.Paths.Map() {
		for _, op := range item.Operations() {
			ops[op.OperationID] = op
		}
	}
	return ops
}

// requirementsOf returns the requirements of op, nil for none.
func requirementsOf(op *openapi3.Operation) openapi3.SecurityRequirements {
	if op.Security == nil {
		return nil
	}
	return *op.Security
}

const accountRoles = `package account
enum Role {
    Admin   = "admin"
    Seller  = "seller"
    Partner = "partner"
}
type Profile { role Role }`

// Under security.enforce a requirement holds the schemes of every place that
// guards the method, one per choice of an alternative at each; without it each
// `@security` of any place is a requirement, and no response is added.
func TestEnforcedSecurityCombinesEveryPlace(t *testing.T) {
	src := map[string]string{"account/account.craftgo": accountRoles, "app/app.craftgo": `package app
@security(bearer)
service S {
    get Inherits /inherits {}
    @security(ops)
    get Adds /adds {}
    @security(ops)
    @security(key)
    get TwoWays /two {}
    @security(bearer)
    get SameScheme /same {}
    @ignoreSecurity
    get Public /public {}
    @ignoreSecurity
    @security(key)
    get Replaces /replaces {}
}
@security(ops)
extend service S {
    @security(key)
    get ThreePlaces /three {}
}
service Open { get Nothing /nothing {} }`}
	type reqs = openapi3.SecurityRequirements
	cases := map[string]struct{ enforced, documented reqs }{
		"Inherits":    {reqs{{"bearer": {}}}, reqs{{"bearer": {}}}},
		"Adds":        {reqs{{"bearer": {}, "ops": {}}}, reqs{{"bearer": {}}, {"ops": {}}}},
		"TwoWays":     {reqs{{"bearer": {}, "ops": {}}, {"bearer": {}, "key": {}}}, reqs{{"bearer": {}}, {"ops": {}}, {"key": {}}}},
		"SameScheme":  {reqs{{"bearer": {}}}, reqs{{"bearer": {}}}},
		"Public":      {},
		"Replaces":    {reqs{{"key": {}}}, reqs{{"key": {}}}},
		"ThreePlaces": {reqs{{"bearer": {}, "ops": {}, "key": {}}}, reqs{{"bearer": {}}, {"ops": {}}, {"key": {}}}},
		"Nothing":     {},
	}
	enforced := guardedOperations(t, src, guardConfig(true))
	documented := guardedOperations(t, src, guardConfig(false))
	if len(enforced) != len(cases) {
		t.Errorf("saw %d operations, want %d", len(enforced), len(cases))
	}
	for id, want := range cases {
		if got := requirementsOf(enforced[id]); !reflect.DeepEqual(got, want.enforced) {
			t.Errorf("%s enforced: security = %v, want %v", id, got, want.enforced)
		}
		if got := enforced[id].Responses.Value("401") != nil; got != (want.enforced != nil) {
			t.Errorf("%s enforced: has a 401 = %v", id, got)
		}
		if got := requirementsOf(documented[id]); !reflect.DeepEqual(got, want.documented) {
			t.Errorf("%s not enforced: security = %v, want %v", id, got, want.documented)
		}
		if codes := slices.Collect(maps.Keys(documented[id].Responses.Map())); len(codes) != 1 {
			t.Errorf("%s not enforced: responses %v, want the success one alone", id, codes)
		}
	}
}

// A requirement of two schemes that read one place of a request is left out: no
// request can meet it, and one of the others lets it in.
func TestRequirementNoRequestCanMeetIsLeftOut(t *testing.T) {
	src := map[string]string{"account/account.craftgo": accountRoles, "app/app.craftgo": `package app
@security(bearer)
@security(sso)
@security(ops)
service S {
    @security(sso)
    @roles(Admin)
    get Narrows /narrows {}
    @security(bearer)
    @roles(Admin)
    get Bearer /bearer {}
    get Any /any {}
}`}
	type reqs = openapi3.SecurityRequirements
	ops := guardedOperations(t, src, guardConfig(true))
	for id, want := range map[string]struct {
		security reqs
		roles    any // x-roles
	}{
		"Narrows": {reqs{{"sso": {}}, {"ops": {"admin"}, "sso": {}}}, []string{"admin"}},
		"Bearer":  {reqs{{"bearer": {"admin"}}, {"ops": {"admin"}, "bearer": {"admin"}}}, nil},
		"Any":     {reqs{{"bearer": {}}, {"sso": {}}, {"ops": {}}}, nil},
	} {
		if got := requirementsOf(ops[id]); !reflect.DeepEqual(got, want.security) {
			t.Errorf("%s: security = %v, want %v", id, got, want.security)
		}
		if got := ops[id].Extensions["x-roles"]; !reflect.DeepEqual(got, want.roles) {
			t.Errorf("%s: x-roles = %v, want %v", id, got, want.roles)
		}
	}
	documented := guardedOperations(t, map[string]string{"app/app.craftgo": `package app
@security(bearer, sso)
service S { get A /a {} }`}, guardConfig(false))
	if got, want := requirementsOf(documented["A"]), (reqs{{"bearer": {}, "sso": {}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("not enforced: security = %v, want %v", got, want)
	}
}

// Every scheme of every requirement lists the wire values of the roles of the
// places that guard the method, the outermost place's first, each once.
func TestRolesAreListedByEveryScheme(t *testing.T) {
	ops := guardedOperations(t, map[string]string{"account/account.craftgo": accountRoles, "app/app.craftgo": `package app
@security(bearer)
@roles(Seller, Admin)
service S {
    get Service /service {}
    @security(ops)
    @security(key)
    @roles([Partner, Admin])
    get TwoPlaces /two {}
    @ignoreSecurity
    @security(key)
    get Dropped /dropped {}
}
@security(bearer)
service T {
    @roles(Admin)
    get Method /method {}
}`}, guardConfig(true))
	all := []string{"seller", "admin", "partner"}
	for id, want := range map[string]openapi3.SecurityRequirements{
		"Service":   {{"bearer": {"seller", "admin"}}},
		"TwoPlaces": {{"bearer": all, "ops": all}, {"bearer": all, "key": all}},
		"Dropped":   {{"key": {}}},
		"Method":    {{"bearer": {"admin"}}},
	} {
		op := ops[id]
		if got := requirementsOf(op); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: security = %v, want %v", id, got, want)
		}
		if got := op.Responses.Value("403") != nil; got != (id != "Dropped") {
			t.Errorf("%s: has a 403 = %v", id, got)
		}
		if op.Extensions != nil {
			t.Errorf("%s: extensions = %v, want none", id, op.Extensions)
		}
	}
}

// OpenAPI reads the array of an oauth2 or openIdConnect scheme as scopes, so
// the roles of an operation with one are in its `x-roles`.
func TestRolesOfAScopedSchemeAreAnExtension(t *testing.T) {
	ops := guardedOperations(t, map[string]string{"account/account.craftgo": accountRoles, "app/app.craftgo": `package app
service S {
    @security(sso)
    @security(oidc)
    @security(ops)
    @roles(Admin)
    get Scoped /scoped {}
    @security(sso)
    get NoRoles /none {}
}`}, guardConfig(true))
	want := openapi3.SecurityRequirements{{"sso": {}}, {"oidc": {}}, {"ops": {"admin"}}}
	if got := requirementsOf(ops["Scoped"]); !reflect.DeepEqual(got, want) {
		t.Errorf("security = %v, want %v", got, want)
	}
	if got := ops["Scoped"].Extensions["x-roles"]; !reflect.DeepEqual(got, []string{"admin"}) {
		t.Errorf("x-roles = %v, want [admin]", got)
	}
	if got := ops["NoRoles"].Extensions; got != nil {
		t.Errorf("extensions without roles = %v, want none", got)
	}
}

// The 401 and the 403 of the guard have a description alone, and give way to
// the response an `@errors` documents at their status.
func TestGuardResponses(t *testing.T) {
	ops := guardedOperations(t, map[string]string{"account/account.craftgo": accountRoles, "app/app.craftgo": `package app
error Unauthorized BadToken
error Forbidden NotYours { owner string }
@security(bearer)
@roles(Admin)
service S {
    get Plain /plain {}
    @errors(BadToken)
    get OwnUnauthorized /own401 {}
    @errors(NotYours)
    get OwnForbidden /own403 {}
}`}, guardConfig(true))
	for id, want := range map[string]map[int]string{
		"Plain":           {401: "", 403: ""},
		"OwnUnauthorized": {401: "#/components/schemas/BadTokenErr", 403: ""},
		"OwnForbidden":    {401: "", 403: "#/components/schemas/NotYoursErr"},
	} {
		for code, ref := range want {
			resp := ops[id].Responses.Status(code)
			if resp == nil {
				t.Errorf("%s: no %d response", id, code)
				continue
			}
			if got := *resp.Value.Description; got != http.StatusText(code) {
				t.Errorf("%s: %d description = %q, want %q", id, code, got, http.StatusText(code))
			}
			got := ""
			if mt := resp.Value.Content.Get(mimeApplicationJSON); mt != nil {
				got = mt.Schema.Ref
			}
			if got != ref {
				t.Errorf("%s: %d schema = %q, want %q", id, code, got, ref)
			}
		}
	}
}

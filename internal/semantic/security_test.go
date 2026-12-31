package semantic

import (
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
)

func TestSecuritySchemeClassification(t *testing.T) {
	cases := []struct {
		scheme SecurityScheme
		kind   SchemeKind
		jwt    bool
		place  string // "" when the guard reads none
	}{
		{SecurityScheme{Type: "http", Scheme: "bearer"}, SchemeBearer, false, "header Authorization"},
		{SecurityScheme{Type: "http", Scheme: "Bearer", BearerFormat: "jwt"}, SchemeBearer, true, "header Authorization"},
		{SecurityScheme{Type: "http", Scheme: "bearer", BearerFormat: "opaque"}, SchemeBearer, false, "header Authorization"},
		{SecurityScheme{Type: "oauth2"}, SchemeBearer, false, "header Authorization"},
		{SecurityScheme{Type: "oauth2", BearerFormat: "JWT"}, SchemeBearer, false, "header Authorization"},
		{SecurityScheme{Type: "oauth2", Scheme: "bearer", BearerFormat: "JWT"}, SchemeBearer, false, "header Authorization"},
		{SecurityScheme{Type: "openIdConnect"}, SchemeBearer, true, "header Authorization"},
		{SecurityScheme{Type: "openIdConnect", BearerFormat: "opaque"}, SchemeBearer, true, "header Authorization"},
		{SecurityScheme{Type: "http", Scheme: "basic", BearerFormat: "JWT"}, SchemeBasic, false, "header Authorization"},
		{SecurityScheme{Type: "apiKey", In: "header", Name: "x-ops-token"}, SchemeAPIKey, false, "header X-Ops-Token"},
		{SecurityScheme{Type: "apiKey", In: "header", Name: "authorization"}, SchemeAPIKey, false, "header Authorization"},
		{SecurityScheme{Type: "apiKey", In: "query", Name: "Key"}, SchemeAPIKey, false, "query Key"},
		{SecurityScheme{Type: "apiKey", In: "cookie", Name: "sid"}, SchemeAPIKey, false, "cookie sid"},
		{SecurityScheme{Type: "apiKey", In: "body", Name: "key"}, SchemeUnsupported, false, ""},
		{SecurityScheme{Type: "apiKey", In: "header"}, SchemeUnsupported, false, ""},
		{SecurityScheme{Type: "http", Scheme: "digest"}, SchemeUnsupported, false, ""},
		{SecurityScheme{Type: "http"}, SchemeUnsupported, false, ""},
		{SecurityScheme{Type: "mutualTLS"}, SchemeUnsupported, false, ""},
		{SecurityScheme{}, SchemeUnsupported, false, ""},
	}
	for _, c := range cases {
		if got := c.scheme.Kind(); got != c.kind {
			t.Errorf("%+v: Kind = %v, want %v", c.scheme, got, c.kind)
		}
		if got := c.scheme.IsJWT(); got != c.jwt {
			t.Errorf("%+v: IsJWT = %v, want %v", c.scheme, got, c.jwt)
		}
		place, ok := c.scheme.Credential()
		if ok != (c.place != "") || ok && place.String() != c.place {
			t.Errorf("%+v: Credential = %q, %v, want %q", c.scheme, place, ok, c.place)
		}
	}
}

// Only an openIdConnect scheme names an issuer of its own; the bearerFormat of an http one says that
// its tokens are JWTs, not whose.
func TestIsOpenIDConnect(t *testing.T) {
	for scheme, want := range map[SecurityScheme]bool{
		{Type: "openIdConnect"}:                               true,
		{Type: "http", Scheme: "bearer", BearerFormat: "JWT"}: false,
		{Type: "oauth2", BearerFormat: "JWT"}:                 false,
	} {
		if got := scheme.IsOpenIDConnect(); got != want {
			t.Errorf("%+v: IsOpenIDConnect = %v, want %v", scheme, got, want)
		}
	}
}

// names renders ns as `a+b`.
func names(ns []ast.ArgName) string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Value
	}
	return strings.Join(out, "+")
}

// alternatives renders alts as `a+b | c`.
func alternatives(alts [][]ast.ArgName) string {
	out := make([]string, len(alts))
	for i, alt := range alts {
		out[i] = names(alt)
	}
	return strings.Join(out, " | ")
}

// guard renders the places that guard a method as `[alternatives; roles]`
// each, then its combined requirements.
func guard(places []GuardPlace) string {
	var b strings.Builder
	for _, p := range places {
		b.WriteString("[" + alternatives(p.Alternatives) + "; " + names(p.Roles) + "] ")
	}
	return b.String() + "=> " + alternatives(SecurityRequirements(places))
}

// Each method is guarded by its service, its extend block and itself, and a
// combined requirement takes one alternative of each.
func TestGuardPlaces(t *testing.T) {
	pkg, _ := analyzeWith(parseFiles(t, `package app
@security(bearer)
@roles(Admin)
service S {
    get Inherits /1 {}

    @security(ops)
    get Adds /2 {}

    @security(ops)
    @security(key)
    get TwoWays /3 {}

    @security(bearer)
    get SameScheme /4 {}

    @security(ops, bearer)
    @security([key, ops])
    @security(ops)
    @roles(Seller, Admin)
    get Both /5 {}

    @ignoreSecurity
    get Public /6 {}

    @ignoreSecurity
    @security(key)
    @roles(Partner)
    get Replaces /7 {}
}
@security(ops)
@security(key)
@roles(Seller)
extend service S {
    get Block /8 {}

    @security(sid)
    @roles(Partner)
    get ThreePlaces /9 {}

    @security(key)
    @security(ops)
    get Overlaps /10 {}

    @ignoreSecurity
    get BlockPublic /11 {}
}
@ignoreSecurity
@security(key)
extend service S {
    get BlockReplaces /12 {}

    @roles(Partner)
    get BlockRoles /13 {}
}
extend service S {
    @security(ops)
    get PlainBlock /14 {}
}
service Open {
    get Nothing /15 {}

    @security(bearer, bearer)
    get Own /16 {}
}`), Options{})
	want := map[string]string{
		"Inherits":      "[bearer; Admin] => bearer",
		"Adds":          "[bearer; Admin] [ops; ] => bearer+ops",
		"TwoWays":       "[bearer; Admin] [ops | key; ] => bearer+ops | bearer+key",
		"SameScheme":    "[bearer; Admin] [bearer; ] => bearer",
		"Both":          "[bearer; Admin] [ops+bearer | key+ops | ops; Seller+Admin] => bearer+ops | bearer+key+ops",
		"Public":        "=> ",
		"Replaces":      "[key; Partner] => key",
		"Block":         "[bearer; Admin] [ops | key; Seller] => bearer+ops | bearer+key",
		"ThreePlaces":   "[bearer; Admin] [ops | key; Seller] [sid; Partner] => bearer+ops+sid | bearer+key+sid",
		"Overlaps":      "[bearer; Admin] [ops | key; Seller] [key | ops; ] => bearer+ops+key | bearer+ops | bearer+key",
		"BlockPublic":   "=> ",
		"BlockReplaces": "[key; ] => key",
		"BlockRoles":    "[key; ] [; Partner] => key",
		"PlainBlock":    "[bearer; Admin] [ops; ] => bearer+ops",
		"Nothing":       "=> ",
		"Own":           "[bearer; ] => bearer",
	}
	seen := 0
	for _, name := range pkg.ServiceNames() {
		svc := pkg.Services[name]
		for _, m := range svc.Methods {
			seen++
			if got := guard(svc.GuardPlaces(m)); got != want[m.Name] {
				t.Errorf("%s: %q, want %q", m.Name, got, want[m.Name])
			}
		}
	}
	if seen != len(want) {
		t.Errorf("saw %d methods, want %d", seen, len(want))
	}
}

// A place without an @roles has nil Roles, and no place has requirements
// without an @security.
func TestGuardPlacesWithoutRolesOrSecurity(t *testing.T) {
	pkg := mustClean(t, `package app
@security(bearer)
service S { get A /a {} }`)
	svc := pkg.Services["S"]
	places := svc.GuardPlaces(svc.Methods[0])
	if len(places) != 1 || places[0].Roles != nil {
		t.Errorf("places = %+v, want one with nil Roles", places)
	}
	if got := SecurityRequirements([]GuardPlace{{Roles: []ast.ArgName{{Value: "Admin"}}}}); got != nil {
		t.Errorf("requirements of a place with only @roles = %v, want nil", got)
	}
}

// The @roles of every place that guards a method make one list, the outermost
// place's names first, each once.
func TestGuardRoles(t *testing.T) {
	pkg, _ := analyzeWith(parseFiles(t, `package app
@security(bearer)
service Open {
    get NoRoles /1 {}

    @roles(Admin, Seller)
    get Own /2 {}
}
@security(bearer)
@roles(Seller, Admin)
service S {
    get Inherits /3 {}

    @roles(Partner, Admin, Owner)
    get Adds /4 {}

    @roles(Admin)
    get Repeats /5 {}

    @ignoreSecurity
    get Public /6 {}

    @ignoreSecurity
    @security(bearer)
    @roles(Partner)
    get Replaces /7 {}
}
@roles(Partner, Seller)
extend service S {
    get Block /8 {}

    @roles(Owner, Partner, Admin)
    get ThreePlaces /9 {}
}`), Options{})
	want := map[string]string{
		"NoRoles":     "",
		"Own":         "Admin+Seller",
		"Inherits":    "Seller+Admin",
		"Adds":        "Seller+Admin+Partner+Owner",
		"Repeats":     "Seller+Admin",
		"Public":      "",
		"Replaces":    "Partner",
		"Block":       "Seller+Admin+Partner",
		"ThreePlaces": "Seller+Admin+Partner+Owner",
	}
	seen := 0
	for _, name := range pkg.ServiceNames() {
		svc := pkg.Services[name]
		for _, m := range svc.Methods {
			seen++
			got := GuardRoles(svc.GuardPlaces(m))
			if names(got) != want[m.Name] {
				t.Errorf("%s: %q, want %q", m.Name, names(got), want[m.Name])
			}
			if (got == nil) != (want[m.Name] == "") {
				t.Errorf("%s: nil = %v", m.Name, got == nil)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("saw %d methods, want %d", seen, len(want))
	}
}

func TestRolesEnum(t *testing.T) {
	proj, diags := AnalyzeProject(parseFiles(t,
		"package account\nenum Role { Admin = \"admin\" }\ntype Profile { role Role }",
		"package orders\ntype Order { id string }"), Options{})
	expectNoDiags(t, diags)
	pkg, ed := proj.RolesEnum("account.Role")
	if pkg == nil || pkg.Name != "account" || ed == nil || ed.Name != "Role" {
		t.Fatalf("RolesEnum = %v, %v", pkg, ed)
	}
	if v := EnumMember(ed, "Admin"); v == nil || EnumMemberWire(v) != "admin" {
		t.Errorf("EnumMember(Admin) = %v", v)
	}
	if v := EnumMember(ed, "admin"); v != nil {
		t.Errorf("EnumMember takes a wire value: %v", v)
	}
	for _, ref := range []string{"", "Role", "orders.Role", "account.Profile", "missing.Role", "a.account.Role"} {
		if pkg, ed := proj.RolesEnum(ref); pkg != nil || ed != nil {
			t.Errorf("RolesEnum(%q) = %v, %v, want none", ref, pkg, ed)
		}
	}
}

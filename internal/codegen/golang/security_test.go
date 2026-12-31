package golang

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/designopts"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// securedSrc guards a route with every kind of scheme and in every shape of an auth.Require, beside
// routes and an mcp block that nothing guards.
var securedSrc = []string{`package account
enum Role { Admin = "admin"  Seller = "seller" }`, `package shop
middleware Audit
type Order { id string @path }
@prefix("/orders")
@security(bearer)
@middlewares(Audit)
service Orders {
	get Mine /mine { response Order }
	@roles(Admin, Seller)
	get All /all { response Order }
	@security(bearer, opsToken)
	@timeout(5s)
	delete Purge /{id} { request Order }
	@ignoreSecurity
	@security(bearer)
	@security(partnerKey, opsToken)
	@roles(Seller)
	post Create / { response Order }
	@ignoreSecurity
	@security(github)
	get Repos /repos { response Order }
	@ignoreSecurity
	@security(sso)
	get Team /team { response Order }
	@ignoreSecurity
	@security(feedKey)
	get Feed /feed { response Order }
	@ignoreSecurity
	@security(session)
	get Page /page { response Order }
	@ignoreSecurity
	@security(provider)
	@middlewares(Audit)
	post Paid /paid { response Order }
	@ignoreSecurity
	get Track /{id}/track { request Order  response Order }
}
@security(opsToken)
@roles(Admin)
extend service Orders {
	@roles(Seller)
	get Export /export { response Order }
}
mcp Desk {
	@doc("Say the desk is open.")
	tool Ping {}
}
service Status {
	get Up /up { response Order }
}`}

// ssoURL is the discovery document of the issuer of [securedConfig].
const ssoURL = "https://sso.example.com/.well-known/openid-configuration"

// securedConfig is [scaffoldConfig] with security.enforce and the schemes [securedSrc] names.
func securedConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := scaffoldConfig(t)
	cfg.Security = config.Security{Enforce: true, Roles: "account.Role"}
	cfg.OpenAPI.SecuritySchemes = map[string]config.SecurityScheme{
		"bearer":     {Type: "http", Scheme: "bearer", BearerFormat: "JWT"},
		"github":     {Type: "oauth2", BearerFormat: "JWT"}, // a field of http alone: no JWT scaffold
		"provider":   {Type: "http", Scheme: "basic"},
		"partnerKey": {Type: "apiKey", In: "header", Name: "x-partner-key"},
		"opsToken":   {Type: "apiKey", In: "header", Name: "X-Ops-Token"},
		"feedKey":    {Type: "apiKey", In: "query", Name: "key"},
		"session":    {Type: "apiKey", In: "cookie", Name: "sid"},
		"sso":        {Type: "openIdConnect", OpenIDConnectURL: ssoURL},
		"unused":     {Type: "http", Scheme: "bearer"},
	}
	return cfg
}

// analyzeWith analyses sources under the manifest cfg.
func analyzeWith(t *testing.T, cfg *config.Config, sources ...string) *semantic.Project {
	t.Helper()
	files := make([]*ast.File, 0, len(sources))
	for _, src := range sources {
		files = append(files, parseDesign(t, "test.craftgo", src))
	}
	proj, diags := semantic.AnalyzeProject(files, designopts.For("", cfg))
	failOnErrors(t, diags)
	return proj
}

// generated runs Generate over sources in a new directory and returns the files it wrote, by
// slash path.
func generated(t *testing.T, cfg *config.Config, sources ...string) map[string]string {
	t.Helper()
	root := t.TempDir()
	if err := Generate(analyzeWith(t, cfg, sources...), nil, cfg, root, nil); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = string(body)
		if filepath.Ext(path) == ".go" {
			mustParseGo(t, string(body))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// What security.enforce adds to a project matches its goldens.
func TestGuardsArePinned(t *testing.T) {
	files := generated(t, securedConfig(t), securedSrc...)
	goldens := map[string]string{
		"internal/routes/orders/routes.go":          "routes-secured.go",
		"internal/wiring/wiring.go":                 "wiring-secured.go",
		"svccontext/middlewares.go":                 "middlewares-secured.go",
		"svccontext/svccontext.go":                  "svccontext-secured.go",
		"main.go":                                   "main-secured.go",
		"config/config.go":                          "config-secured.go",
		"config/config.yaml":                        "config-secured.yaml",
		"config/example.config.yaml":                "example-config-secured.yaml",
		"internal/security/principal.go":            "security-principal.go",
		"internal/security/roles.go":                "security-roles.go",
		"internal/security/bearer_security.go":      "security-jwt.go",
		"internal/security/github_security.go":      "security-bearer.go",
		"internal/security/sso_security.go":         "security-openid-connect.go",
		"internal/security/provider_security.go":    "security-basic.go",
		"internal/security/partner_key_security.go": "security-header.go",
		"internal/security/feed_key_security.go":    "security-query.go",
		"internal/security/session_security.go":     "security-cookie.go",
		"internal/security/ops_token_security.go":   "",
	}
	for _, rel := range slices.Sorted(maps.Keys(goldens)) {
		body, ok := files[rel]
		if !ok {
			t.Errorf("no %s written", rel)
			continue
		}
		if goldens[rel] != "" {
			expectGolden(t, goldens[rel], body)
		}
	}
	for rel := range files {
		if _, ok := goldens[rel]; !ok && strings.HasPrefix(rel, "internal/security/") {
			t.Errorf("%s is written for no scheme of a guarded route", rel)
		}
	}
	for _, rel := range []string{"internal/routes/desk/routes.go", "internal/routes/status/routes.go"} {
		mustContainNone(t, files[rel], "auth", "Security")
	}
}

// guardArgs keeps the order the guard asks in, the schemes of every place ahead of the one question
// about the roles, and drops a scheme argument an earlier one repeats.
func TestGuardArgs(t *testing.T) {
	names := func(list string) []ast.ArgName {
		var out []ast.ArgName
		for name := range strings.FieldsSeq(list) {
			out = append(out, ast.ArgName{Value: name})
		}
		return out
	}
	place := func(roles string, alternatives ...string) semantic.GuardPlace {
		p := semantic.GuardPlace{Roles: names(roles)}
		for _, a := range alternatives {
			p.Alternatives = append(p.Alternatives, names(a))
		}
		return p
	}
	for _, c := range []struct {
		name   string
		places []semantic.GuardPlace
		want   string
	}{
		{"nothing", nil, ""},
		{"one scheme", []semantic.GuardPlace{place("", "a")}, "a"},
		{"schemes required together", []semantic.GuardPlace{place("", "a b")}, "a, b"},
		{"alternatives", []semantic.GuardPlace{place("", "a", "b")}, "auth.Any(a, b)"},
		{"an alternative of several", []semantic.GuardPlace{place("", "a", "b c")}, "auth.Any(a, auth.All(b, c))"},
		{"one alternative twice", []semantic.GuardPlace{place("", "a b", "a b")}, "a, b"},
		{"two places", []semantic.GuardPlace{place("", "a"), place("", "b")}, "a, b"},
		{"alternatives in two places", []semantic.GuardPlace{place("", "a", "b"), place("", "c", "d")}, "auth.Any(a, b), auth.Any(c, d)"},
		{"a scheme repeated", []semantic.GuardPlace{place("", "a"), place("", "a b")}, "a, b"},
		{"alternatives repeated", []semantic.GuardPlace{place("", "a", "b"), place("", "a", "b")}, "auth.Any(a, b)"},
		{"a scheme and then a choice", []semantic.GuardPlace{place("", "a"), place("", "a", "b")}, "a, auth.Any(a, b)"},
		{"roles", []semantic.GuardPlace{place("X Y", "a")}, "a, Of(X Y)"},
		{"roles go last", []semantic.GuardPlace{place("X", "a"), place("Y", "b")}, "a, b, Of(X Y)"},
		{"roles of a place without a scheme", []semantic.GuardPlace{place("", "a"), place("X")}, "a, Of(X)"},
		{"a role repeated", []semantic.GuardPlace{place("X Y", "a"), place("Z X")}, "a, Of(X Y Z)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := guardArgs(c.places, func(scheme string) string { return scheme }, func(roles []ast.ArgName) string {
				return "Of(" + strings.ReplaceAll(joinNames(roles), ",", "") + ")"
			})
			if s := strings.Join(got, ", "); s != c.want {
				t.Errorf("guardArgs = %q, want %q", s, c.want)
			}
		})
	}
}

// Without security.enforce an @security generates nothing, and with it a design that guards no route
// generates what it does without.
func TestNoGuardGeneratesNothing(t *testing.T) {
	const guarded = `package shop
type Order { id string }
@security(bearer)
service Orders { get Mine /mine { response Order } }`
	open := strings.Replace(guarded, "@security(bearer)\n", "", 1)

	enforced := securedConfig(t)
	enforced.Security.Roles = ""
	documented := securedConfig(t)
	documented.Security = config.Security{}
	want := generated(t, documented, open)
	for name, got := range map[string]map[string]string{
		"documented only": generated(t, documented, guarded),
		"nothing guarded": generated(t, enforced, open),
	} {
		if !maps.Equal(got, want) {
			t.Errorf("%s: the output differs from an open design's", name)
		}
	}
	if maps.Equal(generated(t, enforced, guarded), want) {
		t.Error("an enforced @security changed nothing, so the comparison proves nothing")
	}
}

// The locals of RegisterRoutes take no name the file binds or Go reads, and the imports none of the
// locals.
func TestGuardLocalsAvoidBoundNames(t *testing.T) {
	cfg := securedConfig(t)
	cfg.Security.Roles = "auth.Role"
	cfg.OpenAPI.SecuritySchemes = map[string]config.SecurityScheme{}
	var decs strings.Builder
	for _, name := range []string{"func", "server", "string", "svcCtx", "transport", "user_key"} {
		cfg.OpenAPI.SecuritySchemes[name] = config.SecurityScheme{Type: "apiKey", In: "header", Name: name}
		decs.WriteString("\t@security(" + name + ")\n")
	}
	files := generated(t, cfg, `package auth
enum Role { Admin }`, `package shop
type Order { id string }
service Orders {
`+decs.String()+`	@roles(Admin)
	get Mine /mine { response Order }
}`)
	mustContainAll(t, files["internal/routes/orders/routes.go"],
		`auth2 "example.com/app/internal/types/auth"`,
		`func2 := auth.Header("Func", svcCtx.Security.Func)`,
		`server2 := auth.Header("Server", svcCtx.Security.Server)`,
		`string2 := `, `svcCtx2 := `, `transport2 := `, `userKey := auth.Header("User_key", svcCtx.Security.UserKey)`,
		`transport.Mine(svcCtx), auth.Require(auth.Any(func2, server2, string2, svcCtx2, transport2, userKey), roles.Of(auth2.RoleAdmin))`,
	)
	mustContainAll(t, files["svccontext/middlewares.go"], "Roles auth.Roles[auth2.Role]")
	mustContainAll(t, files["internal/security/roles.go"], "func NewRoles() auth.Roles[auth2.Role] {")
}

// Two schemes of one Go name or scaffold file, and a scheme that takes the field of the roles or
// makes no Go name, stop generation before a file is written.
func TestSchemeNamesThatCollide(t *testing.T) {
	for _, c := range []struct {
		schemes  []string
		fileCase string
		want     string
	}{
		{[]string{"user_key", "userKey"}, "", `"userKey" and "user_key" both make the Go name UserKey`},
		{[]string{"roles"}, "", `"roles" makes the Go name Roles, the field of the generated Security struct`},
		{[]string{"_"}, "", `"_" makes no Go name`},
		{[]string{"utf8", "utf_8"}, idents.FileCaseCamel, `"utf8" and "utf_8" both write the scaffold utf8Security.go`},
	} {
		t.Run(strings.Join(c.schemes, " "), func(t *testing.T) {
			cfg := securedConfig(t)
			cfg.Security.Roles = ""
			if c.fileCase != "" {
				cfg.Output.FileCase = c.fileCase
			}
			src := "package shop\ntype Order { id string }\nservice Orders {\n"
			for _, name := range c.schemes {
				cfg.OpenAPI.SecuritySchemes[name] = config.SecurityScheme{Type: "apiKey", In: "header", Name: "X-" + name}
				src += "\t@security(" + name + ")\n"
			}
			proj := analyzeWith(t, cfg, src+"\tget Mine /mine { response Order }\n}")
			root := t.TempDir()
			err := Generate(proj, nil, cfg, root, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Generate = %v, want an error with %q", err, c.want)
			}
			if _, statErr := os.Stat(filepath.Join(root, "internal", "security")); !os.IsNotExist(statErr) {
				t.Errorf("a scaffold was written: %v", statErr)
			}
		})
	}
}

// A middleware called JWT keeps its field: the scaffolds then hold main.go's auth.JWT in no field.
func TestJWTFieldYieldsToAMiddleware(t *testing.T) {
	cfg := securedConfig(t)
	files := generated(t, cfg, append(securedSrc, "package extra\nmiddleware JWT")...)
	mustContainNone(t, files["svccontext/svccontext.go"], "auth")
	mustContainNone(t, files["main.go"], "svc.JWT = jwt")
	mustContainAll(t, files["main.go"], "svc.JWT = middleware.NewJWTMiddleware()", "security.NewBearerSecurity(jwt)")
}

// The JWT of the `auth:` block and those of the openIdConnect schemes are generated each for the
// schemes that take it alone.
func TestEachKindOfJWTIsGeneratedForItsSchemes(t *testing.T) {
	design := func(scheme string) string {
		return "package shop\ntype Order { id string }\n@security(" + scheme + ")\nservice Orders { get Mine /mine { response Order } }"
	}
	shared := map[string][]string{
		"main.go":                    {"jwt, err := auth.NewJWT(cfg.Auth)", "svc.JWT = jwt"},
		"svccontext/svccontext.go":   {"JWT *auth.JWT"},
		"config/config.go":           {`yaml:"auth"`},
		"config/config.yaml":         {"\nauth:\n"},
		"config/example.config.yaml": {"\nauth:\n", "\n  jwksUrl: ", "\n  openIdConnectUrl: "},
	}
	own := map[string][]string{
		"main.go":                    {"ssoJWT, err := auth.NewJWT(cfg.Security.Sso)", "security.NewSsoSecurity(ssoJWT)"},
		"config/config.go":           {"type SecurityConfig struct", "Sso auth.JWTConfig `yaml:\"sso\"`"},
		"config/config.yaml":         {"\nsecurity:\n  sso:\n    openIdConnectUrl: \"" + ssoURL + "\"\n"},
		"config/example.config.yaml": {"\nsecurity:\n  sso:\n", "\n    jwksUrl: "},
	}
	for _, c := range []struct {
		scheme     string
		want, none map[string][]string
	}{
		{"bearer", shared, own},
		{"sso", own, shared},
		{"github", nil, map[string][]string{"main.go": {"NewJWT"}, "config/config.go": {"auth"}, "config/config.yaml": {"auth:", "security:"}}},
	} {
		t.Run(c.scheme, func(t *testing.T) {
			cfg := securedConfig(t)
			cfg.Security.Roles = ""
			files := generated(t, cfg, design(c.scheme))
			for rel, wants := range c.want {
				mustContainAll(t, files[rel], wants...)
			}
			for rel, bans := range c.none {
				mustContainNone(t, files[rel], bans...)
			}
		})
	}
}

// Two openIdConnect schemes whose names differ in an underscore alone have a JWT each, and a URL with
// a quote in it is still YAML.
func TestOpenIDConnectSchemesOfOneCamelName(t *testing.T) {
	cfg := securedConfig(t)
	const quoted = `https://sso.example.com/"a" #b`
	cfg.OpenAPI.SecuritySchemes["utf8"] = config.SecurityScheme{Type: "openIdConnect", OpenIDConnectURL: ssoURL}
	cfg.OpenAPI.SecuritySchemes["utf_8"] = config.SecurityScheme{Type: "openIdConnect", OpenIDConnectURL: quoted}
	cfg.Security.Roles = ""
	files := generated(t, cfg, `package shop
type Order { id string }
@security(utf8)
@security(utf_8)
service Orders { get Mine /mine { response Order } }`)
	mustContainAll(t, files["main.go"],
		"utf8JWT, err := auth.NewJWT(cfg.Security.UTF8)", "utf8JWT2, err := auth.NewJWT(cfg.Security.Utf8)",
		"svc.Security.UTF8 = security.NewUTF8Security(utf8JWT)", "svc.Security.Utf8 = security.NewUtf8Security(utf8JWT2)",
	)
	for _, rel := range []string{"config/config.yaml", "config/example.config.yaml"} {
		var got struct {
			Security map[string]struct {
				OpenIDConnectURL string `yaml:"openIdConnectUrl"`
			} `yaml:"security"`
		}
		if err := yaml.Unmarshal([]byte(files[rel]), &got); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if a, b := got.Security["utf8"].OpenIDConnectURL, got.Security["utf_8"].OpenIDConnectURL; a != ssoURL || b != quoted {
			t.Errorf("%s: openIdConnectUrl = %q and %q, want %q and %q", rel, a, b, ssoURL, quoted)
		}
	}
}

// The security scaffolds are written once and no part of the plan, and their directory is an output
// only under security.enforce, as another key may name it otherwise.
func TestSecurityScaffoldsAreKept(t *testing.T) {
	cfg := securedConfig(t)
	proj := analyzeWith(t, cfg, securedSrc...)
	root := t.TempDir()
	roles := filepath.Join(root, "internal", "security", "roles.go")
	if err := os.MkdirAll(filepath.Dir(roles), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(roles, []byte("package security\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(proj, nil, cfg, root, nil); err != nil {
		t.Fatal(err)
	}
	if got := readGen(t, root, "internal/security/roles.go"); got != "package security\n" {
		t.Errorf("a written roles.go was replaced:\n%s", got)
	}
	paths, files := Plan(proj, nil, cfg, root)
	for _, path := range slices.Concat(slices.Collect(maps.Keys(paths)), files) {
		if strings.HasPrefix(path, filepath.Dir(roles)) {
			t.Errorf("the sweep covers %s", path)
		}
	}
	cfg.Security = config.Security{}
	if dir := outputsOf(cfg).security; dir != (outputDir{}) {
		t.Errorf("without security.enforce output.security is %+v, want none", dir)
	}
}

// After an output.fileCase change, the scheme scaffold left under its old file name is named, as a
// middleware's is.
func TestRecasedSecurityScaffoldIsNamed(t *testing.T) {
	cfg := securedConfig(t)
	proj := analyzeWith(t, cfg, securedSrc...)
	dir := t.TempDir()
	if err := generateSecurity(proj, cfg, dir); err != nil {
		t.Fatal(err)
	}
	if notes := recasedSecurityNotes(proj, cfg, dir); len(notes) != 0 {
		t.Errorf("a scaffold under its own name noted: %v", notes)
	}
	cfg.Output.FileCase = idents.FileCaseKebab
	want := "./internal/security/partner_key_security.go holds the partnerKey security scheme scaffold under the name output.fileCase used to give it, beside partner-key-security.go"
	if notes := recasedSecurityNotes(proj, cfg, dir); !containsNote(notes, want) {
		t.Errorf("notes = %v, want one with %q", notes, want)
	}
}

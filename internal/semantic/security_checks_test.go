package semantic

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// enforced returns the options of a manifest that enforces @security with a
// scheme of each kind, and names account.Role as the enum of the roles.
func enforced() Options {
	schemes := map[string]SecurityScheme{
		"bearer":  {Type: "http", Scheme: "bearer", BearerFormat: "JWT"},
		"oauth2":  {Type: "oauth2"},
		"basic":   {Type: "http", Scheme: "basic"},
		"ops":     {Type: "apiKey", In: "header", Name: "X-Ops-Token"},
		"opsToo":  {Type: "apiKey", In: "header", Name: "x-ops-token"},
		"queryOp": {Type: "apiKey", In: "query", Name: "X-Ops-Token"},
		"rawAuth": {Type: "apiKey", In: "header", Name: "authorization"},
		"mtls":    {Type: "mutualTLS"},
		"digest":  {Type: "http", Scheme: "digest"},
		"nowhere": {Type: "apiKey"},
	}
	opts := Options{EnforceSecurity: true, Schemes: schemes, RolesEnum: "account.Role"}
	for name := range schemes {
		opts.SecuritySchemes = append(opts.SecuritySchemes, name)
	}
	slices.Sort(opts.SecuritySchemes)
	return opts
}

// rolesDecl declares the enum [enforced] names.
const rolesDecl = `package account
enum Role { Admin Seller }`

// securityReport analyses src, a file of package app beside [rolesDecl], and
// returns each diagnostic as its line, code and message.
func securityReport(t *testing.T, opts Options, src string) []string {
	t.Helper()
	_, diags := AnalyzeProject(parseFiles(t, "package app\n"+src, rolesDecl), opts)
	var out []string
	for _, d := range diags {
		out = append(out, fmt.Sprintf("%d %s %s", d.Pos.Line-1, d.Code, d.Msg))
	}
	return out
}

// expectReport fails unless report holds one entry per want, in order, each
// containing the parts of its want that ` ... ` separates.
func expectReport(t *testing.T, src string, report []string, want ...string) {
	t.Helper()
	if len(report) != len(want) {
		t.Errorf("%s\nreported %q, want %q", src, report, want)
		return
	}
	for i, w := range want {
		for _, part := range strings.Split(w, " ... ") {
			if !strings.Contains(report[i], part) {
				t.Errorf("%s\nreported %q, want it to contain %q", src, report[i], part)
			}
		}
	}
}

// An @roles is refused when the manifest does not say what checks it: @security
// is not enforced, or security.roles is unset or names no enum of the design.
func TestRolesNeedTheManifest(t *testing.T) {
	const src = `@security(bearer)
@roles(Admin)
service S {
	@roles(Nobody)
	get A /a {}
}`
	off, unset, unknown, notEnum := enforced(), enforced(), enforced(), enforced()
	off.EnforceSecurity = false
	unset.RolesEnum = ""
	unknown.RolesEnum = "accounts.Role"
	notEnum.RolesEnum = "app.Thing"
	for _, c := range []struct {
		opts     Options
		want     string
		manifest []string // what the manifest itself gets
	}{
		{Options{}, "decorator/ref @roles: nothing checks it ... set `security.enforce: true`", nil},
		{off, "decorator/ref @roles: nothing checks it ... set `security.enforce: true`", nil},
		{unset, "decorator/ref @roles: craftgo.design.yaml does not say which enum ... set `security.roles`", nil},
		{unknown, `decorator/ref @roles: security.roles names "accounts.Role", which is no enum of the design`, []string{`security.roles names "accounts.Role"`}},
		{notEnum, `decorator/ref @roles: security.roles names "app.Thing", which is no enum of the design`, []string{`security.roles names "app.Thing"`}},
	} {
		expectReport(t, src, securityReport(t, c.opts, src+"\ntype Thing { id string }"), append(c.manifest, "2 "+c.want, "4 "+c.want)...)
	}
	expectReport(t, src, securityReport(t, enforced(), src), `4 decorator/ref @roles: "Nobody" is not a member`)
}

// A security.roles that names no enum is reported once, on the manifest, in a
// design without an @roles too, and one without a declaration.
func TestRolesEnumIsCheckedOnTheManifest(t *testing.T) {
	root := t.TempDir()
	const guarded = "package app\n@security(bearer)\nservice S { get A /a {} }\ntype Thing { id string }"
	for _, c := range []struct {
		ref     string
		enforce bool
		files   []string
		want    int
	}{
		{"accounts.Role", true, []string{guarded, rolesDecl}, 1},
		{"account.Roles", true, []string{guarded, rolesDecl}, 1},
		{"app.Thing", true, []string{guarded, rolesDecl}, 1},
		{"account.Role", true, nil, 1},
		{"account.Role", true, []string{guarded, rolesDecl}, 0},
		{"", true, []string{guarded, rolesDecl}, 0},
		{"accounts.Role", false, []string{guarded, rolesDecl}, 0},
	} {
		opts := enforced()
		opts.EnforceSecurity, opts.RolesEnum, opts.DesignRoot = c.enforce, c.ref, root
		_, diags := AnalyzeProject(parseFiles(t, c.files...), opts)
		if len(diags) != c.want {
			t.Errorf("security.roles %q, enforce %v: reported %v, want %d", c.ref, c.enforce, diags, c.want)
			continue
		}
		for _, d := range diags {
			if d.Pos.Filename != filepath.Join(root, "craftgo.design.yaml") || d.Pos.Line != 0 || d.Code != CodeRefUnknownSymbol || !d.IsError() ||
				!strings.Contains(d.Msg, fmt.Sprintf("security.roles names %q, which is no enum of the design", c.ref)) {
				t.Errorf("security.roles %q: got %s: %s %s, want an error on the manifest naming it", c.ref, d.Pos, d.Code, d.Msg)
			}
		}
	}
}

func TestRolesRefIsAMemberOfTheEnum(t *testing.T) {
	for src, want := range map[string][]string{
		"@security(bearer)\n@roles(Admin, Seller)\nservice S { get A /a {} }":    nil,
		"@security(bearer)\n@roles([Admin, Seller])\nservice S { get A /a {} }":  nil,
		"@security(bearer)\n@roles(Admin, Buyer)\nservice S { get A /a {} }":     {`2 decorator/ref @roles: "Buyer" is not a member of enum account.Role; expected one of Admin, Seller`},
		"@security(bearer)\n@roles(account.Admin)\nservice S { get A /a {} }":    {`2 decorator/ref @roles: "account.Admin" is not a member`},
		"@security(bearer)\n@roles(\"Admin\")\nservice S { get A /a {} }":        {"2 decorator/argtype"},
		"@security(bearer)\n@roles\nservice S { get A /a {} }":                   {"2 decorator/arity"},
		"@security(bearer)\nservice S { get A /a {} }\n@roles(Admin)\ntype T {}": {"3 decorator/placement @roles is not allowed on type T; valid sites: service, method"},
	} {
		expectReport(t, src, securityReport(t, enforced(), src), want...)
	}
}

// Each place takes one @roles, and an extend block's does not count against
// the method's.
func TestRolesOncePerPlace(t *testing.T) {
	const src = `@security(bearer)
@roles(Admin)
service S { get A /a {} }
@roles(Seller)
extend service S {
	@roles(Admin)
	get B /b {}

	@roles(Admin)
	@roles(Seller)
	get C /c {}
}`
	expectReport(t, src, securityReport(t, enforced(), src), "10 decorator/duplicate duplicate decorator @roles on method S.C")
}

// A method of an extend block that replaces the service's guard may be public,
// or state a guard of its own, with an @ignoreSecurity beside the block's.
func TestMethodIgnoresTheGuardOfABlockThatIgnores(t *testing.T) {
	opts := enforced()
	opts.RolesEnum = "roles.Role"
	pkg, diags := analyzeWith(parseFiles(t, `package app
@security(bearer)
@roles(Admin)
service S {}
@ignoreSecurity
@security(ops)
@roles(Seller)
extend service S {
	get Block /block {}

	@ignoreSecurity
	get Public /public {}

	@ignoreSecurity
	@security(basic)
	get Own /own {}
}`, "package roles\nenum Role { Admin Seller }"), opts)
	expectNoDiags(t, diags)
	want := map[string]string{"Block": "[ops; Seller] => ops", "Public": "=> ", "Own": "[basic; ] => basic"}
	svc := pkg.Services["S"]
	for _, m := range svc.Methods {
		if got := guard(svc.GuardPlaces(m)); got != want[m.Name] {
			t.Errorf("%s: %q, want %q", m.Name, got, want[m.Name])
		}
	}
}

// One method, or one extend block, writes an ignore decorator once.
func TestIgnoreTwiceAtOnePlace(t *testing.T) {
	for _, name := range []string{"ignoreSecurity", "ignoreMiddleware", "ignoreTags"} {
		twice := "@" + name + "\n@" + name + "\n"
		for src, label := range map[string]string{
			"service S {\n" + twice + "get A /a {}\n}":                                     "method S.A",
			"service S {}\n" + twice + "extend service S { get A /a {} }":                  "extend service S",
			"service S {}\n@" + name + "\nextend service S {\n" + twice + "get A /a {}\n}": "method S.A",
		} {
			expectCodeCount(t, src, CodeDecoratorDuplicate, 1)
			expectMsg(t, "duplicate decorator @"+name+" on "+label, src)
		}
	}
}

// An @roles needs an @security on every method it applies to; it is reported
// once, naming the methods without one.
func TestRolesNeedAnAppliedSecurity(t *testing.T) {
	for src, want := range map[string][]string{
		"service S {\n@roles(Admin)\nget A /a {}\n}": {
			`2 decorator/ref @roles: no @security applies to method "A" of service "S"`},
		"@roles(Admin)\nservice S {\nget A /a {}\n@security(bearer)\nget B /b {}\nget C /c {}\n}": {
			`1 decorator/ref @roles: no @security applies to methods "A", "C" of service "S"`},
		"@security(bearer)\nservice S {\n@ignoreSecurity\n@roles(Admin)\nget A /a {}\n}": {
			`4 decorator/ref @roles: no @security applies to method "A"`},
		"@security(bearer)\nservice S {}\n@ignoreSecurity\n@roles(Admin)\nextend service S { get A /a {} }": {
			`4 decorator/ref @roles: no @security applies to method "A"`},
		"@roles(Admin)\nservice S {\n@security(bearer)\nget A /a {}\n@ignoreSecurity\nget B /b {}\n}":                nil,
		"service S {}\n@security(bearer)\nextend service S {\n@roles(Admin)\nget A /a {}\n}":                         nil,
		"@security(bearer)\n@roles(Admin)\nservice S {\n@ignoreSecurity\nget A /a {}\n@roles(Seller) get B /b {}\n}": nil,
		"@roles(Admin)\nservice S {}": nil,
	} {
		expectReport(t, src, securityReport(t, enforced(), src), want...)
	}
}

// With @security enforced a scheme must be declared, a manifest without any
// included, and one the guard can read.
func TestEnforcedSchemeIsDeclaredAndReadable(t *testing.T) {
	const src = "@security(%s)\nservice S { get A /a {} }"
	for _, name := range []string{"bearer", "oauth2", "basic", "ops", "queryOp", "rawAuth"} {
		expectReport(t, name, securityReport(t, enforced(), fmt.Sprintf(src, name)))
	}
	for name, want := range map[string]string{
		"bogus":   `1 decorator/ref @security: scheme "bogus" is not declared in openapi.securitySchemes (known: "basic", `,
		"mtls":    `1 decorator/ref @security: security.enforce cannot check scheme "mtls" (type "mutualTLS"`,
		"digest":  `1 decorator/ref @security: security.enforce cannot check scheme "digest" (type "http", scheme "digest"`,
		"nowhere": `1 decorator/ref @security: security.enforce cannot check scheme "nowhere" (type "apiKey"`,
	} {
		expectReport(t, name, securityReport(t, enforced(), fmt.Sprintf(src, name)), want)
	}
	expectReport(t, "no schemes", securityReport(t, Options{EnforceSecurity: true}, fmt.Sprintf(src, "bearer")),
		`1 decorator/ref @security: scheme "bearer" is not declared ... declare it in openapi.securitySchemes`)
}

// Two schemes required together may not read one place of the request, unless
// another alternative can pass; as alternatives they may, and one scheme named
// twice is one credential.
func TestCredentialClash(t *testing.T) {
	for src, want := range map[string][]string{
		"service S {\n@security(bearer, basic)\nget A /a {}\n}": {
			`2 decorator/ref @security: S.A requires both "bearer" and "basic", and a request carries only one credential in header Authorization`},
		"@security(ops)\nservice S {\n@security(opsToo)\nget A /a {}\n}": {
			`3 decorator/ref @security: S.A requires both "ops" and "opsToo" ... header X-Ops-Token`},
		"@security(rawAuth)\nservice S {}\n@security(bearer)\nextend service S {\nget A /a {}\nget B /b {}\n}": {
			`3 decorator/ref @security: S.A requires both "rawAuth" and "bearer"`},
		"@security(bearer)\n@security(basic)\nservice S {\n@security(oauth2)\nget A /a {}\n}": {
			`4 decorator/ref @security: S.A requires both "bearer" and "oauth2"`},
		"@security(bearer)\nservice S {\n@security(oauth2)\n@security(ops, basic)\nget A /a {}\n}": {
			`3 decorator/ref @security: S.A requires both "bearer" and "oauth2"`,
			`4 decorator/ref @security: S.A requires both "bearer" and "basic"`},
		"@security(ops)\n@security(bearer)\nservice S {\n@security(oauth2)\nget A /a {}\n}":                    nil,
		"@security(bearer)\n@security(oauth2)\nservice S {\n@security(oauth2)\nget A /a {}\n}":                 nil,
		"service S {\n@security(bearer)\n@security(basic)\nget A /a {}\n}":                                     nil,
		"@security(bearer)\nservice S {\n@security(ops, queryOp)\nget A /a {}\n}":                              nil,
		"@security(bearer)\nservice S {\n@security(bearer)\nget A /a {}\n}":                                    nil,
		"@security(bearer)\nservice S {\n@ignoreSecurity\n@security(oauth2)\nget A /a {}\n}":                   nil,
		"@security(bearer)\nservice S {}\n@ignoreSecurity\n@security(basic)\nextend service S { get A /a {} }": nil,
	} {
		expectReport(t, src, securityReport(t, enforced(), src), want...)
	}
}

func TestMiddlewareNamedLikeTheSecurityField(t *testing.T) {
	const src = "middleware Security\nmiddleware SecurityHeaders"
	expectReport(t, src, securityReport(t, enforced(), src), `1 middleware/collision middleware "Security" takes the ServiceContext field`)
	expectReport(t, src, securityReport(t, Options{}, src))
}

// ecommerceShape is example/ecommerce's design as far as @security goes: a
// service that asks for one scheme and methods that name another.
const ecommerceShape = `@security(bearer)
service OrderService {
	get GetOrder /orders/{id} { request OrderRef }

	@security(oauth2)
	post CreateOrder /orders {}

	@ignoreSecurity
	get Track /track {}

	@security(oauth2)
	delete CancelOrder /orders/{id} { request OrderRef }
}
type OrderRef { id string @path }`

// The OAuth2 token and the bearer token ride one header, so each method that
// adds the first to the service's second is refused once @security is enforced.
func TestEcommerceShapeClashesWhenEnforced(t *testing.T) {
	expectReport(t, ecommerceShape, securityReport(t, enforced(), ecommerceShape),
		`5 decorator/ref @security: OrderService.CreateOrder requires both "bearer" and "oauth2"`,
		`11 decorator/ref @security: OrderService.CancelOrder requires both "bearer" and "oauth2"`)
}

// Without security.enforce, @security is checked against the declared names
// alone.
func TestSecurityIsMetadataWithoutEnforce(t *testing.T) {
	opts := enforced()
	opts.EnforceSecurity = false
	src := ecommerceShape + `
middleware Security
service T {
	@security(mtls, digest)
	get A /a {}

	@security(bogus)
	get B /b {}
}`
	expectReport(t, src, securityReport(t, opts, src), `20 decorator/ref @security: scheme "bogus" is not declared in openapi.securitySchemes (known: "basic", `)
	expectReport(t, src, securityReport(t, Options{}, src))
}

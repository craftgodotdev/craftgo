package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fullDesign declares a middleware, an event, a raw bytes field and a routed
// service.
const fullDesign = `package gate

middleware Guard

type Thing {
	id      string
	payload bytes @format(raw)
}

type GetReq {
	id string @path
}

type ThingCreated {
	id string
}

event ThingCreated {
	payload ThingCreated
}

@middlewares(Guard)
service ThingService {
	get GetThing /things/{id} {
		request  GetReq
		response Thing
	}
}
`

// routesOnlyDesign declares no event and no middleware, so the scaffolds
// render the branches fullDesign skips.
const routesOnlyDesign = `package gate

type Thing {
	id string
}

type GetReq {
	id string @path
}

service ThingService {
	get GetThing /things/{id} {
		request  GetReq
		response Thing
	}
}
`

// fullManifest names every gen-once output; its OpenAPI document under the
// project root puts main.go on its embed branch.
const fullManifest = `output:
  types:      ./internal/types
  transport:  ./internal/transport
  routes:     ./internal/routes
  service:    ./internal/service
  middleware: ./internal/middleware
  svccontext: ./svccontext/svccontext.go
  main:       ./main.go
  config:     ./config
  openapi:    ./docs/openapi.yaml
openapi:
  title:   Scaffold Gate
  version: 1.0.0
events:
  targets:
    - lang: go
      out: ./internal/events
`

// eventsOnlyDesign declares an event and no route.
const eventsOnlyDesign = `package gate

type ThingCreated {
	id string
}

event ThingCreated {
	payload ThingCreated
}
`

const eventsOnlyManifest = `output:
  types:      ./internal/types
  transport:  ./internal/transport
  routes:     ./internal/routes
  service:    ./internal/service
  svccontext: ./svccontext/svccontext.go
  main:       ./main.go
  config:     ./config
  openapi:    "-"
events:
  targets:
    - lang: go
      out: ./internal/events
`

// routesOnlyManifest turns the OpenAPI document off, so main.go renders
// without the embed.
const routesOnlyManifest = `output:
  types:      ./internal/types
  transport:  ./internal/transport
  routes:     ./internal/routes
  service:    ./internal/service
  svccontext: ./svccontext/svccontext.go
  main:       ./main.go
  config:     ./config
  openapi:    "-"
`

// toolsOnlyDesign declares no HTTP method: its one route is an mcp block's, whose tools all sit in
// a @group. Its package has the name of the runtime package that route imports.
const toolsOnlyDesign = `package mcp

middleware Guard

type FindReq {
	word string @minLength(1) @doc("The ` + "`word`" + ` to look for.")
}

type Thing {
	id string
}

@doc("Look for another word.")
error NotFound NoThing

@middlewares(Guard)
mcp Desk {
}

@group("desk/v2")
@middlewares(Guard)
extend mcp Desk {
	@doc("Find a thing by a word.")
	@errors(NoThing)
	@timeout(5s)
	tool FindThing {
		request  FindReq
		response Thing
	}

	@doc("Say the desk is open.")
	tool Ping {}
}
`

// guardedDesign guards its routes with each kind of scheme, in one place and in two, together and as
// alternatives, and asks for a role. The scheme `transport` has the name a routes.go gives its
// transport package.
const guardedDesign = `package gate

middleware Guard

enum Role {
	Admin
	Seller
}

type Thing {
	id string
}

@security(bearer)
@middlewares(Guard)
service ThingService {
	get Mine /mine {
		response Thing
	}

	@roles(Admin)
	get All /all {
		response Thing
	}

	@security(opsToken)
	delete Purge /purge {
	}

	@ignoreSecurity
	@security(bearer)
	@security(partnerKey, opsToken)
	post Create /things {
		response Thing
	}

	@ignoreSecurity
	@security(provider)
	post Hook /hook {
	}

	@ignoreSecurity
	@security(github)
	get Repos /repos {
		response Thing
	}

	@ignoreSecurity
	@security(transport)
	get Page /page {
		response Thing
	}

	@ignoreSecurity
	get Open /open {
		response Thing
	}
}
`

// guardedManifest enforces the @security of guardedDesign.
const guardedManifest = routesOnlyManifest + `openapi:
  securitySchemes:
    bearer:
      type: http
      scheme: bearer
      bearerFormat: JWT
    github:
      type: openIdConnect
      openIdConnectUrl: https://github.example.com/.well-known/openid-configuration
    provider:
      type: http
      scheme: basic
    partnerKey:
      type: apiKey
      in: header
      name: X-Partner-Key
    opsToken:
      type: apiKey
      in: query
      name: ops
    transport:
      type: apiKey
      in: cookie
      name: sid
security:
  enforce: true
  roles: gate.Role
`

// scaffoldShape is one generated project: the design that produces it,
// the gen-once files it must contain, and whether the compiler links it
// or only type-checks it.
type scaffoldShape struct {
	name     string
	manifest string
	design   string
	// goScaffolds maps each expected gen-once Go file to the template that
	// writes it.
	goScaffolds map[string]string
	// yamlScaffolds are gen-once files no Go toolchain reads.
	yamlScaffolds map[string]string
	// link checks with `go build`; otherwise with `go vet`.
	link bool
	// typesRoundTrip runs a JSON round trip against the generated types package.
	typesRoundTrip bool
	// guarded sends requests to the routes of guardedDesign.
	guarded bool
}

var scaffoldShapes = []scaffoldShape{
	{
		name:     "events, middleware and docs",
		manifest: fullManifest,
		design:   fullDesign,
		goScaffolds: map[string]string{
			"main.go":                  "main.tmpl",
			"config/config.go":         "config.go.tmpl",
			"svccontext/svccontext.go": "svccontext.go.tmpl",
			"internal/service/thing_service/get_thing.go": "service.tmpl",
			"internal/middleware/guard_middleware.go":     "middleware.tmpl",
		},
		yamlScaffolds: map[string]string{
			"config/config.yaml":         "config.yaml.tmpl",
			"config/example.config.yaml": "example.config.yaml.tmpl",
		},
		link:           true,
		typesRoundTrip: true,
	},
	{
		name:     "routes only",
		manifest: routesOnlyManifest,
		design:   routesOnlyDesign,
		goScaffolds: map[string]string{
			"main.go":                  "main.tmpl",
			"config/config.go":         "config.go.tmpl",
			"svccontext/svccontext.go": "svccontext.go.tmpl",
			"internal/service/thing_service/get_thing.go": "service.tmpl",
		},
	},
	{
		name:     "tools only",
		manifest: routesOnlyManifest,
		design:   toolsOnlyDesign,
		goScaffolds: map[string]string{
			"main.go":                                "main.tmpl",
			"internal/service/desk/v2/find_thing.go": "service.tmpl",
			"internal/service/desk/v2/ping.go":       "service.tmpl",
		},
		link: true,
	},
	{
		name:     "guarded routes",
		manifest: guardedManifest,
		design:   guardedDesign,
		goScaffolds: map[string]string{
			"main.go":                                   "main.tmpl",
			"config/config.go":                          "config.go.tmpl",
			"svccontext/svccontext.go":                  "svccontext.go.tmpl",
			"internal/security/principal.go":            "security_principal.tmpl",
			"internal/security/roles.go":                "security_roles.tmpl",
			"internal/security/bearer_security.go":      "security_scheme.tmpl",
			"internal/security/github_security.go":      "security_scheme.tmpl",
			"internal/security/provider_security.go":    "security_scheme.tmpl",
			"internal/security/partner_key_security.go": "security_scheme.tmpl",
			"internal/security/ops_token_security.go":   "security_scheme.tmpl",
			"internal/security/transport_security.go":   "security_scheme.tmpl",
		},
		yamlScaffolds: map[string]string{
			"config/config.yaml":         "config.yaml.tmpl",
			"config/example.config.yaml": "example.config.yaml.tmpl",
		},
		link:    true,
		guarded: true,
	},
	{
		// With no HTTP method no main.go is written; the rest must still compile.
		name:     "events only",
		manifest: eventsOnlyManifest,
		design:   eventsOnlyDesign,
		goScaffolds: map[string]string{
			"internal/events/gate/events.go": "events.tmpl",
			"internal/wiring/wiring.go":      "wiring.tmpl",
		},
		link: true,
	},
}

// TestScaffoldsCompile generates each shape into an empty directory, so the
// gen-once scaffolds are written, and compiles the result.
func TestScaffoldsCompile(t *testing.T) {
	root := repoRoot(t)
	for _, shape := range scaffoldShapes {
		t.Run(shape.name, func(t *testing.T) {
			dir := generateScaffoldProject(t, root, shape)

			verb := "vet"
			if shape.link {
				verb = "build"
			}
			if out, err := goIn(dir, verb, "./..."); err != nil {
				t.Fatalf("the generated project does not compile: %v\n%s", err, out)
			}

			for rel, tmpl := range shape.yamlScaffolds {
				body, err := os.ReadFile(filepath.Join(dir, rel))
				if err != nil {
					t.Fatalf("%s wrote no %s, so this test no longer covers it: %v", tmpl, rel, err)
				}
				var doc map[string]any
				if err := yaml.Unmarshal(body, &doc); err != nil {
					t.Errorf("%s emits invalid YAML in %s: %v", tmpl, rel, err)
				}
			}
			if len(shape.yamlScaffolds) > 0 {
				assertConfigRoundTrips(t, dir)
			}
			if shape.typesRoundTrip {
				assertRawFieldRoundTrips(t, dir)
			}
			if shape.guarded {
				assertGuardsRefuse(t, dir)
			}
		})
	}
}

// configRoundTripTest decodes the generated config.yaml and example.config.yaml
// into the generated Config and fails on any key the struct lacks.
const configRoundTripTest = `package config

import (
	"bytes"
	"os"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestGeneratedConfigRoundTrips(t *testing.T) {
	for _, name := range []string{"config.yaml", "example.config.yaml"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(body))
		dec.KnownFields(true)
		var c Config
		if err := dec.Decode(&c); err != nil {
			t.Errorf("%s does not fit the Config config.go declares: %v", name, err)
		}
	}
}
`

// configDefaultsTest checks the server settings a config.yaml leaving them out keeps, and that
// one setting them to zero wins.
const configDefaultsTest = `package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGeneratedConfigDefaults(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if s := c.Server; s.ReadTimeout != 30*time.Second || s.MaxBodySize != 10<<20 {
		t.Errorf("left out: %+v, want a 30s read timeout and a 10 MiB body cap", s)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	zero := "server:\n  readTimeout: 0s\n  maxBodySize: 0\n"
	if err := os.WriteFile(path, []byte(zero), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(path); err != nil {
		t.Fatal(err)
	}
	if s := c.Server; s.ReadTimeout != 0 || s.MaxBodySize != 0 {
		t.Errorf("set to zero: %+v, want each zero", s)
	}
}
`

// configWarningsTest checks that Load warns of a missing file and of each key Config lacks, and
// loads the rest.
const configWarningsTest = `package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/log"
)

type warnings struct{ lines *[]string }

func (w warnings) Warn(msg string, fs ...log.Field) {
	for _, f := range fs {
		msg += fmt.Sprintf(" %s=%v", f.Key, f.Value)
	}
	*w.lines = append(*w.lines, msg)
}
func (warnings) Debug(string, ...log.Field)               {}
func (warnings) Info(string, ...log.Field)                {}
func (warnings) Error(string, ...log.Field)               {}
func (w warnings) With(...log.Field) log.Logger           { return w }
func (w warnings) WithContext(context.Context) log.Logger { return w }
func (warnings) Enabled(log.Level) bool                   { return true }

func TestGeneratedConfigWarnings(t *testing.T) {
	var lines []string
	prev := log.Default()
	log.SetDefault(warnings{&lines})
	defer log.SetDefault(prev)

	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.yaml")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("sever:\n  addr: x\nlogging:\n  level: warn\n  levle: debug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Logging.Level != "warn" {
		t.Errorf("logging.level = %q, want the known key loaded", c.Logging.Level)
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{"config file not found", "missing.yaml", "field sever not found", "field levle not found"} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings %q lack %q", got, want)
		}
	}
}
`

// assertConfigRoundTrips runs configRoundTripTest and configWarningsTest in the generated project,
// and configDefaultsTest where the project has an HTTP listener.
func assertConfigRoundTrips(t *testing.T, dir string) {
	t.Helper()
	mustWrite(t, filepath.Join(dir, "config"), "roundtrip_test.go", configRoundTripTest)
	mustWrite(t, filepath.Join(dir, "config"), "warnings_test.go", configWarningsTest)
	if src, err := os.ReadFile(filepath.Join(dir, "config", "config.go")); err == nil && strings.Contains(string(src), "type ServerConfig struct") {
		mustWrite(t, filepath.Join(dir, "config"), "defaults_test.go", configDefaultsTest)
	}
	if out, err := goIn(dir, "test", "./config/"); err != nil {
		t.Errorf("the config YAML templates and config.go.tmpl disagree: %v\n%s", err, out)
	}
}

// rawRoundTripTest checks that a `bytes @format(raw)` field re-encodes the
// exact bytes it decoded.
const rawRoundTripTest = `package gate

import (
	"encoding/json"
	"testing"
)

func TestRawFieldRoundTripsByteForByte(t *testing.T) {
	const raw = ` + "`" + `{"explicit":null,"big":12345678901234567890,"trailing":1.50}` + "`" + `
	in := ` + "`" + `{"id":"t-1","payload":` + "`" + ` + raw + ` + "`" + `}` + "`" + `

	var got Thing
	if err := json.Unmarshal([]byte(in), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(got.Payload) != raw {
		t.Fatalf("payload decoded to %s, want the bytes that arrived: %s", got.Payload, raw)
	}
	out, err := json.Marshal(&got)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if string(out) != in {
		t.Fatalf("re-encoded to %s, want %s", out, in)
	}
}
`

// assertRawFieldRoundTrips runs rawRoundTripTest in the generated types package.
func assertRawFieldRoundTrips(t *testing.T, dir string) {
	t.Helper()
	pkg := filepath.Join("internal", "types", "gate")
	mustWrite(t, filepath.Join(dir, pkg), "roundtrip_test.go", rawRoundTripTest)
	if out, err := goIn(dir, "test", "./"+filepath.ToSlash(pkg)+"/"); err != nil {
		t.Errorf("a raw field does not carry its bytes through unchanged: %v\n%s", err, out)
	}
}

// guardTest sends requests to the routes of guardedDesign: over the scaffolds as generated, which
// let none in, over checks a project wrote, and with a check left unassigned, which stops the boot.
// A request got past the guard when it reaches the Guard middleware.
const guardTest = `package wiring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/auth"
	"github.com/craftgodotdev/craftgo/pkg/server"

	"craftgo.test/scaffoldgate/config"
	"craftgo.test/scaffoldgate/internal/security"
	"craftgo.test/scaffoldgate/internal/types/gate"
	"craftgo.test/scaffoldgate/svccontext"
)

// scaffolded is the ServiceContext main.go builds, with a Guard that answers 204. The github scheme
// takes the tokens of svc.JWT in place of those of its issuer.
func scaffolded(t *testing.T) *svccontext.ServiceContext {
	t.Helper()
	jwt, err := auth.NewJWT(auth.JWTConfig{Secret: strings.Repeat("k", 32)})
	if err != nil {
		t.Fatal(err)
	}
	svc := svccontext.NewServiceContext(&config.Config{})
	svc.JWT = jwt
	svc.Guard = func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}
	svc.Security.Bearer = security.NewBearerSecurity(jwt)
	svc.Security.Github = security.NewGithubSecurity(jwt)
	svc.Security.Provider = security.NewProviderSecurity()
	svc.Security.PartnerKey = security.NewPartnerKeySecurity()
	svc.Security.OpsToken = security.NewOpsTokenSecurity()
	svc.Security.Transport = security.NewTransportSecurity()
	svc.Security.Roles = security.NewRoles()
	return svc
}

// written is scaffolded with checks a project wrote: a token's subject is the caller's role.
func written(t *testing.T) *svccontext.ServiceContext {
	t.Helper()
	svc := scaffolded(t)
	svc.Security.Bearer = auth.JWTVerifier(svc.JWT, func(_ *http.Request, c *auth.Claims) (*security.Principal, error) {
		return &security.Principal{Role: gate.Role(c.Subject)}, nil
	})
	svc.Security.Github = auth.StaticKey("token")
	svc.Security.PartnerKey = auth.StaticKey("partner")
	svc.Security.OpsToken = auth.StaticKey("ops")
	svc.Security.Transport = auth.StaticKey("page")
	svc.Security.Provider = func(_ *http.Request, username, password string) (any, error) {
		if username != "u" || password != "p" {
			return nil, auth.ErrInvalid
		}
		return nil, nil
	}
	svc.Security.Roles = auth.RoleCheck(func(_ *http.Request, p *security.Principal, roles []gate.Role) error {
		for _, role := range roles {
			if p.Role == role {
				return nil
			}
		}
		return auth.ErrForbidden
	})
	return svc
}

func TestGuards(t *testing.T) {
	scaffolds, project := scaffolded(t), written(t)
	as := func(role string) func(*http.Request) {
		token, _, err := project.JWT.Sign(auth.Claims{Subject: role})
		if err != nil {
			t.Fatal(err)
		}
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	}
	header := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, value) }
	}
	none := func(*http.Request) {}
	for _, c := range []struct {
		svc    *svccontext.ServiceContext
		route  string
		sign   func(*http.Request)
		status int
	}{
		{scaffolds, "GET /open", none, 204},
		{scaffolds, "GET /mine", none, 401},
		{scaffolds, "GET /mine", as("Admin"), 501},
		{scaffolds, "GET /all", as("Admin"), 501},
		{scaffolds, "DELETE /purge?ops=ops", as("Admin"), 501},
		{scaffolds, "POST /things?ops=ops", header("X-Partner-Key", "partner"), 501},
		{scaffolds, "POST /hook", func(r *http.Request) { r.SetBasicAuth("u", "p") }, 501},
		{scaffolds, "GET /repos", header("Authorization", "Bearer token"), 401},
		{scaffolds, "GET /repos", as("Admin"), 501},
		{scaffolds, "GET /page", header("Cookie", "sid=page"), 501},

		{project, "GET /mine", as("Seller"), 204},
		{project, "GET /all", none, 401},
		{project, "GET /all", as("Seller"), 403},
		{project, "GET /all", as("Admin"), 204},
		{project, "DELETE /purge", as("Admin"), 401},
		{project, "DELETE /purge?ops=ops", none, 401},
		{project, "DELETE /purge?ops=ops", as("Admin"), 204},
		{project, "POST /things", as("Seller"), 204},
		{project, "POST /things", header("X-Partner-Key", "partner"), 401},
		{project, "POST /things?ops=ops", header("X-Partner-Key", "partner"), 204},
		{project, "POST /hook", func(r *http.Request) { r.SetBasicAuth("u", "p") }, 204},
		{project, "POST /hook", func(r *http.Request) { r.SetBasicAuth("u", "x") }, 401},
		{project, "GET /repos", header("Authorization", "Bearer token"), 204},
		{project, "GET /page", header("Cookie", "sid=page"), 204},
	} {
		srv := server.New(c.svc)
		if _, err := Register(context.Background(), srv, c.svc); err != nil {
			t.Fatal(err)
		}
		method, target, _ := strings.Cut(c.route, " ")
		r, w := httptest.NewRequest(method, target, nil), httptest.NewRecorder()
		c.sign(r)
		srv.Handler().ServeHTTP(w, r)
		if w.Code != c.status {
			t.Errorf("%s (project-written %v) = %d %s, want %d", c.route, c.svc == project, w.Code, w.Body, c.status)
		}
	}
}

func TestUnassignedChecksStopTheBoot(t *testing.T) {
	for want, unassign := range map[string]func(*svccontext.Security){
		"svc.Security.Provider = security.NewProviderSecurity(": func(s *svccontext.Security) { s.Provider = nil },
		"svc.Security.OpsToken = security.NewOpsTokenSecurity(": func(s *svccontext.Security) { s.OpsToken = nil },
		"svc.Security.Roles = security.NewRoles(":               func(s *svccontext.Security) { s.Roles = nil },
	} {
		svc := scaffolded(t)
		unassign(&svc.Security)
		if _, err := Register(context.Background(), server.New(svc), svc); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Register = %v, want an error naming %s", err, want)
		}
	}
}
`

// assertGuardsRefuse runs guardTest in the generated wiring package.
func assertGuardsRefuse(t *testing.T, dir string) {
	t.Helper()
	mustWrite(t, filepath.Join(dir, "internal", "wiring"), "guard_test.go", guardTest)
	if out, err := goIn(dir, "test", "./internal/wiring/"); err != nil {
		t.Errorf("the generated guards let a request in or keep one out: %v\n%s", err, out)
	}
}

// generateScaffoldProject runs gen over shape in a fresh directory and
// returns it, having confirmed every scaffold the shape claims is there.
func generateScaffoldProject(t *testing.T, root string, shape scaffoldShape) string {
	t.Helper()
	// go matches workspace `use` paths against the resolved directory, and on
	// macOS t.TempDir() is under a symlink.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	goVersion := goDirective(t, root)
	design := filepath.Join(dir, "design")

	mustWrite(t, dir, "go.mod", "module craftgo.test/scaffoldgate\n\ngo "+goVersion+"\n")
	mustWrite(t, design, "craftgo.design.yaml", shape.manifest)
	mustWrite(t, design, "api.craftgo", shape.design)

	genProject(t, dir)
	for rel, tmpl := range shape.goScaffolds {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("%s wrote no %s, so this test no longer covers it: %v", tmpl, rel, err)
		}
	}
	writeWorkspace(t, dir, root, goVersion)
	return dir
}

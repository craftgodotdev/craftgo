package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/idents"
)

// TestLoadDefaults checks that an empty manifest loads with the output defaults.
func TestLoadDefaults(t *testing.T) {
	cfg, err := loadManifest(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Output.Types != "./internal/types" {
		t.Errorf("default types: %s", cfg.Output.Types)
	}
	if cfg.Output.Main != "./main.go" {
		t.Error("default main")
	}
	if cfg.Output.Wiring != "./internal/wiring" {
		t.Errorf("output.wiring default = %q", cfg.Output.Wiring)
	}
	if cfg.Output.Config != "./config" {
		t.Error("default config")
	}
	if got := cfg.OpenAPI.APIVersion(); got != "0.1.0" {
		t.Errorf("default openapi.version: %s", got)
	}
}

func TestLoadFullOverride(t *testing.T) {
	cfg, err := loadManifest(t, `output:
  types: ./gen/types
  main: ./cmd/api/main.go
  svccontext: ./internal/svc/svccontext.go
openapi:
  version: 2.1.0
`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OpenAPI.APIVersion() != "2.1.0" {
		t.Error()
	}
	if cfg.Output.Types != "./gen/types" {
		t.Error()
	}
	if cfg.Output.Main != "./cmd/api/main.go" {
		t.Error()
	}
	if cfg.Output.Svccontext != "./internal/svc/svccontext.go" {
		t.Error()
	}
}

// TestLoadWarnsOnUndeclaredKeys checks that a key no field declares loads, is
// ignored, and is named by its path, in document order.
func TestLoadWarnsOnUndeclaredKeys(t *testing.T) {
	cfg, err := loadManifest(t, `package: github.com/old/manifest
output:
  typs: ./gen/types
openapi:
  securitySchemes:
    bearer:
      type: http
      description: Signed by the gateway
events:
  targets:
    - lang: go
      out: ./internal/events
      format: json
proto:
  plugins:
    python: protoc-gen-python
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"package is not a manifest key and is ignored",
		"output.typs is not a manifest key and is ignored",
		"openapi.securitySchemes.bearer.description is not a manifest key and is ignored",
		"events.targets[0].format is not a manifest key and is ignored",
		"proto.plugins.python is not a manifest key and is ignored",
	}
	if !slices.Equal(cfg.Warnings, want) {
		t.Errorf("warnings:\n%s\nwant:\n%s", strings.Join(cfg.Warnings, "\n"), strings.Join(want, "\n"))
	}
	if cfg.Package != "" {
		t.Errorf("Package = %q, want it left for gen to resolve", cfg.Package)
	}
	if cfg.Output.Types != "./internal/types" {
		t.Errorf("output.types = %q, want the default", cfg.Output.Types)
	}
}

// The manifest is its first YAML document: a later one with content is named
// in a warning, a bare `---` or `...` closing the file is not.
func TestLoadWarnsOfALaterDocument(t *testing.T) {
	const warning = "the YAML document after `---` is ignored - the manifest is its first document"
	for body, warns := range map[string]bool{
		"output:\n  types: ./a\n---\noutput:\n  types: ./b\n": true,
		"output:\n  types: ./a\n---\n: [\n":                   true,
		"output:\n  types: ./a\n---\n":                        false,
		"output:\n  types: ./a\n...\n":                        false,
		"---\noutput:\n  types: ./a\n":                        false,
	} {
		cfg, err := loadManifest(t, body)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if got := slices.Contains(cfg.Warnings, warning); got != warns {
			t.Errorf("%q: warned = %v, want %v (%v)", body, got, warns, cfg.Warnings)
		}
		if cfg.Output.Types != "./a" {
			t.Errorf("%q: output.types = %q, want the first document's", body, cfg.Output.Types)
		}
	}
}

// TestLoadEveryDeclaredKeyRaisesNoWarning checks that a manifest setting every
// key, through anchors, aliases and merge keys too, loads without a warning.
func TestLoadEveryDeclaredKeyRaisesNoWarning(t *testing.T) {
	cfg, err := loadManifest(t, `output:
  kind: application
  types: ./internal/types
  transport: ./internal/transport
  routes: ./internal/routes
  service: ./internal/service
  main: ./main.go
  svccontext: ./svccontext/svccontext.go
  openapi: ./docs/openapi.yaml
  middleware: ./internal/middleware
  security: ./internal/security
  wiring: ./internal/wiring
  config: ./config
  pb: ./internal/pb
  grpc: ./internal/grpc
  fileCase: snake
openapi:
  title: API
  version: 1.0.0
  description: The API.
  basePath: /api
  securitySchemes:
    bearer: &bearer
      type: http
      scheme: bearer
      bearerFormat: JWT
    admin: *bearer
    staff:
      <<: *bearer
      bearerFormat: opaque
    key:
      type: apiKey
      in: header
      name: X-API-Key
    oidc:
      type: openIdConnect
      openIdConnectUrl: https://id.example.com/.well-known/openid-configuration
    oauth:
      type: oauth2
      flows:
        implicit: &flow
          authorizationUrl: https://id.example.com/authorize
          refreshUrl: https://id.example.com/refresh
          scopes:
            read: Read access
        password:
          tokenUrl: https://id.example.com/token
        clientCredentials:
          tokenUrl: https://id.example.com/token
        authorizationCode:
          <<: [*flow]
          tokenUrl: https://id.example.com/token
security:
  enforce: true
  roles: account.Role
events:
  targets:
    - lang: go
      out: ./internal/events
proto:
  includes: [./third_party]
  plugins:
    go: protoc-gen-go
    goGrpc: protoc-gen-go-grpc
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("warnings = %q, want none", cfg.Warnings)
	}
}

func TestLoadBadYAML(t *testing.T) {
	if _, err := loadManifest(t, "not: valid: yaml: at: all\n  bad"); err == nil {
		t.Error("expected parse error")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load("/no/such/path/craftgo.design.yaml"); err == nil {
		t.Error("expected error")
	}
}

// TestFindManifestInsideDesignFolder checks that Find reaches `design/` from a
// deep sibling directory.
func TestFindManifestInsideDesignFolder(t *testing.T) {
	root := t.TempDir()
	designDir := filepath.Join(root, "design")
	if err := os.MkdirAll(designDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(designDir, Filename), "")
	deep := filepath.Join(root, "internal", "logic", "userservice")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	_, projectRoot, foundDesign, err := Find(deep)
	if err != nil {
		t.Fatal(err)
	}
	rootAbs, _ := filepath.Abs(root)
	if projectRoot != rootAbs {
		t.Errorf("project root: got %q want %q", projectRoot, rootAbs)
	}
	designAbs, _ := filepath.Abs(designDir)
	if foundDesign != designAbs {
		t.Errorf("design dir: got %q want %q", foundDesign, designAbs)
	}
}

// TestFindManifestAtRoot checks that a manifest in start makes start the
// design folder and its parent the project root.
func TestFindManifestAtRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, Filename), "")
	_, projectRoot, designDir, err := Find(root)
	if err != nil {
		t.Fatal(err)
	}
	rootAbs, _ := filepath.Abs(root)
	if designDir != rootAbs {
		t.Errorf("design dir: got %q want %q", designDir, rootAbs)
	}
	if projectRoot != filepath.Dir(rootAbs) {
		t.Errorf("project root: got %q want %q", projectRoot, filepath.Dir(rootAbs))
	}
}

// TestFindAtUsesDesignParent checks that the project root is the design
// folder's parent, whatever the working directory.
func TestFindAtUsesDesignParent(t *testing.T) {
	root := t.TempDir()
	designDir := filepath.Join(root, "design")
	if err := os.MkdirAll(designDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(designDir, Filename), "")
	t.Chdir(t.TempDir())

	_, projectRoot, foundDesign, err := FindAt(designDir)
	if err != nil {
		t.Fatal(err)
	}
	rootAbs, _ := filepath.Abs(root)
	if projectRoot != rootAbs {
		t.Errorf("project root: got %q want %q", projectRoot, rootAbs)
	}
	designAbs, _ := filepath.Abs(designDir)
	if foundDesign != designAbs {
		t.Errorf("design dir: got %q want %q", foundDesign, designAbs)
	}
}

func TestFindNotFound(t *testing.T) {
	dir := t.TempDir()
	if _, _, _, err := Find(dir); err == nil {
		t.Error("expected error when manifest is missing")
	}
}

func TestFindBadManifest(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, Filename), "not: valid: yaml: at: all\n  bad")
	if _, _, _, err := Find(dir); err == nil {
		t.Error("expected parse error")
	}
}

func TestIsDesignFile(t *testing.T) {
	accept := []string{
		"api.craftgo", "api.cg",
		"design/users/service.craftgo", "design/users/service.cg",
		"/abs/path/x.cg", "/abs/path/x.craftgo",
	}
	for _, p := range accept {
		if !IsDesignFile(p) {
			t.Errorf("IsDesignFile(%q) = false, want true", p)
		}
	}
	reject := []string{
		"craftgo.design.yaml",              // the manifest, not a source file
		"types.go", "README.md", "service", // no/other extension
		"x.craftgo.bak", "x.cgx", "x.c", // near-misses must not match
		"",
	}
	for _, p := range reject {
		if IsDesignFile(p) {
			t.Errorf("IsDesignFile(%q) = true, want false", p)
		}
	}
}

func TestFindBadManifestInsideDesign(t *testing.T) {
	root := t.TempDir()
	designDir := filepath.Join(root, "design")
	if err := os.MkdirAll(designDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(designDir, Filename), "not: valid: yaml: at: all\n  bad")
	if _, _, _, err := Find(root); err == nil {
		t.Error("expected parse error")
	}
}

// TestResolveModulePathAtRoot checks that a go.mod in projectRoot yields its
// module path unchanged.
func TestResolveModulePathAtRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/foo/bar\n\ngo 1.24\n")
	got, err := ResolveModulePath(root)
	if err != nil {
		t.Fatalf("ResolveModulePath: %v", err)
	}
	if got != "github.com/foo/bar" {
		t.Errorf("got %q, want %q", got, "github.com/foo/bar")
	}
}

// TestResolveModulePathMonorepo checks that a project below the go.mod gets
// its relative path appended.
func TestResolveModulePathMonorepo(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/foo/monorepo\n")
	projectRoot := filepath.Join(root, "services", "api")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveModulePath(projectRoot)
	if err != nil {
		t.Fatalf("ResolveModulePath: %v", err)
	}
	if got != "github.com/foo/monorepo/services/api" {
		t.Errorf("got %q, want %q", got, "github.com/foo/monorepo/services/api")
	}
}

// The module path is the `module` directive's argument, quoted or not, in its
// line or block form, without the comments beside it.
func TestResolveModulePathForms(t *testing.T) {
	for label, gomod := range map[string]string{
		"trailing comment":   "module example.com/m1 // billing service\n",
		"deprecated comment": "// Deprecated: use example.com/m2\nmodule example.com/m1 // Deprecated: use example.com/m2\n",
		"quoted":             "module \"example.com/m1\"\n",
		"backquoted":         "module `example.com/m1`\n",
		"block":              "module (\n\texample.com/m1 // billing\n)\n\ngo 1.25\n",
		"after a directive":  "// header\n\nmodule\texample.com/m1\n",
	} {
		t.Run(label, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "go.mod"), gomod)
			got, err := ResolveModulePath(root)
			if err != nil || got != "example.com/m1" {
				t.Errorf("got %q, %v; want example.com/m1", got, err)
			}
		})
	}
}

// TestResolveModulePathNoGoMod checks that a missing go.mod is an error.
func TestResolveModulePathNoGoMod(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveModulePath(deep)
	if err == nil {
		t.Fatal("expected error when no go.mod is found")
	}
}

// TestResolveModulePathClosestGoMod checks that the nearest go.mod wins over a
// parent's.
func TestResolveModulePathClosestGoMod(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/foo/parent\n")
	subModule := filepath.Join(root, "services", "api")
	if err := os.MkdirAll(subModule, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(subModule, "go.mod"), "module github.com/foo/api\n")
	got, err := ResolveModulePath(subModule)
	if err != nil {
		t.Fatalf("ResolveModulePath: %v", err)
	}
	if got != "github.com/foo/api" {
		t.Errorf("got %q, want %q (closest go.mod wins)", got, "github.com/foo/api")
	}
}

// TestResolveModulePathQuotedModuleLine checks that a quoted `module` path is
// unquoted.
func TestResolveModulePathQuotedModuleLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module \"github.com/foo/bar\"\n")
	got, err := ResolveModulePath(root)
	if err != nil {
		t.Fatalf("ResolveModulePath: %v", err)
	}
	if got != "github.com/foo/bar" {
		t.Errorf("got %q, want %q", got, "github.com/foo/bar")
	}
}

func TestLoadFileCaseDefaultsToSnake(t *testing.T) {
	cfg, err := loadManifest(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Output.FileCase != idents.FileCaseSnake {
		t.Errorf("default fileCase = %q, want %q", cfg.Output.FileCase, idents.FileCaseSnake)
	}
}

func TestLoadFileCaseAcceptsKnownAndRejectsUnknown(t *testing.T) {
	for _, v := range []string{idents.FileCaseKebab, idents.FileCaseSnake, idents.FileCaseCamel} {
		cfg, err := loadManifest(t, "output:\n  fileCase: "+v+"\n")
		if err != nil {
			t.Fatalf("Load(fileCase=%s): %v", v, err)
		}
		if cfg.Output.FileCase != v {
			t.Errorf("fileCase = %q, want %q", cfg.Output.FileCase, v)
		}
	}
	if _, err := loadManifest(t, "output:\n  fileCase: pascal\n"); err == nil {
		t.Fatal("Load(fileCase=pascal) = nil error, want rejection")
	}
}

// TestOutputPathMustStayInsideProject checks that validate rejects an output
// path outside the project and accepts one inside.
func TestOutputPathMustStayInsideProject(t *testing.T) {
	escapes := []struct{ name, val string }{
		{"parent", "../shared/types"},
		{"deep parent", "./a/../../shared"},
		{"bare parent", ".."},
		{"absolute", "/tmp/shared"},
	}
	for _, c := range escapes {
		t.Run(c.name, func(t *testing.T) {
			cfg := &Config{Output: Output{Types: c.val}}
			if err := cfg.validate(); err == nil {
				t.Errorf("output.types %q was accepted", c.val)
			}
		})
	}
	inside := []string{"", "-", "./internal/types", "contracts/types", "./a/../b"}
	for _, val := range inside {
		cfg := &Config{Output: Output{Types: val}}
		if err := cfg.validate(); err != nil {
			t.Errorf("output.types %q was rejected: %v", val, err)
		}
	}
}

// TestEventTargetOutMustStayInsideProject checks that validate rejects an
// event target outside the project.
func TestEventTargetOutMustStayInsideProject(t *testing.T) {
	cfg := &Config{Events: Events{Targets: []EventTarget{{Lang: LangGo, Out: "../contracts"}}}}
	if err := cfg.validate(); err == nil {
		t.Error("events.targets out escaping the project was accepted")
	}
}

func TestLoadProtoDefaults(t *testing.T) {
	cfg, err := loadManifest(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Output.PB != "./internal/pb" || cfg.Output.GRPC != "./internal/grpc" {
		t.Errorf("pb = %q grpc = %q", cfg.Output.PB, cfg.Output.GRPC)
	}
	if cfg.Output.PBDisabled() {
		t.Error("pb enabled by default")
	}
	if len(cfg.Proto.Includes) != 0 || cfg.Proto.Plugins != (Plugins{}) {
		t.Errorf("proto = %+v", cfg.Proto)
	}
	contracts, err := loadManifest(t, "output:\n  kind: contracts\n")
	if err != nil {
		t.Fatal(err)
	}
	if contracts.Output.PB != "./gen/pb" {
		t.Errorf("contracts pb = %q", contracts.Output.PB)
	}
}

func TestLoadProtoBlock(t *testing.T) {
	cfg, err := loadManifest(t, `output:
  pb: "-"
proto:
  includes: [./third_party, ./vendor/protos]
  plugins:
    go: /opt/bin/protoc-gen-go
    goGrpc: protoc-gen-go-grpc
`)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Output.PBDisabled() {
		t.Error(`pb: "-" must disable the plugins`)
	}
	if got := cfg.Proto.Includes; len(got) != 2 || got[0] != "./third_party" {
		t.Errorf("includes = %v", got)
	}
	if cfg.Proto.Plugins.Go != "/opt/bin/protoc-gen-go" || cfg.Proto.Plugins.GoGRPC != "protoc-gen-go-grpc" {
		t.Errorf("plugins = %+v", cfg.Proto.Plugins)
	}
}

func TestProtoKeysAreValidated(t *testing.T) {
	cases := map[string]string{
		`output:` + "\n  grpc: \"-\"\n":              `output.grpc cannot be "-"`,
		`output:` + "\n  pb: ../elsewhere\n":         "output.pb",
		`output:` + "\n  grpc: ./internal/types\n":   "output.types and output.grpc both write",
		`output:` + "\n  pb: ./internal/transport\n": "output.transport and output.pb both write",
		`proto:` + "\n  includes: [\"\"]\n":          "proto.includes[0]: an include names a directory",
	}
	for body, want := range cases {
		_, err := loadManifest(t, body)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", body, err, want)
		}
	}
}

// An include root is only read, so it may lie outside the project, beside it
// or anywhere on disk.
func TestIncludesMayLeaveTheProject(t *testing.T) {
	cfg, err := loadManifest(t, "proto:\n  includes: [../shared-protos, /opt/protos, '..\\common']\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.Proto.Includes, []string{"../shared-protos", "/opt/protos", "../common"}; !slices.Equal(got, want) {
		t.Errorf("includes = %v, want %v", got, want)
	}
}

package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/codegen/golang"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/parser"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// eventsConfig is a manifest with the Go event target enabled.
func eventsConfig() *config.Config {
	return &config.Config{
		Package: "example.com/app",
		Output: config.Output{
			Types:      "./internal/types",
			Transport:  "./internal/transport",
			Routes:     "./internal/routes",
			Service:    "./internal/service",
			Svccontext: "./svccontext/svccontext.go",
			Wiring:     "./internal/wiring",
			Middleware: "./internal/middleware",
			Config:     "./config",
			OpenAPI:    "./docs/openapi.yaml",
			Main:       "-",
			FileCase:   idents.FileCaseSnake,
		},
		OpenAPI: config.OpenAPI{Title: "Events", Version: "1.0.0"},
		Events: config.Events{
			Targets: []config.EventTarget{{Lang: config.LangGo, Out: "./internal/events"}},
		},
	}
}

func analyzeProject(t *testing.T, sources ...string) *semantic.Project {
	t.Helper()
	files := make([]*ast.File, 0, len(sources))
	for i, src := range sources {
		p := parser.New("test.craftgo", src)
		f := p.Parse()
		if d := p.Diagnostics(); len(d) > 0 {
			t.Fatalf("parse errors in source %d: %v", i, d)
		}
		files = append(files, f)
	}
	proj, diags := semantic.AnalyzeProject(files, semantic.Options{})
	for _, d := range diags {
		if d.Severity == lexer.SeverityError {
			t.Fatalf("semantic errors: %v", diags)
		}
	}
	return proj
}

const ordersSrc = `package orders
type OrderPlacedPayload { orderId string }
event OrderPlaced { payload OrderPlacedPayload }`

// A design with no event makes the event targets write nothing.
func TestNoEventsGeneratesNothing(t *testing.T) {
	proj := analyzeProject(t, `package p
type P { id string }
service S {
	get Read /r { response P }
}`)
	dir := t.TempDir()
	sel, _ := selection(nil)
	if err := generateEventTargets(proj, eventsConfig(), dir, sel); err != nil {
		t.Fatalf("generate: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no output, got %v", entries)
	}
}

// A target whose out is "-" writes nothing.
func TestDisabledTargetIsSkipped(t *testing.T) {
	proj := analyzeProject(t, ordersSrc)
	cfg := eventsConfig()
	cfg.Events.Targets = []config.EventTarget{{Lang: config.LangGo, Out: "-"}}
	dir := t.TempDir()
	sel, _ := selection(nil)
	if err := generateEventTargets(proj, cfg, dir, sel); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal", "events")); !os.IsNotExist(err) {
		t.Errorf("disabled Go target still produced output (%v)", err)
	}
}

// langTargets has exactly one row per language the manifest accepts.
func TestCatalogueMatchesSupportedLangs(t *testing.T) {
	inCatalogue := map[string]bool{}
	for _, target := range langTargets {
		if inCatalogue[target.lang] {
			t.Errorf("%q has two rows in the catalogue", target.lang)
		}
		inCatalogue[target.lang] = true
	}
	for _, lang := range config.SupportedLangs {
		if !inCatalogue[lang] {
			t.Errorf("config accepts %q but no target generates it", lang)
		}
		delete(inCatalogue, lang)
	}
	for lang := range inCatalogue {
		t.Errorf("catalogue generates %q but config rejects it", lang)
	}
}

// One pass writes the Go event library and the OpenAPI document, each where
// it is configured.
func TestEveryEnabledTargetWritesItsOwnOutput(t *testing.T) {
	proj := analyzeProject(t, ordersSrc)
	dir := t.TempDir()
	if err := Generate(Inputs{Design: proj}, eventsConfig(), dir); err != nil {
		t.Fatalf("generate: %v", err)
	}
	for _, want := range []string{
		filepath.Join("internal", "events", "orders", "events.go"),
		filepath.Join("docs", "openapi.yaml"),
	} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Errorf("target output missing: %s (%v)", want, err)
		}
	}
}

// A run narrowed to one target leaves the other targets' output in place.
func TestTargetSelectionLeavesOtherOutputAlone(t *testing.T) {
	proj := analyzeProject(t, ordersSrc)
	cfg := eventsConfig()
	dir := t.TempDir()
	if err := Generate(Inputs{Design: proj}, cfg, dir); err != nil {
		t.Fatalf("generate all: %v", err)
	}
	goFile := filepath.Join(dir, "internal", "events", "orders", "events.go")
	docFile := filepath.Join(dir, "docs", "openapi.yaml")
	for _, f := range []string{goFile, docFile} {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("first pass missing %s: %v", f, err)
		}
	}
	// Regenerate only the document; the Go output survives.
	if err := Generate(Inputs{Design: proj}, cfg, dir, targetDocs); err != nil {
		t.Fatalf("generate docs: %v", err)
	}
	if _, err := os.Stat(goFile); err != nil {
		t.Errorf("a docs-only run deleted the Go output: %v", err)
	}
}

// An unknown target name fails the run with the list of valid ones.
func TestUnknownTargetIsRejected(t *testing.T) {
	proj := analyzeProject(t, ordersSrc)
	err := Generate(Inputs{Design: proj}, eventsConfig(), t.TempDir(), "rust")
	if err == nil {
		t.Fatal("expected an error for an unknown target")
	}
	for _, want := range []string{"rust", "go", "docs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %q: %v", want, err)
		}
	}
}

// What only the OpenAPI document gets wrong, a component name collision or a
// security scheme an `@security` names without a field its type requires,
// stops a run that writes the document and no other: `--target go` and
// `output.openapi: "-"` write the Go output.
func TestDocumentOnlyErrorsStopOnlyTheDocument(t *testing.T) {
	const securedSrc = `package p
type P { id string }
@security(auth)
service S { get Read /r { response P } }`
	for label, c := range map[string]struct {
		src   string
		setup func(*config.Config)
	}{
		"component name collision": {src: `package p
type Order { id string }
type PageOfOrder { hijacked string }
type Page<T> { items T[] }
type Resp { real Page<Order>  fake PageOfOrder }
service S { get Get /g { response Resp } }`, setup: func(*config.Config) {}},
		"oauth2 scheme without flows": {src: securedSrc, setup: func(cfg *config.Config) {
			cfg.OpenAPI.SecuritySchemes = map[string]config.SecurityScheme{"auth": {Type: "oauth2"}}
		}},
		"http scheme without a scheme": {src: securedSrc, setup: func(cfg *config.Config) {
			cfg.OpenAPI.SecuritySchemes = map[string]config.SecurityScheme{"auth": {Type: "http"}}
		}},
	} {
		proj := analyzeProject(t, c.src)
		cfg := eventsConfig()
		c.setup(cfg)
		if err := Generate(Inputs{Design: proj}, cfg, t.TempDir()); err == nil {
			t.Errorf("%s: the run writing the document succeeds", label)
		}
		if err := Generate(Inputs{Design: proj}, cfg, t.TempDir(), config.LangGo); err != nil {
			t.Errorf("%s: --target go fails: %v", label, err)
		}
		cfg.Output.OpenAPI = config.Disabled
		if err := Generate(Inputs{Design: proj}, cfg, t.TempDir()); err != nil {
			t.Errorf("%s: output.openapi %q fails: %v", label, config.Disabled, err)
		}
	}
}

// A tool gets the schema of its arguments on a run that writes no document
// too, from types whose component names the document would refuse.
func TestAToolHasItsSchemaWithoutTheDocument(t *testing.T) {
	proj := analyzeProject(t, `package p
type Order { id string }
type PageOfOrder { hijacked string }
type Page<T> { items T[] }
type Resp { real Page<Order>  fake PageOfOrder }
service S { get Get /g { response Resp } }
mcp Desk {
	@doc("Look.")
	tool Look { request Resp }
}`)
	dir := t.TempDir()
	if err := Generate(Inputs{Design: proj}, eventsConfig(), dir, config.LangGo); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "internal", "routes", "desk", "routes.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"InputSchema: `{", `"items":`, `"hijacked":`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("no %s in the routes of the block:\n%s", want, src)
		}
	}
}

// A new main.go embeds the OpenAPI document when the run writes it or finds
// it on disk, and only then: `--target go` on a fresh project embeds none.
func TestMainEmbedsTheDocumentOnlyWhenOneExists(t *testing.T) {
	proj := analyzeProject(t, `package p
type P { id string }
service S { get Read /r { response P } }`)
	cfg := eventsConfig()
	cfg.Output.Main = "./main.go"
	embeds := func(dir string) bool {
		t.Helper()
		src, err := os.ReadFile(filepath.Join(dir, "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(src), "//go:embed docs/openapi.yaml")
	}
	fresh := t.TempDir()
	if err := Generate(Inputs{Design: proj}, cfg, fresh, config.LangGo); err != nil {
		t.Fatal(err)
	}
	if embeds(fresh) {
		t.Error("--target go on a fresh project embeds a document the run never writes")
	}
	full := t.TempDir()
	if err := Generate(Inputs{Design: proj}, cfg, full); err != nil {
		t.Fatal(err)
	}
	if !embeds(full) {
		t.Error("a full run does not embed the document it writes")
	}
	onDisk := t.TempDir()
	if err := Generate(Inputs{Design: proj}, cfg, onDisk, targetDocs); err != nil {
		t.Fatal(err)
	}
	if err := Generate(Inputs{Design: proj}, cfg, onDisk, config.LangGo); err != nil {
		t.Fatal(err)
	}
	if !embeds(onDisk) {
		t.Error("--target go does not embed the document it finds on disk")
	}
}

// Every name SelectableTargets offers runs.
func TestSelectableTargetsAreKnown(t *testing.T) {
	proj := analyzeProject(t, ordersSrc)
	for _, name := range SelectableTargets() {
		if err := Generate(Inputs{Design: proj}, eventsConfig(), t.TempDir(), name); err != nil {
			t.Errorf("target %q is offered but does not run: %v", name, err)
		}
	}
}

const alphaSrc = `package x
type Placed { id string @minLength(1) }
event Placed { payload Placed }`

// notesMatching returns the notes that contain needle.
func notesMatching(notes []string, needle string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, needle) {
			out = append(out, n)
		}
	}
	return out
}

// A contracts project names leftover application output and does not
// delete it.
func TestContractsProjectNamesLeftoverApplicationOutput(t *testing.T) {
	root := t.TempDir()
	cfg := eventsConfig()
	cfg.Output.Kind = config.KindContracts
	cfg.Output.Main = "./main.go"

	stale := filepath.Join(root, filepath.FromSlash(cfg.Output.Transport), "svc", "handler.go")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte(golang.GeneratedHeader+"\n\npackage svc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	notes := notesMatching(OutputNotes(Inputs{Design: analyzeProject(t, alphaSrc)}, cfg, root), "output.kind is contracts")
	if len(notes) != 1 || !strings.Contains(notes[0], cfg.Output.Transport) {
		t.Errorf("leftover application output must be named: %v", notes)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("it is named, not deleted: %v", err)
	}
}

// With `output.main: "-"` a note asks for the ServiceContext until the
// project writes one.
func TestRuntimeDisabledNamesTheMissingContainer(t *testing.T) {
	root := t.TempDir()
	cfg := eventsConfig()
	cfg.Output.Main = "-"
	proj := analyzeProject(t, alphaSrc)

	if notes := notesMatching(OutputNotes(Inputs{Design: proj}, cfg, root), "yours to write"); len(notes) != 1 {
		t.Errorf("a project with no container must be told: %v", OutputNotes(Inputs{Design: proj}, cfg, root))
	}

	// Once the project supplies one, the note goes.
	dest := filepath.Join(root, filepath.FromSlash(cfg.Output.Svccontext))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("package svccontext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if notes := notesMatching(OutputNotes(Inputs{Design: proj}, cfg, root), "yours to write"); len(notes) != 0 {
		t.Errorf("a hand-written container must silence it: %v", notes)
	}
}

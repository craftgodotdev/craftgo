// Package designopts finds, loads, parses and analyses the design files under
// a design root, and turns a manifest into the analyser's options.
package designopts

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/parser"
	"github.com/craftgodotdev/craftgo/internal/semantic"
	"github.com/craftgodotdev/craftgo/internal/walk"
)

// For returns the analyser options cfg sets for the design at designRoot. A nil
// cfg, or one declaring no security schemes, leaves SecuritySchemes nil, which
// turns the `@security` reference check off.
func For(designRoot string, cfg *config.Config) semantic.Options {
	return semantic.Options{
		SecuritySchemes: securitySchemeNames(cfg),
		EnforceSecurity: security(cfg).Enforce,
		Schemes:         SecuritySchemes(cfg),
		RolesEnum:       security(cfg).Roles,
		BasePath:        basePath(cfg),
		DesignRoot:      designRoot,
		FileCase:        fileCase(cfg),
	}
}

// securitySchemeNames returns the manifest's scheme names sorted, or nil when
// it declares none.
func securitySchemeNames(cfg *config.Config) []string {
	if cfg == nil || len(cfg.OpenAPI.SecuritySchemes) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(cfg.OpenAPI.SecuritySchemes))
}

// SecuritySchemes returns what the guard of an `@security` reads of each
// scheme the manifest declares, by name, or nil when it declares none.
func SecuritySchemes(cfg *config.Config) map[string]semantic.SecurityScheme {
	if cfg == nil || len(cfg.OpenAPI.SecuritySchemes) == 0 {
		return nil
	}
	out := make(map[string]semantic.SecurityScheme, len(cfg.OpenAPI.SecuritySchemes))
	for name, sc := range cfg.OpenAPI.SecuritySchemes {
		out[name] = semantic.SecurityScheme{
			Type:             sc.Type,
			Scheme:           sc.Scheme,
			BearerFormat:     sc.BearerFormat,
			In:               sc.In,
			Name:             sc.Name,
			OpenIDConnectURL: sc.OpenIDConnectURL,
		}
	}
	return out
}

func security(cfg *config.Config) config.Security {
	if cfg == nil {
		return config.Security{}
	}
	return cfg.Security
}

func basePath(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.OpenAPI.BasePath
}

func fileCase(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.Output.FileCase
}

// Source is one design file and the text to analyse: the disk copy, or an
// editor's buffer when one is open.
type Source struct {
	Path string
	Text string
}

// Files lists every design file under designRoot in walk order, as a
// [walk.Design] walk finds them. A directory it cannot read fails the call with
// nil paths; [FilesBestEffort] skips it instead.
func Files(designRoot string) ([]string, error) {
	return designFiles(designRoot, nil)
}

// FilesBestEffort lists every design file under designRoot it can read, in
// walk order, skipping unreadable directories.
func FilesBestEffort(designRoot string) []string {
	out, _ := designFiles(designRoot, func(string, error) error { return nil })
	return out
}

// designFiles lists the design files a [walk.Design] walk of designRoot finds,
// onErr deciding on an unreadable directory.
func designFiles(designRoot string, onErr func(path string, err error) error) ([]string, error) {
	var out []string
	err := walk.Files(designRoot, walk.Design(onErr), func(path string) error {
		if config.IsDesignFile(path) {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Load reads every design file under designRoot from disk.
func Load(designRoot string) ([]Source, error) {
	paths, err := Files(designRoot)
	if err != nil {
		return nil, err
	}
	out := make([]Source, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, Source{Path: p, Text: string(data)})
	}
	return out, nil
}

// Parsed is one parsed design file: its AST and its tokens.
type Parsed struct {
	File   *ast.File
	Tokens []lexer.Token
}

// Parse parses srcs in order and returns them with every parser diagnostic. A
// file without a `package` clause keeps none; [semantic.AnalyzeProject] reports it.
func Parse(srcs []Source) ([]Parsed, []lexer.Diagnostic) {
	out := make([]Parsed, 0, len(srcs))
	var diags []lexer.Diagnostic
	for _, s := range srcs {
		p := parser.New(s.Path, s.Text)
		out = append(out, Parsed{File: p.Parse(), Tokens: p.Tokens()})
		diags = append(diags, p.Diagnostics()...)
	}
	return out, diags
}

// ASTs returns the ASTs of parsed.
func ASTs(parsed []Parsed) []*ast.File {
	out := make([]*ast.File, 0, len(parsed))
	for _, p := range parsed {
		out = append(out, p.File)
	}
	return out
}

// Analyze parses srcs and analyses them as one project rooted at designRoot,
// returning the parser diagnostics followed by the semantic ones.
func Analyze(srcs []Source, designRoot string, cfg *config.Config) (*semantic.Project, []Parsed, []lexer.Diagnostic) {
	parsed, diags := Parse(srcs)
	proj, semDiags := semantic.AnalyzeProject(ASTs(parsed), For(designRoot, cfg))
	return proj, parsed, append(diags, semDiags...)
}

// ProjectOf returns the manifest and design root of the project whose design
// root holds path. Both are zero for an empty path and for a file no loadable
// manifest's design root holds; such a file is analysed on its own.
func ProjectOf(path string) (*config.Config, string) {
	if path == "" {
		return nil, ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, ""
	}
	cfg, _, root, err := config.Find(filepath.Dir(abs))
	if err != nil || !strings.HasPrefix(abs, root+string(filepath.Separator)) {
		return nil, ""
	}
	return cfg, root
}

// SourcePath returns the Path of the source among srcs that is file on disk,
// whatever the case or links in either path; ok is false when none is.
func SourcePath(srcs []Source, file string) (path string, ok bool) {
	for _, s := range srcs {
		if s.Path == file {
			return s.Path, true
		}
	}
	want, err := os.Stat(file)
	if err != nil {
		return "", false
	}
	for _, s := range srcs {
		if got, err := os.Stat(s.Path); err == nil && os.SameFile(want, got) {
			return s.Path, true
		}
	}
	return "", false
}

// FileErrors returns the error diagnostics among diags that are in file or in
// no file; a file with any is not formatted.
func FileErrors(diags []lexer.Diagnostic, file string) []lexer.Diagnostic {
	var out []lexer.Diagnostic
	for _, d := range diags {
		if d.IsError() && (d.Pos.Filename == file || d.Pos.Filename == "") {
			out = append(out, d)
		}
	}
	return out
}

package docs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/semantic"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// ToolSchemas returns the JSON Schema of the arguments of each tool in proj's
// mcp blocks: an object that takes no other names, with every type written
// where it is used and described by its `@doc`, never by a comment.
func ToolSchemas(proj *semantic.Project) (map[*ast.Method]string, error) {
	schemas := map[*ast.Method]string{}
	for pkgName, block := range proj.MCPBlocks() {
		pkg := proj.Packages[pkgName]
		registry := newGenericRegistry()
		registry.resolver = semantic.NewResolver(proj, pkgName)
		registry.inPlace = func(n *ast.NamedTypeRef) *openapi3.Schema { return argumentSchema(n, pkg, registry) }
		for _, tool := range block.Methods {
			if tool.Verb != ast.VerbTool {
				continue
			}
			schema, err := schemaJSON(argumentObject(tool.Request, pkg, registry))
			if err != nil {
				return nil, fmt.Errorf("arguments of tool %s.%s: %w", block.Primary.Name, tool.Name, err)
			}
			schemas[tool] = schema
		}
	}
	return schemas, nil
}

// argumentSchema returns the schema of the enum, the scalar or the struct type
// n names.
func argumentSchema(n *ast.NamedTypeRef, pkg *semantic.Package, registry *genericRegistry) *openapi3.Schema {
	name := n.Name.String()
	if ed := registry.resolver.LookupEnum(name); ed != nil {
		s := enumSchema(ed)
		s.Description = enumMeanings(ed)
		describe(s, ed.Decorators)
		return s
	}
	if sc := registry.resolver.LookupScalar(name); sc != nil {
		s := scalarSchema(sc)
		describe(s, sc.Decorators)
		return s
	}
	return argumentObject(n, pkg, registry)
}

// argumentObject returns the schema of an object holding the fields of the
// type ref names, its mixins' included, or none for a nil ref.
func argumentObject(ref *ast.NamedTypeRef, pkg *semantic.Package, registry *genericRegistry) *openapi3.Schema {
	open := false
	s := &openapi3.Schema{
		Type:                 &openapi3.Types{"object"},
		Properties:           openapi3.Schemas{},
		AdditionalProperties: openapi3.AdditionalProperties{Has: &open},
		// kin-openapi leaves empty Properties out, and some clients refuse an object without them.
		Extensions: map[string]any{"properties": openapi3.Schemas{}},
	}
	td, home := declaredType(ref, registry.resolver)
	if td == nil {
		return s
	}
	keys := map[string]string{}
	for _, rf := range semantic.ResolveInstance(ref, pkg, registry.resolver, nil) {
		if !rf.OnWireBody {
			continue
		}
		f, key := rf.Field, wire.JSONName(rf.Field)
		keys[f.Name] = key
		rf.Field = bareField(f)
		addBodyProperty(s, rf, f.Type, registry)
		p := s.Properties[key].Value
		describe(p, f.Decorators)
		if ex, ok := semantic.ExampleValue(f, registry.resolver); ok {
			p.Examples = []any{ex}
		}
	}
	s.Description = groupNotes(inlineDecorators(td, home), keys)
	describe(s, td.Decorators)
	return s
}

// describe puts the `@doc` in ds, and that they deprecate s, ahead of what s
// says of itself.
func describe(s *openapi3.Schema, ds []*ast.Decorator) {
	own := s.Description
	s.Description = strings.TrimSpace(semantic.Description(ds, nil))
	stampDeprecated(s, ds)
	s.Description = appendDescription(s.Description, own)
}

// enumMeanings says, a line each, what the values of ed mean: each value of an
// int enum by name, `1 = Low: The lowest.`, and a described one of a string
// enum, `low: The lowest.`.
func enumMeanings(ed *ast.EnumDecl) string {
	var lines []string
	for _, v := range ed.EnumValues() {
		if line := enumValueText(v); line != semantic.EnumMemberWireString(v) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// enumValueText returns the wire value of v, with its name when that is a number,
// and what it means.
func enumValueText(v *ast.EnumValue) string {
	text := semantic.EnumMemberWireString(v)
	if v.Kind == ast.EnumInt {
		text += " = " + v.Name
	}
	if meaning := enumValueMeaning(v); meaning != "" {
		text += ": " + meaning
	}
	return text
}

// enumValueMeaning returns the `@doc` of v, and that it is deprecated, on one line.
func enumValueMeaning(v *ast.EnumValue) string {
	return strings.Join(strings.Fields(semantic.DescriptionOrDeprecated(v.Decorators, nil)), " ")
}

// schemaJSON returns the [jsonText] of s, its keys sorted.
func schemaJSON(s *openapi3.Schema) (string, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	var tree any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&tree); err != nil {
		return "", err
	}
	return jsonText(tree)
}

// jsonText returns v as JSON on one line, `<`, `>` and `&` as themselves, which
// encoding/json escapes for HTML.
func jsonText(v any) (string, error) {
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return strings.TrimSuffix(out.String(), "\n"), err
}

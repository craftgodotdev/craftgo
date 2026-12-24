package docs

import (
	"cmp"
	"fmt"
	"math/big"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/semantic"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// formField is the schema of one field of a form, in the keywords the Model
// Context Protocol has for one. A client need not know another, and may refuse
// another format or an empty value to pick, as the Go SDK's does.
type formField struct {
	Type        string      `json:"type"`
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	MinLength   uint64      `json:"minLength,omitempty"`
	MaxLength   *uint64     `json:"maxLength,omitempty"`
	Format      string      `json:"format,omitempty"`
	Minimum     any         `json:"minimum,omitempty"`
	Maximum     any         `json:"maximum,omitempty"`
	OneOf       []formValue `json:"oneOf,omitempty"`
	Default     any         `json:"default,omitempty"`
}

// formValue is a value the user may pick.
type formValue struct {
	Const string `json:"const"`
	Title string `json:"title"`
}

// FormSchemas returns the JSON Schema of the form of each tool in proj's mcp
// blocks that has an `ask`: the fields of its type in the order of the design,
// which a client shows them in, under the names their JSON has. A rule that no
// keyword of [formField] tells is left to the type's Validate, whose message the
// user is asked again with.
func FormSchemas(proj *semantic.Project) (map[*ast.Method]string, error) {
	schemas := map[*ast.Method]string{}
	for pkgName, block := range proj.MCPBlocks() {
		pkg, r := proj.Packages[pkgName], semantic.NewResolver(proj, pkgName)
		for _, tool := range block.Methods {
			if tool.Ask == nil {
				continue
			}
			schema, err := formSchema(semantic.ResolveInstance(tool.Ask, pkg, r, nil), r)
			if err != nil {
				return nil, fmt.Errorf("form of tool %s.%s: %w", block.Primary.Name, tool.Name, err)
			}
			schemas[tool] = schema
		}
	}
	return schemas, nil
}

// formSchema returns the schema of an object of fields, whose types' names resolve
// through r. A field the user may leave out, which one with a default or a
// @nullable one is too, is not in its `required`: a client would refuse the answer.
func formSchema(fields []semantic.ResolvedField, r *semantic.Resolver) (string, error) {
	var properties, required []string
	for _, rf := range fields {
		name, err := jsonText(wire.JSONName(rf.Field))
		if err != nil {
			return "", err
		}
		property, err := jsonText(formFieldOf(rf, r))
		if err != nil {
			return "", err
		}
		properties = append(properties, name+":"+property)
		if rf.SpecRequired && !semantic.FieldIsOptional(rf.Field) {
			required = append(required, name)
		}
	}
	out := `{"type":"object","properties":{` + strings.Join(properties, ",") + `}`
	if len(required) > 0 {
		out += `,"required":[` + strings.Join(required, ",") + `]`
	}
	return out + `}`, nil
}

// formFieldOf returns the schema of rf, whose type's name resolves through r: a
// string, a bool, a number, a datetime, an enum of strings or a scalar over one.
func formFieldOf(rf semantic.ResolvedField, r *semantic.Resolver) formField {
	f, name := rf.Field, rf.Field.Type.Named.Name.String()
	out := formField{Title: idents.ToolTitle(f.Name), Description: fieldText(f, r)}
	out.Default, _ = semantic.ResolveDefaultValue(f, r)
	if ed := r.LookupEnum(name); ed != nil {
		out.Type, out.OneOf = "string", formValues(ed)
		return out
	}
	s := primitiveSchema(name)
	if sc := r.LookupScalar(name); sc != nil {
		s = scalarSchema(sc)
	}
	applyFieldConstraints(f.Decorators, s, rf.ResolvedPrim)
	out.Type = s.Type.Slice()[0]
	out.MinLength, out.MaxLength = s.MinLength, s.MaxLength
	switch s.Format {
	case "email", "uri", "date", "date-time":
		out.Format = s.Format
	}
	out.Minimum = inclusiveBound(s, "minimum", "exclusiveMinimum", 1)
	out.Maximum = inclusiveBound(s, "maximum", "exclusiveMaximum", -1)
	return out
}

// formValues returns the values of ed to pick from, each with its name in words
// and what it means as its title.
func formValues(ed *ast.EnumDecl) []formValue {
	var out []formValue
	for _, v := range ed.EnumValues() {
		title := idents.ToolTitle(v.Name)
		if meaning := enumValueMeaning(v); meaning != "" {
			title += ": " + meaning
		}
		out = append(out, formValue{semantic.EnumMemberWireString(v), title})
	}
	return out
}

// inclusiveBound returns the bound s has as keyword or, for an integer, as strict:
// the next number, step away, that the exclusive bound admits. An exclusive bound of
// any other number has no inclusive form, and is nil as no bound is.
func inclusiveBound(s *openapi3.Schema, keyword, strict string, step int64) any {
	if v, ok := schemaNumber(s, keyword); ok {
		return jsonNumber(v)
	}
	v, ok := schemaNumber(s, strict)
	if !ok || !s.Type.Is("integer") {
		return nil
	}
	return jsonNumber(v.Add(v, new(big.Rat).SetInt64(step)))
}

// fieldText returns the [clientText] of f, or, when it has none, that of the scalar
// or the enum its type names through r.
func fieldText(f *ast.Field, r *semantic.Resolver) string {
	text, name := clientText(f.Decorators), f.Type.Named.Name.String()
	if ed := r.LookupEnum(name); ed != nil {
		return cmp.Or(text, clientText(ed.Decorators))
	}
	if sc := r.LookupScalar(name); sc != nil {
		return cmp.Or(text, clientText(sc.Decorators))
	}
	return text
}

// clientText returns the `@doc` in ds and that they deprecate what they are on, for
// a client that has no mark for the latter.
func clientText(ds []*ast.Decorator) string {
	return strings.TrimSpace(semantic.DescriptionOrDeprecated(ds, nil))
}

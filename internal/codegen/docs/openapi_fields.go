package docs

import (
	"cmp"
	"encoding/json"
	"math/big"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/prims"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// numberArg returns argument i as the exact value it writes; ok is false for
// a non-number.
func numberArg(d *ast.Decorator, i int) (*big.Rat, bool) {
	if i >= len(d.Args) {
		return nil, false
	}
	return numberValue(d.Args[i])
}

// numberValue returns argument a as an exact number.
func numberValue(a *ast.DecoratorArg) (*big.Rat, bool) {
	l, ok := semantic.ParseNumericArg(a)
	if !ok {
		return nil, false
	}
	r := l.Rat()
	return r, r != nil
}

// countValue returns argument a as a count, a whole number up to the uint64
// limit.
func countValue(a *ast.DecoratorArg) (uint64, bool) {
	r, ok := numberValue(a)
	if !ok || !r.IsInt() || r.Sign() < 0 || !r.Num().IsUint64() {
		return 0, false
	}
	return r.Num().Uint64(), true
}

// stampDeprecated marks s deprecated when decs carry @deprecated, appending
// the reason to its description.
func stampDeprecated(s *openapi3.Schema, decs []*ast.Decorator) {
	if !semantic.IsDeprecated(decs) {
		return
	}
	s.Deprecated = true
	if reason := semantic.DeprecatedReason(decs); reason != "" {
		s.Description = appendDescription(s.Description, "Deprecated: "+reason)
	}
}

// applyFieldMetadata stamps f's docs, default, example and constraints onto
// ref, the schema of its value, which admits null when nullable; r resolves
// the names f's type spells.
func applyFieldMetadata(f *ast.Field, ref *openapi3.SchemaRef, r *semantic.Resolver, nullable bool) {
	if ref == nil {
		return
	}
	prim := r.ResolveTypeRef(f.Type).ResolvedPrim
	// A bare $ref takes no sibling keywords, so field metadata wraps it: in
	// `anyOf: [{$ref}, {type: null}]` when nullable, else in an `allOf`.
	if ref.Ref != "" {
		extra := fieldConstraintSchema(f, prim)
		def, hasDef := semantic.ResolveDefaultValue(f, r)
		deprecated := semantic.IsDeprecated(f.Decorators)
		desc := semantic.Description(f.Decorators, f.Doc)
		ex, hasEx := semantic.ExampleValue(f, r)
		if !nullable && extra == nil && !hasDef && !deprecated && desc == "" && !hasEx {
			return
		}
		base := ref.Ref
		ref.Ref = ""
		w := &openapi3.Schema{}
		switch {
		case nullable:
			w.AnyOf = openapi3.SchemaRefs{
				{Ref: base},
				nullSchemaRef(),
			}
			applyFieldConstraints(f.Decorators, w, prim)
		case extra != nil:
			w.AllOf = openapi3.SchemaRefs{{Ref: base}, {Value: extra}}
		default:
			w.AllOf = openapi3.SchemaRefs{{Ref: base}}
		}
		// The doc goes ahead of the note a constraint may have set.
		w.Description = appendDescription(desc, w.Description)
		if hasDef {
			w.Default = def
		}
		stampDeprecated(w, f.Decorators)
		if hasEx {
			setExample(w, ex)
		}
		ref.Value = w
		return
	}
	if ref.Value == nil {
		return
	}
	// An optional ref's wrapper takes the field metadata beside its anyOf.
	if isNullableRefWrapper(ref.Value) {
		if desc := semantic.Description(f.Decorators, f.Doc); desc != "" {
			ref.Value.Description = desc
		}
		if ex, ok := semantic.ExampleValue(f, r); ok {
			setExample(ref.Value, ex)
		}
		if def, ok := semantic.ResolveDefaultValue(f, r); ok {
			ref.Value.Default = def
		}
		stampDeprecated(ref.Value, f.Decorators)
		applyFieldConstraints(f.Decorators, ref.Value, prim)
		return
	}
	if desc := semantic.Description(f.Decorators, f.Doc); desc != "" {
		ref.Value.Description = desc
	}
	if semantic.IsDeprecated(f.Decorators) {
		ref.Value.Deprecated = true
		if reason := semantic.DeprecatedReason(f.Decorators); reason != "" {
			ref.Value.Description = appendDescription(ref.Value.Description, "Deprecated: "+reason)
		}
	}
	if nullable {
		applyNullable(ref.Value)
	}
	if ex, ok := semantic.ExampleValue(f, r); ok {
		setExample(ref.Value, ex)
	}
	if def, ok := semantic.ResolveDefaultValue(f, r); ok {
		ref.Value.Default = def
	}
	applyFieldConstraints(f.Decorators, ref.Value, prim)
}

// setExample sets v as s's example, null too, which the Example field would
// leave out.
func setExample(s *openapi3.Schema, v any) {
	if v != nil {
		s.Example = v
		return
	}
	if s.Extensions == nil {
		s.Extensions = map[string]any{}
	}
	s.Extensions["example"] = nil
}

// paramSchema returns the schema of f's value as a parameter or a header
// carries it: never null, with f's constraints and default. The parameter
// holds f's description, deprecation and example: see [docOf].
func paramSchema(f *ast.Field, registry *genericRegistry) *openapi3.SchemaRef {
	ref := schemaForTypeRef(nonNullType(f), registry)
	applyFieldMetadata(bareField(f), ref, registry.resolver, false)
	return ref
}

// bareField returns f without its description, deprecation and example, for a
// caller that states them itself.
func bareField(f *ast.Field) *ast.Field {
	bare := *f
	bare.Doc = nil
	bare.Decorators = slices.DeleteFunc(slices.Clone(f.Decorators), func(d *ast.Decorator) bool {
		return d != nil && (d.Name == "doc" || d.Name == "deprecated" || d.Name == "example")
	})
	return &bare
}

// paramDoc is what documents a parameter or a header beside its schema.
type paramDoc struct {
	desc, reason string
	deprecated   bool
	example      any
	hasExample   bool
}

// docOf returns the description, deprecation and example of field f, whose
// type's name resolves through r.
func docOf(f *ast.Field, r *semantic.Resolver) paramDoc {
	d := paramDoc{
		desc:       semantic.Description(f.Decorators, f.Doc),
		reason:     semantic.DeprecatedReason(f.Decorators),
		deprecated: semantic.IsDeprecated(f.Decorators),
	}
	d.example, d.hasExample = semantic.ExampleValue(f, r)
	return d
}

// merge folds in d, a later field's of one header: the first description,
// reason and example given stay, and it is deprecated when both are.
func (m *paramDoc) merge(d paramDoc) {
	m.desc = cmp.Or(m.desc, d.desc)
	m.reason = cmp.Or(m.reason, d.reason)
	m.deprecated = m.deprecated && d.deprecated
	if !m.hasExample {
		m.example, m.hasExample = d.example, d.hasExample
	}
}

// apply sets d on p, the deprecation's reason after the description.
func (d paramDoc) apply(p *openapi3.Parameter) {
	p.Description = d.desc
	p.Deprecated = d.deprecated
	if d.deprecated && d.reason != "" {
		p.Description = appendDescription(p.Description, "Deprecated: "+d.reason)
	}
	if d.hasExample {
		p.Example = d.example
	}
}

// fieldConstraintSchema returns a schema of the constraints f, a value of DSL
// primitive prim, adds to the type it refs, or nil when it adds none.
func fieldConstraintSchema(f *ast.Field, prim string) *openapi3.Schema {
	if f == nil || !hasFieldConstraintDecorator(f.Decorators) {
		return nil
	}
	s := &openapi3.Schema{}
	applyFieldConstraints(f.Decorators, s, prim)
	return s
}

// isNullableRefWrapper reports whether s is the [nullableRef] wrapper,
// `anyOf: [{$ref}, {type: null}]`.
func isNullableRefWrapper(s *openapi3.Schema) bool {
	if s == nil || len(s.AnyOf) != 2 || s.Type != nil || len(s.Properties) != 0 {
		return false
	}
	return s.AnyOf[0].Ref != "" && isNullTypeSchema(s.AnyOf[1].Value)
}

// isNullTypeSchema reports whether s has the lone type "null".
func isNullTypeSchema(s *openapi3.Schema) bool {
	return s != nil && s.Type != nil && s.Type.Is("null")
}

// applyNullable adds "null" to s's type list, and to its values when it lists
// them: OpenAPI 3.1 has no `nullable`. A ref has no type list and takes the
// [nullableRef] wrapper.
func applyNullable(s *openapi3.Schema) {
	if s == nil || s.Type == nil {
		return
	}
	if !s.Type.Includes("null") {
		*s.Type = append(*s.Type, "null")
		if len(s.Enum) > 0 {
			s.Enum = append(s.Enum, nil)
		}
	}
}

// appendDescription joins note onto existing after a blank line; when either
// is empty the result is the other.
func appendDescription(existing, note string) string {
	if note == "" {
		return existing
	}
	if existing == "" {
		return note
	}
	return existing + "\n\n" + note
}

// numberField returns the kin-openapi field of numeric keyword key.
func numberField(s *openapi3.Schema, key string) **float64 {
	switch key {
	case "minimum":
		return &s.Min
	case "maximum":
		return &s.Max
	case "multipleOf":
		return &s.MultipleOf
	case "exclusiveMinimum":
		return &s.ExclusiveMin.Value
	case "exclusiveMaximum":
		return &s.ExclusiveMax.Value
	}
	return nil
}

// schemaNumber returns the value of numeric keyword key on s.
func schemaNumber(s *openapi3.Schema, key string) (*big.Rat, bool) {
	var r *big.Rat
	if f := numberField(s, key); f != nil && *f != nil {
		r = new(big.Rat).SetFloat64(**f)
	} else {
		switch v := s.Extensions[key].(type) {
		case float64:
			r = new(big.Rat).SetFloat64(v)
		case json.Number:
			r, _ = new(big.Rat).SetString(string(v))
		}
	}
	return r, r != nil
}

// exactFloatInts bounds the integers a float64 holds and prints digit for
// digit: 2^53.
var exactFloatInts = new(big.Int).Lsh(big.NewInt(1), 53)

// jsonNumber returns v as encoding/json writes it best: an integer beyond 2^53
// as its exact digits, which a float64 would round, any other number as a float64.
func jsonNumber(v *big.Rat) any {
	if v.IsInt() && v.Num().CmpAbs(exactFloatInts) > 0 {
		return json.Number(v.Num().String())
	}
	f, _ := v.Float64()
	return f
}

// setNumber writes v as numeric keyword key: digits of [jsonNumber] through
// Extensions, which marshal as plain keywords, and a float64 in the kin-openapi
// field for key when there is one.
func setNumber(s *openapi3.Schema, key string, v *big.Rat) {
	delete(s.Extensions, key)
	field := numberField(s, key)
	if field != nil {
		*field = nil
	}
	value := jsonNumber(v)
	if f, ok := value.(float64); ok && field != nil {
		*field = &f
		return
	}
	if s.Extensions == nil {
		s.Extensions = map[string]any{}
	}
	s.Extensions[key] = value
}

// tightenBound sets bound key, `minimum`, `maximum` or an exclusive one, to v
// unless s holds a bound on that side as tight, which it otherwise drops: the
// validator runs every decorator, so `@gte(10) @range(0, 100)` enforces a
// minimum of 10, and `@gt(0)` on a uint8 an exclusive minimum of 0 rather
// than the type's minimum 0.
func tightenBound(s *openapi3.Schema, key string, v *big.Rat) {
	lower := key == "minimum" || key == "exclusiveMinimum"
	side := [2]string{"maximum", "exclusiveMaximum"}
	if lower {
		side = [2]string{"minimum", "exclusiveMinimum"}
	}
	for _, held := range side {
		cur, ok := schemaNumber(s, held)
		if !ok {
			continue
		}
		c := cur.Cmp(v)
		if !lower {
			c = -c
		}
		if c > 0 || c == 0 && (held == side[1] || key == side[0]) {
			return
		}
	}
	for _, held := range side {
		delete(s.Extensions, held)
		if f := numberField(s, held); f != nil {
			*f = nil
		}
	}
	setNumber(s, key, v)
}

// emitBound tightens the bound on side of argument a, a bound on a value of
// DSL primitive prim.
func emitBound(s *openapi3.Schema, side semantic.BoundSide, a *ast.DecoratorArg, prim string) {
	v, ok := numberValue(a)
	if !ok {
		return
	}
	if sp, _ := prims.Lookup(prim); sp.Kind == prims.Float {
		v = floatBound(side, v, a, sp.Bits)
	}
	tightenBound(s, boundKeyword(side), v)
}

// floatBound returns the bound on side for literal, argument a on a float of
// width bits, judging the literal and the float the validator checks as the
// validator does.
func floatBound(side semantic.BoundSide, literal *big.Rat, a *ast.DecoratorArg, bits int) *big.Rat {
	l, _ := semantic.ParseNumericArg(a)
	constant, ok := new(big.Rat).SetString(l.Text())
	if !ok {
		return literal
	}
	checked, sent := atWidth(constant, bits), atWidth(literal, bits)
	if checked == nil || sent == nil {
		return literal
	}
	lower := side.Lower
	c := sent.Cmp(checked)
	admitsLiteral := c == 0 && !side.Strict || c > 0 && lower || c < 0 && !lower
	literalLooser := (literal.Cmp(checked) < 0) == lower
	if admitsLiteral == literalLooser {
		return literal
	}
	return checked
}

// atWidth returns r rounded to the nearest float of width bits, as Go rounds
// a constant and parses a request's value; nil past the float's range.
func atWidth(r *big.Rat, bits int) *big.Rat {
	f, _ := r.Float64()
	if bits == 32 {
		f32, _ := r.Float32()
		f = float64(f32)
	}
	return new(big.Rat).SetFloat64(f)
}

// setMinLen and setMaxLen keep the tighter string-length bound.
func setMinLen(s *openapi3.Schema, v uint64) {
	if v > s.MinLength {
		s.MinLength = v
	}
}

func setMaxLen(s *openapi3.Schema, v uint64) {
	if s.MaxLength == nil || v < *s.MaxLength {
		s.MaxLength = &v
	}
}

// itemCountKeyword stores an item count through array or object by s's type,
// matched with Includes so an optional `[array, "null"]` counts as an array.
func itemCountKeyword(s *openapi3.Schema, a *ast.DecoratorArg, array func(uint64), object func(uint64)) {
	u, ok := countValue(a)
	if !ok {
		return
	}
	switch {
	case s.Type != nil && s.Type.Includes("array"):
		array(u)
	case s.Type != nil && s.Type.Includes("object"):
		object(u)
	}
}

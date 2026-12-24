package docs

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/errcat"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/semantic"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

func addSchemas(doc *openapi3.T, pkg *semantic.Package, registry *genericRegistry, names *schemaNames) {
	addTypeSchemas(doc, pkg, registry, names)
	addEnumSchemas(doc, pkg, names)
	addScalarSchemas(doc, pkg, names)
	addErrorSchemas(doc, pkg, registry, names)
}

// addErrorSchemas emits one schema per error, under its type name
// (`UserNotFound` → `UserNotFoundErr`).
func addErrorSchemas(doc *openapi3.T, pkg *semantic.Package, registry *genericRegistry, names *schemaNames) {
	for _, name := range slices.Sorted(maps.Keys(pkg.Errors)) {
		ed := pkg.Errors[name]
		s := &openapi3.Schema{
			Type:       &openapi3.Types{"object"},
			Properties: openapi3.Schemas{},
			Description: fmt.Sprintf("%s error response (HTTP %d).",
				ed.Category, errcat.Status(ed.Category)),
		}
		if semantic.ErrorHasJSONMember(ed, registry.resolver) {
			addErrorBody(s, ed, pkg, registry)
		} else {
			str := func() *openapi3.SchemaRef {
				return &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{"string"}}}
			}
			s.Properties["code"], s.Properties["message"] = str(), str()
			s.Required = []string{"code", "message"}
		}
		names.put(doc, idents.ErrorTypeName(ed.Name), &openapi3.SchemaRef{Value: s})
	}
}

// addErrorBody puts the JSON fields of ed's body in s and its mixins beside
// them in an allOf.
func addErrorBody(s *openapi3.Schema, ed *ast.ErrorDecl, pkg *semantic.Package, registry *genericRegistry) {
	var mixinRefs openapi3.SchemaRefs
	for _, m := range ed.Body {
		switch v := m.(type) {
		case *ast.Field:
			addBodyProperty(s, semantic.ResolveField(v, pkg, registry.resolver.Project()), v.Type, registry)
		case *ast.Mixin:
			if v == nil || v.Ref == nil || v.Ref.Name == nil {
				continue
			}
			mixinRefs = append(mixinRefs, &openapi3.SchemaRef{
				Ref: "#/components/schemas/" + registry.refName(v.Ref),
			})
		}
	}
	wrapAllOfWithHost(s, mixinRefs, nil)
}

// addTypeSchemas emits one schema per non-generic type.
func addTypeSchemas(doc *openapi3.T, pkg *semantic.Package, registry *genericRegistry, names *schemaNames) {
	for _, name := range slices.Sorted(maps.Keys(pkg.Types)) {
		td := pkg.Types[name]
		if len(td.TypeParams) > 0 {
			continue
		}
		names.put(doc, name, &openapi3.SchemaRef{Value: schemaFromTypeDecl(td, nil, pkg, registry)})
	}
}

// dropBodylessRequests deletes from doc the component of each request type
// no documented operation takes a body from, as requestBody says, of each
// mixin such a type embeds that has no field on the body, and of each generic
// instance, when nothing else in doc refs it: it would describe a body that
// never travels.
func dropBodylessRequests(doc *openapi3.T, pkg *semantic.Package, registry *genericRegistry, requestBody map[string]bool) error {
	dropped := map[string]bool{}
	var mixins func(td *ast.TypeDecl)
	mixins = func(td *ast.TypeDecl) {
		for _, m := range td.Body {
			mx, ok := m.(*ast.Mixin)
			if !ok || mx.Ref == nil || mx.Ref.Name == nil || len(mx.Ref.Args) > 0 {
				continue
			}
			name := mx.Ref.Name.String()
			if inner := pkg.Types[name]; inner != nil && !dropped[name] && !hasBodyField(inner, registry) {
				dropped[name] = true
				mixins(inner)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(requestBody)) {
		if td := pkg.Types[name]; td != nil && len(td.TypeParams) == 0 && !requestBody[name] {
			dropped[name] = true
			mixins(td)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	for name := range registry.instances {
		dropped[name] = true
	}
	schemas := doc.Components.Schemas
	refs, err := componentRefs(schemas)
	if err != nil {
		return err
	}
	roots, err := schemaRefs(doc.Paths)
	if err != nil {
		return err
	}
	for name, r := range refs {
		if !dropped[name] {
			roots = append(roots, r...)
		}
	}
	kept := reachable(roots, refs)
	for name := range dropped {
		if !kept[name] {
			delete(schemas, name)
		}
	}
	return nil
}

// hasBodyField reports whether a field of td, a mixin's included, rides the
// JSON body by its own binding.
func hasBodyField(td *ast.TypeDecl, registry *genericRegistry) bool {
	for _, ff := range semantic.FlattenFields(td, "", registry.resolver, nil) {
		if _, offBody := wire.NonBodyBindingKind(ff.Field); !offBody && !wire.HasSensitive(ff.Field.Decorators) {
			return true
		}
	}
	return false
}

// addEnumSchemas emits one schema per enum. When a value has a doc or is
// deprecated, `x-enum-descriptions` describes each value in turn.
func addEnumSchemas(doc *openapi3.T, pkg *semantic.Package, names *schemaNames) {
	for _, name := range slices.Sorted(maps.Keys(pkg.Enums)) {
		ed := pkg.Enums[name]
		s := enumSchema(ed)
		var descs []string
		for _, v := range ed.EnumValues() {
			// A schema has no per-value `deprecated`.
			descs = append(descs, semantic.DescriptionOrDeprecated(v.Decorators, v.Doc))
		}
		if slices.ContainsFunc(descs, func(d string) bool { return d != "" }) {
			s.Extensions = map[string]any{"x-enum-descriptions": descs}
		}
		s.Description = semantic.Description(ed.Decorators, ed.Doc)
		names.put(doc, name, &openapi3.SchemaRef{Value: s})
	}
}

// enumSchema returns the schema of ed's wire values: an `integer` for an int
// enum, else a `string`.
func enumSchema(ed *ast.EnumDecl) *openapi3.Schema {
	s := &openapi3.Schema{Type: &openapi3.Types{"string"}}
	if semantic.EnumKind(ed) == ast.EnumInt {
		s.Type = &openapi3.Types{"integer"}
	}
	for _, v := range ed.EnumValues() {
		s.Enum = append(s.Enum, semantic.EnumMemberWire(v))
	}
	return s
}

// addScalarSchemas emits one schema per scalar.
func addScalarSchemas(doc *openapi3.T, pkg *semantic.Package, names *schemaNames) {
	for _, name := range slices.Sorted(maps.Keys(pkg.Scalars)) {
		sc := pkg.Scalars[name]
		s := scalarSchema(sc)
		// The doc goes ahead of the note `@format(raw)` may have set.
		s.Description = appendDescription(semantic.Description(sc.Decorators, sc.Doc), s.Description)
		names.put(doc, name, &openapi3.SchemaRef{Value: s})
	}
}

// scalarSchema returns the schema of sc: its primitive with its constraint
// keywords.
func scalarSchema(sc *ast.ScalarDecl) *openapi3.Schema {
	s := primitiveSchema(sc.Primitive)
	if s == nil {
		s = &openapi3.Schema{Type: &openapi3.Types{"string"}}
	}
	applyFieldConstraints(sc.Decorators, s, sc.Primitive)
	return s
}

// schemaFromTypeDecl builds td's object schema, substituting subst into its
// field types; subst is nil for a non-generic type.
func schemaFromTypeDecl(td *ast.TypeDecl, subst map[string]*ast.TypeRef, pkg *semantic.Package, registry *genericRegistry) *openapi3.Schema {
	s := &openapi3.Schema{
		Type:       &openapi3.Types{"object"},
		Properties: openapi3.Schemas{},
	}
	s.Description = semantic.Description(td.Decorators, td.Doc)
	if semantic.IsDeprecated(td.Decorators) {
		s.Deprecated = true
	}
	var mixinRefs openapi3.SchemaRefs
	for _, m := range td.Body {
		switch v := m.(type) {
		case *ast.Field:
			ft := v.Type
			if subst != nil {
				ft = semantic.SubstituteTypeRef(v.Type, subst)
			}
			addBodyProperty(s, semantic.ResolveField(v, pkg, registry.resolver.Project()), ft, registry)
		case *ast.Mixin:
			if v == nil || v.Ref == nil || v.Ref.Name == nil {
				continue
			}
			ref := v.Ref
			// A generic host substitutes into the mixin's arguments too:
			// `Box<Leaf>` embedding `Tree<T>` refs `TreeOfLeaf`.
			if subst != nil && len(ref.Args) > 0 {
				cp := *ref
				cp.Args = make([]*ast.TypeRef, len(ref.Args))
				for i, a := range ref.Args {
					cp.Args[i] = semantic.SubstituteTypeRef(a, subst)
				}
				ref = &cp
			}
			mixinRefs = append(mixinRefs, &openapi3.SchemaRef{
				Ref: "#/components/schemas/" + registry.refName(ref),
			})
		}
	}
	crossFragments := typeFragments(td, registry)

	if len(mixinRefs) > 0 {
		wrapAllOfWithHost(s, mixinRefs, crossFragments)
		return s
	}
	if len(crossFragments) > 0 {
		// Without a mixin the own properties still become the first
		// allOf member, ahead of the fragments.
		host := &openapi3.Schema{
			Type:       &openapi3.Types{"object"},
			Properties: s.Properties,
			Required:   s.Required,
		}
		s.Properties = nil
		s.Required = nil
		s.AllOf = append(openapi3.SchemaRefs{{Value: host}}, crossFragments...)
	}
	return s
}

// addBodyProperty puts rf's field, typed ft, in s under its JSON name,
// required when rf.SpecRequired; a field off the body is left out.
func addBodyProperty(s *openapi3.Schema, rf semantic.ResolvedField, ft *ast.TypeRef, registry *genericRegistry) {
	if !rf.OnWireBody {
		return
	}
	ref := schemaForTypeRef(ft, registry)
	applyFieldMetadata(rf.Field, ref, registry.resolver, semantic.FieldIsOptional(rf.Field))
	key := wire.JSONName(rf.Field)
	s.Properties[key] = ref
	if rf.SpecRequired {
		s.Required = append(s.Required, key)
	}
}

// typeFragments returns the cross-field fragments of td's own decorators,
// each member under its JSON key; the schema's mixin refs carry theirs.
func typeFragments(td *ast.TypeDecl, registry *genericRegistry) openapi3.SchemaRefs {
	return crossFieldSchemaFragments(td.Decorators, jsonKeys(td, registry), presentNonNull)
}

// inlineFragments returns the fragments of [inlineDecorators] for a body listing
// td's fields in place, each member under its keys entry, present per present.
func inlineFragments(td *ast.TypeDecl, keys map[string]string, present presence, registry *genericRegistry) openapi3.SchemaRefs {
	return crossFieldSchemaFragments(inlineDecorators(td, registry.resolver), keys, present)
}

// inlineDecorators returns the decorators of td's mixins, recursively and each
// type once, then td's own: the groups a value listing td's fields runs. r is
// the resolver of td's package.
func inlineDecorators(td *ast.TypeDecl, r *semantic.Resolver) []*ast.Decorator {
	var decs []*ast.Decorator
	seen := map[*ast.TypeDecl]bool{}
	var walk func(*ast.TypeDecl, *semantic.Resolver)
	walk = func(td *ast.TypeDecl, r *semantic.Resolver) {
		if td == nil || seen[td] {
			return
		}
		seen[td] = true
		for _, m := range td.Body {
			if mx, ok := m.(*ast.Mixin); ok {
				walk(declaredType(mx.Ref, r))
			}
		}
		decs = append(decs, td.Decorators...)
	}
	walk(td, r)
	return decs
}

// declaredType returns the type ref names through r, nil when it names none,
// and the resolver of the package declaring it.
func declaredType(ref *ast.NamedTypeRef, r *semantic.Resolver) (*ast.TypeDecl, *semantic.Resolver) {
	td, pkg := semantic.LookupMethodType(ref, r)
	if pkg != "" {
		r = semantic.NewResolver(r.Project(), pkg)
	}
	return td, r
}

// presence returns the schema matching a body in which every named member is
// present.
type presence func(names []string) *openapi3.Schema

// crossFieldSchemaFragments returns `@requiresOneOf` as an `anyOf` of "x present" branches and
// `@mutuallyExclusive` as a `not` of "two present", each member under its keys entry, else its name.
func crossFieldSchemaFragments(decs []*ast.Decorator, keys map[string]string, present presence) openapi3.SchemaRefs {
	memberKeys := func(d *ast.Decorator) []string {
		names := semantic.CrossFieldNames(d)
		for i, n := range names {
			names[i] = cmp.Or(keys[n], n)
		}
		return names
	}
	var out openapi3.SchemaRefs
	for _, d := range decs {
		if d == nil {
			continue
		}
		switch d.Name {
		case "requiresOneOf":
			names := memberKeys(d)
			if len(names) == 0 {
				continue
			}
			branches := make(openapi3.SchemaRefs, 0, len(names))
			for _, n := range names {
				branches = append(branches, &openapi3.SchemaRef{Value: present([]string{n})})
			}
			out = append(out, &openapi3.SchemaRef{Value: &openapi3.Schema{
				AnyOf: branches,
			}})
		case "mutuallyExclusive":
			names := memberKeys(d)
			if len(names) < 2 {
				continue
			}
			out = append(out, &openapi3.SchemaRef{Value: &openapi3.Schema{
				Not: anyTwoPresent(names, present),
			}})
		}
	}
	return out
}

// anyTwoPresent matches a body with two or more of names present: the one
// pair's presence, else an `anyOf` of every pair's.
func anyTwoPresent(names []string, present presence) *openapi3.SchemaRef {
	var pairs openapi3.SchemaRefs
	for i, a := range names {
		for _, b := range names[i+1:] {
			pairs = append(pairs, &openapi3.SchemaRef{Value: present([]string{a, b})})
		}
	}
	if len(pairs) == 1 {
		return pairs[0]
	}
	return &openapi3.SchemaRef{Value: &openapi3.Schema{AnyOf: pairs}}
}

// jsonKeys maps the name of each field of td, mixins included, to its JSON
// key; of two fields sharing a name, the first counts.
func jsonKeys(td *ast.TypeDecl, registry *genericRegistry) map[string]string {
	keys := map[string]string{}
	for _, ff := range semantic.FlattenFields(td, "", registry.resolver, nil) {
		if _, dup := keys[ff.Field.Name]; !dup {
			keys[ff.Field.Name] = wire.JSONName(ff.Field)
		}
	}
	return keys
}

// presentNonNull matches a JSON body with every named field present and not
// null, as the runtime counts presence; `required` alone accepts `{"x": null}`.
func presentNonNull(names []string) *openapi3.Schema {
	props := openapi3.Schemas{}
	for _, n := range names {
		props[n] = &openapi3.SchemaRef{Value: &openapi3.Schema{
			Not: nullSchemaRef(),
		}}
	}
	return &openapi3.Schema{
		Required:   append([]string(nil), names...),
		Properties: props,
	}
}

// presentParts matches a multipart body with every named part sent, one in
// text non-empty: the handler binds an empty text part as absent.
func presentParts(text map[string]bool) presence {
	return func(names []string) *openapi3.Schema {
		s := &openapi3.Schema{Required: append([]string(nil), names...)}
		for _, n := range names {
			if !text[n] {
				continue
			}
			if s.Properties == nil {
				s.Properties = openapi3.Schemas{}
			}
			s.Properties[n] = &openapi3.SchemaRef{Value: &openapi3.Schema{MinLength: 1}}
		}
		return s
	}
}

// wrapAllOfWithHost turns s into `allOf: [<mixin refs>, {s's properties},
// <extra>]`, leaving s as it is when there is no mixin ref.
func wrapAllOfWithHost(s *openapi3.Schema, mixinRefs, extra openapi3.SchemaRefs) {
	if len(mixinRefs) == 0 {
		return
	}
	host := &openapi3.Schema{
		Type:       &openapi3.Types{"object"},
		Properties: s.Properties,
		Required:   s.Required,
	}
	all := append(mixinRefs, &openapi3.SchemaRef{Value: host})
	all = append(all, extra...)
	s.Properties = nil
	s.Required = nil
	s.AllOf = all
}

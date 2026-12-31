package semantic

import (
	"net/http"
	"slices"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// SecurityField is the field of the generated ServiceContext that holds what
// checks each scheme and the roles; no middleware may take its name.
const SecurityField = "Security"

// SecurityScheme is the part of an openapi.securitySchemes entry that tells
// the guard of an `@security` what to read and whose tokens to take. Its fields
// are the OpenAPI ones.
type SecurityScheme struct {
	Type             string
	Scheme           string
	BearerFormat     string
	In               string
	Name             string
	OpenIDConnectURL string
}

// SchemeKind is how the guard of an `@security` reads a scheme's credential.
type SchemeKind uint8

const (
	// SchemeUnsupported is a scheme the guard cannot read.
	SchemeUnsupported SchemeKind = iota
	// SchemeBearer is a token in the Authorization header: `http` with
	// `bearer`, `oauth2` or `openIdConnect`.
	SchemeBearer
	// SchemeBasic is a user name and password in the Authorization header:
	// `http` with `basic`.
	SchemeBasic
	// SchemeAPIKey is a key in a header, a query parameter or a cookie.
	SchemeAPIKey
)

// Kind classifies s. An `apiKey` without a name, or in no place OpenAPI
// defines, is [SchemeUnsupported].
func (s SecurityScheme) Kind() SchemeKind {
	switch s.Type {
	case "http":
		// The name of an HTTP authentication scheme is case-insensitive (RFC 9110).
		switch strings.ToLower(s.Scheme) {
		case "bearer":
			return SchemeBearer
		case "basic":
			return SchemeBasic
		}
	case "oauth2", "openIdConnect":
		return SchemeBearer
	case "apiKey":
		switch s.In {
		case wire.BindingHeader, wire.BindingQuery, wire.BindingCookie:
			if s.Name != "" {
				return SchemeAPIKey
			}
		}
	}
	return SchemeUnsupported
}

// IsJWT reports whether the tokens of s are JWTs: those of an openIdConnect
// scheme, and of `http` with `bearer` when its BearerFormat says so. OpenAPI
// defines that field for `http` alone, so it says nothing of an `oauth2` one.
func (s SecurityScheme) IsJWT() bool {
	return s.IsOpenIDConnect() || s.Type == "http" && s.Kind() == SchemeBearer && strings.EqualFold(s.BearerFormat, "JWT")
}

// IsOpenIDConnect reports whether s takes the JWTs of an issuer of its own, the
// one OpenIDConnectURL describes.
func (s SecurityScheme) IsOpenIDConnect() bool { return s.Type == "openIdConnect" }

// CredentialPlace is where a request carries a credential. Two schemes with
// equal places read the same one.
type CredentialPlace struct {
	// In is "header", "query" or "cookie".
	In string
	// Name is the header's canonical name, or the query parameter's or
	// cookie's as declared.
	Name string
}

// String spells p as `header X-Ops-Token`.
func (p CredentialPlace) String() string { return p.In + " " + p.Name }

// Credential returns where a request carries the credential of s; ok is false
// for a [SchemeUnsupported].
func (s SecurityScheme) Credential() (place CredentialPlace, ok bool) {
	switch s.Kind() {
	case SchemeBearer, SchemeBasic:
		return CredentialPlace{In: wire.BindingHeader, Name: "Authorization"}, true
	case SchemeAPIKey:
		if s.In == wire.BindingHeader {
			return CredentialPlace{In: s.In, Name: http.CanonicalHeaderKey(s.Name)}, true
		}
		return CredentialPlace{In: s.In, Name: s.Name}, true
	}
	return CredentialPlace{}, false
}

// GuardPlace is one place that guards a method: its primary service, its
// extend block or the method itself.
type GuardPlace struct {
	// Alternatives holds the schemes of each `@security` of the place, all of
	// which that `@security` requires; none when the place has no `@security`.
	// A request passes the place with any one of them.
	Alternatives [][]ast.ArgName
	// Roles are the names the place's `@roles` lists, nil without one.
	// [GuardRoles] merges those of every place.
	Roles []ast.ArgName
}

// GuardPlaces returns the places that guard m, a method of svc, outermost
// first, leaving out one with neither `@security` nor `@roles` and those an
// `@ignoreSecurity` drops. With security.enforce a request must pass the
// `@security` of every one, then the [GuardRoles] of them all.
func (svc *ServiceInfo) GuardPlaces(m *ast.Method) []GuardPlace {
	security, _ := svc.chain(m, "security")
	roles, _ := svc.chain(m, "roles")
	var out []GuardPlace
	for i := range security {
		var p GuardPlace
		for _, d := range security[i] {
			p.Alternatives = append(p.Alternatives, addNames(nil, ast.ArgNames(d)))
		}
		for _, d := range roles[i] {
			p.Roles = addNames(p.Roles, ast.ArgNames(d))
		}
		if p.Alternatives != nil || p.Roles != nil {
			out = append(out, p)
		}
	}
	return out
}

// GuardRoles returns the names of the `@roles` of places, the
// [ServiceInfo.GuardPlaces] of a method, as the one list the project's logic is
// asked about: the outermost place's first, each once. It is nil when no place
// has an `@roles`.
func GuardRoles(places []GuardPlace) []ast.ArgName {
	var out []ast.ArgName
	for _, p := range places {
		out = addNames(out, p.Roles)
	}
	return out
}

// SecurityRequirements combines the `@security` of places, the
// [ServiceInfo.GuardPlaces] of a method, as security.enforce checks them: a
// request needs every scheme of one requirement. There is one per choice of an
// alternative at each place, each scheme in it once, the outermost place's
// first; one with the schemes of an earlier one is dropped. It is nil when no
// place has an `@security`.
func SecurityRequirements(places []GuardPlace) [][]ast.ArgName {
	var out [][]ast.ArgName
	for _, p := range places {
		if len(p.Alternatives) == 0 {
			continue
		}
		if out == nil {
			out = [][]ast.ArgName{nil}
		}
		var combined [][]ast.ArgName
		for _, outer := range out {
			for _, alt := range p.Alternatives {
				req := addNames(outer, alt)
				if !slices.ContainsFunc(combined, func(have []ast.ArgName) bool { return sameNames(have, req) }) {
					combined = append(combined, req)
				}
			}
		}
		out = combined
	}
	return out
}

// Passable reports whether a request can pass req, one of the
// [SecurityRequirements] of a method, the scheme of each name being that of
// schemes: a request carries one credential in a [CredentialPlace], so no two
// schemes of req may read the same one.
func Passable(req []ast.ArgName, schemes map[string]SecurityScheme) bool {
	return len(credentialClashes(req, schemes)) == 0
}

// credentialClash is two schemes of one requirement that read one place.
type credentialClash struct {
	first, second ast.ArgName
	place         CredentialPlace
}

// credentialClashes returns, in the order of req, each scheme that reads the
// [CredentialPlace] of an earlier one, with the first that does. A scheme the
// guard cannot read clashes with none.
func credentialClashes(req []ast.ArgName, schemes map[string]SecurityScheme) []credentialClash {
	var out []credentialClash
	held := map[CredentialPlace]ast.ArgName{}
	for _, scheme := range req {
		place, ok := schemes[scheme.Value].Credential()
		if !ok {
			continue
		}
		if first, taken := held[place]; taken {
			out = append(out, credentialClash{first, scheme, place})
			continue
		}
		held[place] = scheme
	}
	return out
}

// addNames returns names followed by each of more it does not hold yet.
func addNames(names, more []ast.ArgName) []ast.ArgName {
	out := slices.Clip(names)
	for _, n := range more {
		if !hasName(out, n.Value) {
			out = append(out, n)
		}
	}
	return out
}

// sameNames reports whether a and b, each without repeats, hold the same names
// in any order.
func sameNames(a, b []ast.ArgName) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(n ast.ArgName) bool { return !hasName(b, n.Value) })
}

func hasName(names []ast.ArgName, name string) bool {
	return slices.ContainsFunc(names, func(n ast.ArgName) bool { return n.Value == name })
}

// RolesEnum returns the enum ref, the manifest's security.roles, names as
// `package.Enum`, and its package; both are nil when the design has no such
// enum. [EnumMember] finds the member an `@roles` name refers to.
func (p *Project) RolesEnum(ref string) (*Package, *ast.EnumDecl) {
	pkg, d := p.find("", ref, EnumDecls)
	ed, _ := d.(*ast.EnumDecl)
	return pkg, ed
}

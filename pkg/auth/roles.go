package auth

import (
	"errors"
	"net/http"
	"slices"
)

// Roles answers the role lists of a design: whether r, which carries the caller, may call a method
// that lists roles. nil lets it through, and an error refuses it. The slice is the route's, the same
// for every request: do not change it.
type Roles[R any] func(r *http.Request, roles []R) error

// errNoRoles refuses every request that a nil [Roles] is asked about.
var errNoRoles = errors.New("auth: the route lists roles, but its Roles is nil")

// RoleCheck returns the [Roles] that asks fn about the caller p. A request without a caller, or with
// one that is not a P, is refused with [ErrForbidden]. A nil fn gives a nil Roles.
func RoleCheck[P, R any](fn func(r *http.Request, p P, roles []R) error) Roles[R] {
	if fn == nil {
		return nil
	}
	return func(r *http.Request, roles []R) error {
		p, ok := PrincipalFrom[P](r.Context())
		if !ok {
			return ErrForbidden
		}
		return fn(r, p, roles)
	}
}

// Of returns the requirement that c lets the request through for roles. It names no caller, so it
// goes after the schemes that do. A nil c refuses every request.
func (c Roles[R]) Of(roles ...R) Requirement {
	roles = slices.Clone(roles)
	return roleList(func(r *http.Request) error {
		if c == nil {
			return errNoRoles
		}
		return c(r, roles)
	})
}

// roleList is what [Roles.Of] returns: the question about one list.
type roleList func(r *http.Request) error

func (ask roleList) check(p progress) (progress, []string, error) { return p, nil, ask(p.r) }
func (roleList) challenges() []string                             { return nil }

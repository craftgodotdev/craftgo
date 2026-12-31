// Package auth guards HTTP routes. A [Scheme] reads a credential off a request and has a [Verifier]
// check it, a [Roles] decides what the caller may do, and [Require] makes a middleware of them.
// [JWT] signs the tokens a [Bearer] scheme may carry and verifies them, its own or those of another
// issuer.
package auth

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// Requirement is one thing a request must pass: a [Scheme], or what [Any], [All] or [Roles.Of]
// returns.
type Requirement interface {
	// check returns p with the caller the requirement names, or the error that refuses the request,
	// with p as far as it came and the challenges of every scheme inside.
	check(p progress) (progress, []string, error)
	// challenges returns those of every scheme inside, for a request none of them refused.
	challenges() []string
}

// progress is a request on its way through the requirements of a [Require].
type progress struct {
	r     *http.Request
	named bool // whether a verifier has named the caller r carries
}

// name returns p with caller on its request, unless caller is nil or an earlier one is there.
func (p progress) name(caller any) progress {
	if v := reflect.ValueOf(caller); p.named || caller == nil || v.Kind() == reflect.Pointer && v.IsNil() {
		return p
	}
	return progress{r: p.r.WithContext(WithPrincipal(p.r.Context(), caller)), named: true}
}

// Require returns the middleware of [All]: a request that passes every one of reqs, in the order
// given, reaches the handler with its caller, the first a verifier named, on the context for
// [PrincipalFrom]. Any other goes to the [SetHandleFailure] handler, a 401 with the
// WWW-Authenticate challenges of the schemes inside the requirement that failed.
func Require(reqs ...Requirement) server.Middleware {
	reqs = slices.Clone(reqs)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := progress{r: r}
			for _, req := range reqs {
				var challenges []string
				var err error
				if p, challenges, err = req.check(p); err != nil {
					refuse(w, p.r, challenges, err)
					return
				}
			}
			next.ServeHTTP(w, p.r)
		})
	}
}

// All returns the requirement to pass every one of reqs, checked in the order given up to the first
// that refuses; with none, every request passes.
func All(reqs ...Requirement) Requirement { return allOf(slices.Clone(reqs)) }

// allOf is what [All] returns.
type allOf []Requirement

func (a allOf) check(p progress) (progress, []string, error) {
	for i, req := range a {
		next, refused, err := req.check(p)
		if err != nil {
			return next, slices.Concat(a[:i].challenges(), refused, a[i+1:].challenges()), err
		}
		p = next
	}
	return p, nil, nil
}

func (a allOf) challenges() []string {
	var out []string
	for _, req := range a {
		out = append(out, req.challenges()...)
	}
	return out
}

// Any returns the requirement to pass one of alternatives, the first that does in the order given.
// Each is tried on the request as it came, so a caller named by one that then failed is dropped. When
// none passes, the error is the first that is not [ErrMissing], else ErrMissing.
func Any(alternatives ...Requirement) Requirement { return anyOf(slices.Clone(alternatives)) }

// anyOf is what [Any] returns.
type anyOf []Requirement

func (a anyOf) check(p progress) (progress, []string, error) {
	var first error
	var challenges []string
	for _, req := range a {
		passed, refused, err := req.check(p)
		if err == nil {
			return passed, nil, nil
		}
		challenges = append(challenges, refused...)
		if first == nil && !errors.Is(err, ErrMissing) {
			first = err
		}
	}
	if first == nil {
		first = ErrMissing
	}
	return p, challenges, first
}

func (a anyOf) challenges() []string { return allOf(a).challenges() }

// principalKey is the context key of the caller.
type principalKey struct{}

// WithPrincipal returns ctx carrying p as the caller, as [Require] does with the one a verifier
// names.
func WithPrincipal(ctx context.Context, p any) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the caller ctx carries; ok is false when there is none, or one that is not
// a T.
func PrincipalFrom[T any](ctx context.Context) (p T, ok bool) {
	p, ok = ctx.Value(principalKey{}).(T)
	return p, ok
}

package auth

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// projectError is a StatusError of a project, as the design's `error` generates it.
type projectError struct {
	Code   string `json:"code"`
	status int
}

func (e projectError) Error() string   { return e.Code }
func (e projectError) HTTPStatus() int { return e.status }
func (e projectError) WriteResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Reason", e.Code)
}

// Each refusal answers its status and envelope, wrapped or not, unlogged and without its detail, and
// errors.Is tells them apart.
func TestRefusals(t *testing.T) {
	logs := observeLogs(t)
	all := []server.StatusError{ErrMissing, ErrInvalid, ErrExpired, ErrForbidden}
	for i, refusal := range all {
		status, body := http.StatusUnauthorized, unauthorized
		if refusal == ErrForbidden {
			status, body = http.StatusForbidden, forbidden
		}
		wrapped := fmt.Errorf("%w: key 42 is revoked", refusal)
		for _, err := range []error{refusal, wrapped} {
			want(t, get(t, []Requirement{Header("A", refuses(err))}, "A", "1"), status, body)
		}
		for k, other := range all {
			if errors.Is(wrapped, other) != (i == k) {
				t.Errorf("errors.Is(%v, %v) = %v", wrapped, other, i != k)
			}
		}
	}
	if n := logs.Len(); n != 0 {
		t.Errorf("an expected refusal was logged %d times", n)
	}
}

// A StatusError of the project reaches the client as it is, from a verifier and from a role
// function.
func TestAProjectErrorReachesTheClient(t *testing.T) {
	roles := Roles[role](func(*http.Request, []role) error { return projectError{"STORE_CLOSED", http.StatusPaymentRequired} })
	for name, tc := range map[string]struct {
		reqs   []Requirement
		status int
		code   string
	}{
		"verifier":      {[]Requirement{Header("A", refuses(projectError{"SUSPENDED", http.StatusLocked}))}, http.StatusLocked, "SUSPENDED"},
		"role function": {[]Requirement{Header("A", only("1", nil)), roles.Of(admin)}, http.StatusPaymentRequired, "STORE_CLOSED"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := get(t, tc.reqs, "A", "1")
			want(t, rec, tc.status, `{"code":"`+tc.code+`"}`)
			if got := rec.Header().Get("X-Reason"); got != tc.code {
				t.Errorf("X-Reason = %q", got)
			}
		})
	}
}

// Any other error is a 500 that is logged and keeps its text off the wire.
func TestAnUnknownErrorIsLogged(t *testing.T) {
	logs := observeLogs(t)
	want(t, get(t, []Requirement{Header("A", refuses(errors.New("dial tcp 10.0.0.5")))}, "A", "1"), http.StatusInternalServerError, internal)
	if n := logs.FilterMessage("unhandled service error").Len(); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
}

// A 401 carries the challenge of each scheme inside the requirement that failed, once, saying what
// is wrong with a bearer token that was refused.
func TestChallenges(t *testing.T) {
	const (
		plain   = `Bearer`
		invalid = `Bearer error="invalid_token"`
		expired = `Bearer error="invalid_token", error_description="the token expired"`
		basic   = `Basic realm="api", charset="UTF-8"`
	)
	good := Bearer(only("good", &user{ID: "u"}))
	bad := Bearer(only("other", nil))
	old := Bearer(refuses(fmt.Errorf("%w: last week", ErrExpired)))
	pass := Basic(func(*http.Request, string, string) (any, error) { return nil, ErrInvalid })
	key := Header("Key", only("1", nil))
	no := Roles[role](func(*http.Request, []role) error { return ErrForbidden })
	bearer := []string{"Authorization", "Bearer good"}
	cases := map[string]struct {
		reqs   []Requirement
		header []string
		status int
		want   []string
	}{
		"bearer, absent":                   {[]Requirement{good}, nil, 401, []string{plain}},
		"bearer, another scheme":           {[]Requirement{good}, []string{"Authorization", "Basic cGF5OnB3"}, 401, []string{plain}},
		"bearer, refused":                  {[]Requirement{bad}, bearer, 401, []string{invalid}},
		"bearer, expired":                  {[]Requirement{old}, bearer, 401, []string{expired}},
		"bearer, refused by the project":   {[]Requirement{Bearer(refuses(projectError{"GONE", 401}))}, bearer, 401, []string{invalid}},
		"basic, absent":                    {[]Requirement{pass}, nil, 401, []string{basic}},
		"basic, refused":                   {[]Requirement{pass}, []string{"Authorization", "Basic cGF5OnB3"}, 401, []string{basic}},
		"header":                           {[]Requirement{key}, nil, 401, nil},
		"query":                            {[]Requirement{Query("key", only("1", nil))}, nil, 401, nil},
		"cookie":                           {[]Requirement{Cookie("sid", only("1", nil))}, nil, 401, nil},
		"alternatives":                     {[]Requirement{Any(good, pass, key)}, nil, 401, []string{plain, basic}},
		"two bearers, once":                {[]Requirement{Any(bad, bad)}, bearer, 401, []string{invalid}},
		"nested":                           {[]Requirement{Any(All(key, pass), good)}, nil, 401, []string{basic, plain}},
		"nested, the bearer accepted":      {[]Requirement{Any(All(good, key), pass)}, bearer, 401, []string{plain, basic}},
		"nested, never reached":            {[]Requirement{All(key, Any(good, pass), no.Of(admin))}, nil, 401, []string{plain, basic}},
		"only the requirement that failed": {[]Requirement{good, key}, bearer, 401, nil},
		"a 403 of the roles":               {[]Requirement{good, no.Of(admin)}, bearer, 403, nil},
		"a 403 of a verifier":              {[]Requirement{Bearer(refuses(ErrForbidden))}, bearer, 403, nil},
		"accepted":                         {[]Requirement{good}, bearer, 200, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := get(t, tc.reqs, tc.header...)
			if got := rec.Header().Values("WWW-Authenticate"); rec.Code != tc.status || !slices.Equal(got, tc.want) {
				t.Errorf("got %d %q, want %d %q", rec.Code, got, tc.status, tc.want)
			}
		})
	}
}

// SetHandleFailure's handler gets the error, the caller and the challenges; nil restores the default.
func TestSetHandleFailure(t *testing.T) {
	SetHandleFailure(func(w http.ResponseWriter, r *http.Request, err error) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, err.Error()+", ")
		whoami(w, r)
	})
	t.Cleanup(func() { SetHandleFailure(nil) })

	bearer := Bearer(only("t", &user{ID: "u"}))
	no := Roles[role](func(*http.Request, []role) error { return errors.New("not today") })
	for name, reqs := range map[string][]Requirement{
		"in a row": {bearer, no.Of(admin)},
		"nested":   {All(bearer, no.Of(admin))},
	} {
		t.Run(name, func(t *testing.T) {
			want(t, get(t, reqs, "Authorization", "Bearer t"), http.StatusTeapot, "not today, u")
		})
	}
	rec := get(t, []Requirement{bearer})
	want(t, rec, http.StatusTeapot, ErrMissing.Error()+", nobody")
	if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
		t.Errorf("WWW-Authenticate = %q", got)
	}

	SetHandleFailure(nil)
	want(t, get(t, []Requirement{bearer}), http.StatusUnauthorized, unauthorized)
}

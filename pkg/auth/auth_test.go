package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// Every requirement must pass, in the order given; the caller is the first one named, and only an
// alternative that passed names it.
func TestRequire(t *testing.T) {
	a := Header("A", only("1", &user{ID: "a"}))
	b := Header("B", only("1", &user{ID: "b"}))
	c := Header("C", only("1", &user{ID: "c"}))
	silent := Header("Silent", StaticKey("1"))
	var none *user
	nilUser := Header("Nil", only("1", none))
	cases := map[string]struct {
		reqs   []Requirement
		header []string
		status int
		body   string
	}{
		"no requirement":                      {nil, nil, 200, "nobody"},
		"one, accepted":                       {[]Requirement{a}, []string{"A", "1"}, 200, "a"},
		"one, refused":                        {[]Requirement{a}, []string{"A", "2"}, 401, unauthorized},
		"one, absent":                         {[]Requirement{a}, nil, 401, unauthorized},
		"two callers, the first is it":        {[]Requirement{a, b}, []string{"A", "1", "B", "1"}, 200, "a"},
		"two, the second absent":              {[]Requirement{a, b}, []string{"A", "1"}, 401, unauthorized},
		"two, the first absent":               {[]Requirement{a, b}, []string{"B", "1"}, 401, unauthorized},
		"no caller, then a caller":            {[]Requirement{silent, a}, []string{"Silent", "1", "A", "1"}, 200, "a"},
		"a caller, then no caller":            {[]Requirement{a, silent}, []string{"Silent", "1", "A", "1"}, 200, "a"},
		"no caller at all":                    {[]Requirement{silent}, []string{"Silent", "1"}, 200, "nobody"},
		"a nil pointer is no caller":          {[]Requirement{nilUser, a}, []string{"Nil", "1", "A", "1"}, 200, "a"},
		"All, both":                           {[]Requirement{All(a, b)}, []string{"A", "1", "B", "1"}, 200, "a"},
		"All, the caller goes on":             {[]Requirement{All(silent, b), a}, []string{"Silent", "1", "A", "1", "B", "1"}, 200, "b"},
		"All of none":                         {[]Requirement{All()}, nil, 200, "nobody"},
		"Any, the first":                      {[]Requirement{Any(a, b)}, []string{"A", "1"}, 200, "a"},
		"Any, the second":                     {[]Requirement{Any(a, b)}, []string{"B", "1"}, 200, "b"},
		"Any, the first refuses":              {[]Requirement{Any(a, b)}, []string{"A", "2", "B", "1"}, 200, "b"},
		"Any, both accept":                    {[]Requirement{Any(a, b)}, []string{"A", "1", "B", "1"}, 200, "a"},
		"Any, both absent":                    {[]Requirement{Any(a, b)}, nil, 401, unauthorized},
		"Any of none":                         {[]Requirement{Any()}, []string{"A", "1"}, 401, unauthorized},
		"Any after a caller":                  {[]Requirement{c, Any(a, b)}, []string{"C", "1", "B", "1"}, 200, "c"},
		"(a and b) or c, by a and b":          {[]Requirement{Any(All(a, b), c)}, []string{"A", "1", "B", "1"}, 200, "a"},
		"(a and b) or c, by c":                {[]Requirement{Any(All(a, b), c)}, []string{"C", "1"}, 200, "c"},
		"(a and b) or c, a alone":             {[]Requirement{Any(All(a, b), c)}, []string{"A", "1"}, 401, unauthorized},
		"(a and b) or c, a and c: c's caller": {[]Requirement{Any(All(a, b), c)}, []string{"A", "1", "C", "1"}, 200, "c"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			want(t, get(t, tc.reqs, tc.header...), tc.status, tc.body)
		})
	}
}

// Two bearer schemes read one header, so a token the first refuses is offered to the second.
func TestAnyOffersARefusedTokenToTheNextScheme(t *testing.T) {
	reqs := []Requirement{Any(Bearer(only("user", &user{ID: "u"})), Bearer(only("service", &user{ID: "s"})))}
	want(t, get(t, reqs, "Authorization", "Bearer service"), http.StatusOK, "s")
	want(t, get(t, reqs, "Authorization", "Bearer other"), http.StatusUnauthorized, unauthorized)
}

// When no alternative passes, the error is the first that is not ErrMissing, else ErrMissing.
func TestAnyError(t *testing.T) {
	var got error
	SetHandleFailure(func(_ http.ResponseWriter, _ *http.Request, err error) { got = err })
	t.Cleanup(func() { SetHandleFailure(nil) })
	down := errors.New("the key store is down")
	absent, expired, broken := Header("Absent", only("1", nil)), Header("A", refuses(ErrExpired)), Header("A", refuses(down))
	for name, tc := range map[string]struct {
		req  Requirement
		want error
	}{
		"absent, then expired":       {Any(absent, expired), ErrExpired},
		"expired, then broken":       {Any(expired, broken), ErrExpired},
		"broken, then expired":       {Any(broken, expired), down},
		"absent twice":               {Any(absent, absent), ErrMissing},
		"a verifier says it is none": {Any(Header("A", refuses(ErrMissing)), expired), ErrExpired},
		"nested, all absent":         {Any(All(absent, expired), absent), ErrMissing},
	} {
		got = nil
		get(t, []Requirement{tc.req}, "A", "1")
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

// A verifier and a role function read the caller an earlier requirement named.
func TestLaterRequirementsReadTheCaller(t *testing.T) {
	var seen []string
	see := func(r *http.Request) {
		u, _ := PrincipalFrom[*user](r.Context())
		if u == nil {
			u = &user{ID: "nobody"}
		}
		seen = append(seen, u.ID)
	}
	first := Header("A", func(r *http.Request, _ string) (any, error) { see(r); return &user{ID: "a"}, nil })
	second := Header("B", func(r *http.Request, _ string) (any, error) { see(r); return nil, nil })
	roles := Roles[role](func(r *http.Request, _ []role) error { see(r); return nil })
	want(t, get(t, []Requirement{first, second, roles.Of(admin)}, "A", "1", "B", "1"), http.StatusOK, "a")
	if !slices.Equal(seen, []string{"nobody", "a", "a"}) {
		t.Errorf("the requirements saw %v", seen)
	}
}

// A route's own Require names its caller over one already on the context.
func TestRequireNamesItsOwnCaller(t *testing.T) {
	h := Require(Header("A", only("1", &user{ID: "a"})))(http.HandlerFunc(whoami))
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r = r.WithContext(WithPrincipal(r.Context(), &user{ID: "guest"}))
	r.Header.Set("A", "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	want(t, rec, http.StatusOK, "a")
}

// PrincipalFrom finds a caller of the type asked for, and no other.
func TestPrincipalFrom(t *testing.T) {
	ctx := WithPrincipal(context.Background(), &user{ID: "a"})
	if u, ok := PrincipalFrom[*user](ctx); !ok || u.ID != "a" {
		t.Errorf("got %v %v", u, ok)
	}
	if u, ok := PrincipalFrom[user](ctx); ok {
		t.Errorf("a *user was found as a user: %v", u)
	}
	if u, ok := PrincipalFrom[*user](context.Background()); ok || u != nil {
		t.Errorf("a caller out of nowhere: %v", u)
	}
	if _, ok := PrincipalFrom[any](WithPrincipal(ctx, nil)); ok {
		t.Error("a nil caller was found")
	}
}

// The calls generated code makes: a scheme, a scheme and roles, two schemes, and alternatives.
func TestGeneratedRoutes(t *testing.T) {
	var security struct {
		Bearer     Verifier
		OpsToken   Verifier
		PartnerKey Verifier
		Provider   BasicVerifier
		Roles      Roles[role]
	}
	j := newJWT(t, JWTConfig{Secret: secret32, Issuer: "shop"})
	security.Bearer = JWTVerifier(j, func(_ *http.Request, c *Claims) (*user, error) {
		as, _ := c.Extra["role"].(string)
		return &user{ID: c.Subject, Role: role(as)}, nil
	})
	security.OpsToken = StaticKey("ops")
	partners := map[string]string{HashKey("p1"): "partner"}
	security.PartnerKey = func(_ *http.Request, key string) (any, error) {
		partner, ok := partners[HashKey(key)]
		if !ok {
			return nil, ErrInvalid
		}
		return &user{ID: partner, Role: seller}, nil
	}
	security.Provider = func(_ *http.Request, u, p string) (any, error) {
		if !Equal(u, "pay") || !Equal(p, "pw") {
			return nil, ErrInvalid
		}
		return &user{ID: "provider"}, nil
	}
	security.Roles = RoleCheck(func(_ *http.Request, p *user, roles []role) error {
		if slices.Contains(roles, p.Role) {
			return nil
		}
		return ErrForbidden
	})

	s := server.New(nil)
	bearer := Bearer(security.Bearer)
	opsToken := Header("X-Ops-Token", security.OpsToken)
	partnerKey := Header("X-Partner-Key", security.PartnerKey)
	provider := Basic(security.Provider)
	roles := security.Roles
	h := http.HandlerFunc(whoami)
	s.Handle("GET /mine", h, Require(bearer))
	s.Handle("GET /all", h, Require(bearer, roles.Of(admin)))
	s.Handle("DELETE /{id}", h, Require(bearer, opsToken, roles.Of(admin)))
	s.Handle("POST /orders", h, Require(Any(bearer, partnerKey), roles.Of(admin, seller)))
	s.Handle("POST /import", h, Require(Any(All(bearer, opsToken), partnerKey), roles.Of(admin, seller)))
	s.Handle("POST /payment", h, Require(provider))

	token := func(id string, r role) string {
		signed, _, err := j.Sign(Claims{Subject: id, Extra: map[string]any{"role": r}})
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + signed
	}
	root, shop := token("root", admin), token("shop", seller)
	for _, tc := range []struct {
		method, path string
		header       []string
		status       int
		body         string
	}{
		{"GET", "/mine", nil, 401, unauthorized},
		{"GET", "/mine", []string{"Authorization", shop}, 200, "shop"},
		{"GET", "/all", []string{"Authorization", shop}, 403, forbidden},
		{"GET", "/all", []string{"Authorization", root}, 200, "root"},
		{"DELETE", "/7", []string{"Authorization", root}, 401, unauthorized},
		{"DELETE", "/7", []string{"Authorization", root, "X-Ops-Token", "ops"}, 200, "root"},
		{"DELETE", "/7", []string{"Authorization", shop, "X-Ops-Token", "ops"}, 403, forbidden},
		{"POST", "/orders", []string{"X-Partner-Key", "p1"}, 200, "partner"},
		{"POST", "/orders", []string{"X-Partner-Key", "p2"}, 401, unauthorized},
		{"POST", "/import", []string{"Authorization", shop}, 401, unauthorized},
		{"POST", "/import", []string{"Authorization", shop, "X-Partner-Key", "p1"}, 200, "partner"},
		{"POST", "/import", []string{"Authorization", shop, "X-Ops-Token", "ops"}, 200, "shop"},
		{"POST", "/payment", []string{"Authorization", "Basic cGF5OnB3"}, 200, "provider"},
		{"POST", "/payment", []string{"Authorization", "Basic cGF5Ong="}, 401, unauthorized},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		for i := 0; i < len(tc.header); i += 2 {
			r.Header.Set(tc.header[i], tc.header[i+1])
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, r)
		t.Run(tc.method+" "+tc.path, func(t *testing.T) { want(t, rec, tc.status, tc.body) })
	}
}

package auth

import (
	"net/http"
	"testing"
)

// Each scheme reads its credential where it rides; a request without it is refused and its verifier
// is not asked.
func TestSchemesReadTheirCredential(t *testing.T) {
	var got string
	var asked bool
	v := func(_ *http.Request, credential string) (any, error) {
		got, asked = credential, true
		return nil, nil
	}
	basic := Basic(func(_ *http.Request, username, password string) (any, error) {
		got, asked = username+"|"+password, true
		return nil, nil
	})
	const absent = "\x00"
	cases := map[string]struct {
		scheme Scheme
		header []string
		want   string
	}{
		"bearer":                       {Bearer(v), []string{"Authorization", "Bearer t1"}, "t1"},
		"bearer in any case":           {Bearer(v), []string{"Authorization", "bEARER t1"}, "t1"},
		"bearer after spaces":          {Bearer(v), []string{"Authorization", "Bearer   t1"}, "t1"},
		"bearer without a token":       {Bearer(v), []string{"Authorization", "Bearer"}, absent},
		"bearer with a blank token":    {Bearer(v), []string{"Authorization", "Bearer  "}, absent},
		"bearer, no header":            {Bearer(v), nil, absent},
		"bearer, a Basic header":       {Bearer(v), []string{"Authorization", "Basic cGF5OnB3"}, absent},
		"bearer, a longer scheme name": {Bearer(v), []string{"Authorization", "BearerX t1"}, absent},
		"basic":                        {basic, []string{"Authorization", "Basic cGF5OnB3"}, "pay|pw"},
		"basic, a Bearer header":       {basic, []string{"Authorization", "Bearer t1"}, absent},
		"basic, not base64":            {basic, []string{"Authorization", "Basic !"}, absent},
		"header":                       {Header("x-key", v), []string{"X-Key", "k1"}, "k1"},
		"header, empty":                {Header("X-Key", v), []string{"X-Key", ""}, absent},
		"query":                        {Query("key", v), nil, "q1"},
		"query, another name":          {Query("other", v), nil, absent},
		"cookie":                       {Cookie("sid", v), []string{"Cookie", "a=1; sid=s1"}, "s1"},
		"cookie, empty":                {Cookie("sid", v), []string{"Cookie", "sid="}, absent},
		"cookie, another name":         {Cookie("sid", v), []string{"Cookie", "a=1"}, absent},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, asked = "", false
			rec := get(t, []Requirement{tc.scheme}, tc.header...)
			if tc.want == absent {
				want(t, rec, http.StatusUnauthorized, unauthorized)
				if asked {
					t.Errorf("the verifier was asked about %q", got)
				}
				return
			}
			want(t, rec, http.StatusOK, "nobody")
			if got != tc.want {
				t.Errorf("credential = %q, want %q", got, tc.want)
			}
		})
	}
}

// A route whose guard has a part missing registers, refuses every request with a 500, credential or
// none, and logs why.
func TestABrokenGuardRefusesEveryRequest(t *testing.T) {
	var noRoles Roles[role]
	j := newJWT(t, JWTConfig{Secret: secret32})
	fn := func(*http.Request, *Claims) (*user, error) { return &user{ID: "u"}, nil }
	cases := map[string]Requirement{
		"Bearer(nil)":           Bearer(nil),
		"Basic(nil)":            Basic(nil),
		"Header(nil)":           Header("A", nil),
		"Query(nil)":            Query("key", nil),
		"Cookie(nil)":           Cookie("sid", nil),
		"the zero Scheme":       Scheme{},
		"a nil Roles":           noRoles.Of(admin),
		"RoleCheck(nil)":        RoleCheck[*user, role](nil).Of(admin),
		"JWTVerifier(nil, fn)":  Bearer(JWTVerifier(nil, fn)),
		"JWTVerifier(jwt, nil)": Bearer(JWTVerifier[*user](j, nil)),
		"in an Any":             Any(Bearer(nil), Header("Absent", only("1", nil))),
		"in an All":             All(Bearer(nil)),
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			logs := observeLogs(t)
			rec := get(t, []Requirement{req}, "Authorization", "Bearer t", "A", "1", "Cookie", "sid=1")
			want(t, rec, http.StatusInternalServerError, internal)
			if c := rec.Header().Values("WWW-Authenticate"); c != nil {
				t.Errorf("a 500 carries the challenges %q", c)
			}
			if n := logs.FilterMessage("unhandled service error").Len(); n != 1 {
				t.Errorf("logged %d times, want once", n)
			}
		})
	}
	observeLogs(t)
	want(t, get(t, []Requirement{Bearer(nil)}), http.StatusInternalServerError, internal)
}

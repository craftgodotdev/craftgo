package auth

import (
	"net/http"
	"testing"
)

// Several @security at one place are ways in, tried in the order written; the caller is that of the
// one that passes, and a refused request is asked for every one that reads the Authorization header.
func TestAlternatives(t *testing.T) {
	f := boot(t)
	jwt, bad := f.token(t), bearer("guess")
	badFeedKey := query("key", "guess")
	for _, c := range []struct {
		name, path string
		creds      []credential
		caller     string
		challenges []string
	}{
		{"the first of two", "either", []credential{jwt}, "jwt:ann", nil},
		{"the second of two", "either", []credential{apiKey}, "apiKey:ann", nil},
		{"both", "either", []credential{jwt, apiKey}, "jwt:ann", nil},
		{"the second beside a wrong first", "either", []credential{bad, apiKey}, "apiKey:ann", nil},
		{"the first beside a wrong second", "either", []credential{jwt, badAPIKey}, "jwt:ann", nil},
		{"none of two", "either", nil, "", []string{askBearer}},
		{"two wrong", "either", []credential{bad, badAPIKey}, "", []string{badBearer}},
		{"a wrong second alone", "either", []credential{badAPIKey}, "", []string{askBearer}},

		{"a pair", "pair-or-one", []credential{apiKey, feedKey}, "apiKey:ann", nil},
		{"the one beside a pair", "pair-or-one", []credential{password}, "basic:ann", nil},
		{"half a pair", "pair-or-one", []credential{apiKey}, "", []string{askBasic}},
		{"the other half", "pair-or-one", []credential{feedKey}, "", []string{askBasic}},
		{"half a pair and the one", "pair-or-one", []credential{apiKey, password}, "basic:ann", nil},
		{"half a pair wrong and the one", "pair-or-one", []credential{apiKey, badFeedKey, password}, "basic:ann", nil},

		{"two bearers, a token of the first", "two-bearers", []credential{jwt}, "jwt:ann", nil},
		{"two bearers, a token of the second", "two-bearers", []credential{bearer("opaque-token")}, "opaque:ann", nil},
		{"two bearers, no token", "two-bearers", nil, "", []string{askBearer}},
		{"two bearers, a token of neither", "two-bearers", []credential{bad}, "", []string{badBearer}},
		{"two bearers, an expired token", "two-bearers", []credential{f.expired(t)}, "", []string{staleBearer, badBearer}},

		{"bearer or basic, a token", "bearer-or-basic", []credential{jwt}, "jwt:ann", nil},
		{"bearer or basic, a password", "bearer-or-basic", []credential{password}, "basic:ann", nil},
		{"bearer or basic, nothing", "bearer-or-basic", nil, "", []string{askBearer, askBasic}},
		{"bearer or basic, a wrong token", "bearer-or-basic", []credential{bad}, "", []string{badBearer, askBasic}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := f.get(t, "/alternatives/"+c.path, c.creds...)
			if c.caller != "" {
				wantCaller(t, a, c.caller)
			} else {
				wantRefusal(t, a, http.StatusUnauthorized, unauthorized, c.challenges...)
			}
		})
	}
}

// Alternatives at two places: any one of the service's and any one of the method's.
func TestAlternativesAtTwoPlaces(t *testing.T) {
	f := boot(t)
	outer := map[string]credential{"jwt": f.token(t), "apiKey": apiKey}
	inner := map[string]credential{"feed_key": feedKey, "session": session}
	const path = "/both-places/either-of-each"
	for via, o := range outer {
		for name, i := range inner {
			if a, want := f.get(t, path, o, i), `{"id":"ann","via":"`+via+`"}`; a.status != http.StatusOK || a.body != want {
				t.Errorf("%s and %s: %d %s, want 200 %s", via, name, a.status, a.body, want)
			}
		}
		wantRefusal(t, f.get(t, path, o), http.StatusUnauthorized, unauthorized)
	}
	wantRefusal(t, f.get(t, path, outer["jwt"], outer["apiKey"]), http.StatusUnauthorized, unauthorized)
	wantRefusal(t, f.get(t, path, feedKey, session), http.StatusUnauthorized, unauthorized, askBearer)
}

// A method may ask again for one of the schemes its service gives as alternatives, though the two
// read one header: a token of that one passes both places, and a token of the other the service's
// alone.
func TestAMethodNarrowsTheAlternativesOfItsService(t *testing.T) {
	f := boot(t)
	const path = "/narrowing/narrowed"
	wantCaller(t, f.get(t, path, bearer("opaque-token")), "opaque:ann")
	wantRefusal(t, f.get(t, path, f.token(t)), http.StatusUnauthorized, unauthorized, badBearer)
	wantRefusal(t, f.get(t, path), http.StatusUnauthorized, unauthorized, askBearer)
}

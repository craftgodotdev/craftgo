package auth

import (
	"net/http"
	"testing"
)

// A request must pass every place that guards the method, the service first, then the extend block,
// then the method; the outermost place's scheme names the caller.
func TestEveryPlaceMustPass(t *testing.T) {
	f := boot(t)
	jwt := f.token(t)
	for _, c := range []struct {
		name, path string
		creds      []credential
		caller     string   // "" for a refusal
		challenges []string // of a refusal
		checks     []string
	}{
		{"the service alone", "service", []credential{jwt}, "jwt:ann", nil, []string{"jwt"}},
		{"nothing for the service", "service", []credential{apiKey}, "", []string{askBearer}, nil},

		{"the service and the method", "service-method", []credential{jwt, apiKey}, "jwt:ann", nil, []string{"jwt", "apiKey"}},
		{"nothing for the method", "service-method", []credential{jwt}, "", nil, []string{"jwt"}},
		{"a wrong key for the method", "service-method", []credential{jwt, badAPIKey}, "", nil, []string{"jwt", "apiKey"}},
		{"the method alone", "service-method", []credential{apiKey}, "", []string{askBearer}, nil},

		{"the scheme of the service again", "repeated", []credential{jwt}, "jwt:ann", nil, []string{"jwt"}},

		{"the service and the block", "block", []credential{jwt, apiKey}, "jwt:ann", nil, []string{"jwt", "apiKey"}},
		{"nothing for the block", "block", []credential{jwt}, "", nil, []string{"jwt"}},

		{"three places", "block-method", []credential{jwt, apiKey, feedKey}, "jwt:ann", nil, []string{"jwt", "apiKey", "feed_key"}},
		{"three places, nothing for the service", "block-method", []credential{apiKey, feedKey}, "", []string{askBearer}, nil},
		{"three places, nothing for the block", "block-method", []credential{jwt, feedKey}, "", nil, []string{"jwt"}},
		{"three places, nothing for the method", "block-method", []credential{jwt, apiKey}, "", nil, []string{"jwt", "apiKey"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.log.Take()
			a := f.get(t, "/places/"+c.path, c.creds...)
			if c.caller != "" {
				wantCaller(t, a, c.caller)
			} else {
				wantRefusal(t, a, http.StatusUnauthorized, unauthorized, c.challenges...)
			}
			f.wantChecks(t, c.checks...)
		})
	}
}

// @ignoreSecurity drops what the outer places ask for: a method with no @security of its own is
// public, one with an @security, or in a block with one, needs that alone.
func TestIgnoreSecurityDropsTheOuterPlaces(t *testing.T) {
	f := boot(t)
	jwt := f.token(t)
	for _, path := range []string{"public", "block-public", "own-block-public"} {
		wantCaller(t, f.get(t, "/places/"+path), "none:")
		// Nor is a credential checked, even a wrong one.
		wantCaller(t, f.get(t, "/places/"+path, bearer("guess"), badAPIKey), "none:")
	}
	f.wantChecks(t)

	for _, path := range []string{"replaced", "own-block"} {
		wantCaller(t, f.get(t, "/places/"+path, password), "basic:ann")
		wantRefusal(t, f.get(t, "/places/"+path, jwt), http.StatusUnauthorized, unauthorized, askBasic)
	}

	wantCaller(t, f.get(t, "/places/own-block-method", password, apiKey), "basic:ann")
	wantRefusal(t, f.get(t, "/places/own-block-method", password), http.StatusUnauthorized, unauthorized)
	wantRefusal(t, f.get(t, "/places/own-block-method", apiKey), http.StatusUnauthorized, unauthorized, askBasic)
}

package auth

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/craftgodotdev/craftgo/pkg/auth"
)

// Each kind of scheme reads its credential where the manifest says, names the caller to the
// middleware and to the handler, and refuses a request without one or with a wrong one.
func TestEachSchemeGuardsItsRoute(t *testing.T) {
	f := boot(t)
	bad := bearer("guess")
	for _, c := range []struct {
		path          string
		right         credential
		caller        string
		wrong         credential
		ask, wrong401 []string
	}{
		{"jwt", f.token(t), "jwt:ann", bad, []string{askBearer}, []string{badBearer}},
		{"opaque", bearer("opaque-token"), "opaque:ann", bad, []string{askBearer}, []string{badBearer}},
		{"github", bearer("github-token"), "github:ann", bad, []string{askBearer}, []string{badBearer}},
		{"sso", f.sso.token(t, nil), "sso:ann", bad, []string{askBearer}, []string{badBearer}},
		{"basic", password, "basic:ann", basic("ann", "guess"), []string{askBasic}, []string{askBasic}},
		{"header", apiKey, "apiKey:ann", badAPIKey, nil, nil},
		{"query", feedKey, "feed_key:ann", query("key", "guess"), nil, nil},
		{"cookie", session, "session:ann", cookie("sid", "guess"), nil, nil},
		{"static", header("X-Ops-Token", opsToken), "none:", header("X-Ops-Token", "guess"), nil, nil},
		{"hidden", f.token(t), "jwt:ann", bad, []string{askBearer}, []string{badBearer}},
	} {
		t.Run(c.path, func(t *testing.T) {
			path := "/schemes/" + c.path
			wantCaller(t, f.get(t, path, c.right), c.caller)
			wantRefusal(t, f.get(t, path), http.StatusUnauthorized, unauthorized, c.ask...)
			wantRefusal(t, f.get(t, path, c.wrong), http.StatusUnauthorized, unauthorized, c.wrong401...)
		})
	}
}

// A route without an @security has no guard, and its context no caller, whatever the request
// carries.
func TestAnOpenRouteHasNoCaller(t *testing.T) {
	f := boot(t)
	wantCaller(t, f.get(t, "/schemes/open"), "none:")
	wantCaller(t, f.get(t, "/schemes/open", f.token(t)), "none:")
	f.wantChecks(t)
}

// A token that expired, one of another key and one of another issuer are refused, and only the first
// is said to have expired.
func TestATokenThatDoesNotHold(t *testing.T) {
	f := boot(t)
	foreign := func(cfg auth.JWTConfig) credential {
		jwt, err := auth.NewJWT(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return (&fixture{jwt: jwt}).token(t)
	}
	const secret, other = "ssssssssssssssssssssssssssssssss", "oooooooooooooooooooooooooooooooo"
	wantRefusal(t, f.get(t, "/schemes/jwt", f.expired(t)), http.StatusUnauthorized, unauthorized, staleBearer)
	for name, c := range map[string]credential{
		"another key":    foreign(auth.JWTConfig{Secret: other, Issuer: "e2e"}),
		"another issuer": foreign(auth.JWTConfig{Secret: secret, Issuer: "elsewhere"}),
		"no issuer":      foreign(auth.JWTConfig{Secret: secret}),
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, f.get(t, "/schemes/jwt", c), http.StatusUnauthorized, unauthorized, badBearer)
		})
	}
	wantCaller(t, f.get(t, "/schemes/jwt", foreign(auth.JWTConfig{Secret: secret, Issuer: "e2e", TTL: time.Minute})), "jwt:ann")
}

// An Authorization header of another scheme, and an empty key, are no credential.
func TestACredentialOfAnotherSchemeIsNone(t *testing.T) {
	f := boot(t)
	wantRefusal(t, f.get(t, "/schemes/jwt", password), http.StatusUnauthorized, unauthorized, askBearer)
	wantRefusal(t, f.get(t, "/schemes/basic", f.token(t)), http.StatusUnauthorized, unauthorized, askBasic)
	wantRefusal(t, f.get(t, "/schemes/header", header("X-Api-Key", "")), http.StatusUnauthorized, unauthorized)
	wantRefusal(t, f.get(t, "/schemes/query", query("key", "")), http.StatusUnauthorized, unauthorized)
	f.wantChecks(t)
}

// The schemes of one @security are all required, in the order written, and the first that names a
// caller names the request's.
func TestTheSchemesOfOneSecurityAreAllRequired(t *testing.T) {
	f := boot(t)
	ops := header("X-Ops-Token", opsToken)

	wantCaller(t, f.get(t, "/schemes/pair", f.token(t), apiKey), "apiKey:ann")
	f.wantChecks(t, "apiKey", "jwt")
	wantRefusal(t, f.get(t, "/schemes/pair", f.token(t)), http.StatusUnauthorized, unauthorized)
	wantRefusal(t, f.get(t, "/schemes/pair", apiKey), http.StatusUnauthorized, unauthorized, askBearer)

	// ops, the first of the two, names no caller.
	wantCaller(t, f.get(t, "/schemes/static-pair", f.token(t), ops), "jwt:ann")
	wantRefusal(t, f.get(t, "/schemes/static-pair", f.token(t)), http.StatusUnauthorized, unauthorized)
	wantRefusal(t, f.get(t, "/schemes/static-pair", ops), http.StatusUnauthorized, unauthorized, askBearer)
}

// A HEAD request, which a GET route answers too, meets the same guard.
func TestTheGuardOfAHeadRequest(t *testing.T) {
	f := boot(t)
	if a := f.do(t, http.MethodHead, "/schemes/jwt", ""); a.status != http.StatusUnauthorized || a.header.Get("WWW-Authenticate") != askBearer {
		t.Errorf("without a credential HEAD answered %d, WWW-Authenticate %q", a.status, a.header.Get("WWW-Authenticate"))
	}
	if a := f.do(t, http.MethodHead, "/schemes/jwt", "", f.token(t)); a.status != http.StatusOK {
		t.Errorf("with a token HEAD answered %d, want 200", a.status)
	}
}

// Requests served at once each keep their own caller.
func TestCallersDoNotMix(t *testing.T) {
	f := boot(t)
	for i := range 32 {
		id := fmt.Sprintf("user-%d", i)
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			wantCaller(t, f.get(t, "/schemes/jwt", f.sign(t, auth.Claims{Subject: id})), "jwt:"+id)
		})
	}
}

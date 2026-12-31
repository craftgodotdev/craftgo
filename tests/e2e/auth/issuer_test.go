package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	discoveryPath = "/.well-known/openid-configuration"
	ssoAudience   = "e2e-api"
	ssoKeyID      = "k1"
)

// issuer is the OpenID Connect provider of the sso scheme: a server with a discovery document and a
// key set of one key.
type issuer struct {
	url string
	key ed25519.PrivateKey
}

// newEd25519 returns a key and its public half.
func newEd25519(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	public, private := newEd25519(t)
	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	serve := func(path string, doc any) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(doc); err != nil {
				t.Errorf("serve %s: %v", path, err)
			}
		})
	}
	serve(discoveryPath, map[string]string{"issuer": ts.URL, "jwks_uri": ts.URL + "/keys"})
	serve("/keys", map[string]any{"keys": []map[string]string{{
		"kty": "OKP", "crv": "Ed25519", "x": base64.RawURLEncoding.EncodeToString(public), "kid": ssoKeyID,
	}}})
	return &issuer{url: ts.URL, key: private}
}

// token signs a token of Ann for this API, with claims in place of its own.
func (i *issuer) token(t *testing.T, claims jwt.MapClaims) credential {
	t.Helper()
	return i.sign(t, jwt.SigningMethodEdDSA, i.key, ssoKeyID, claims)
}

// sign is [issuer.token] with the key of another, under the name kid.
func (i *issuer) sign(t *testing.T, method jwt.SigningMethod, key any, kid string, claims jwt.MapClaims) credential {
	t.Helper()
	all := jwt.MapClaims{"iss": i.url, "aud": ssoAudience, "sub": "ann", "exp": time.Now().Add(time.Minute).Unix()}
	maps.Copy(all, claims)
	unsigned := jwt.NewWithClaims(method, all)
	unsigned.Header["kid"] = kid
	token, err := unsigned.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return bearer(token)
}

// The sso scheme takes what its issuer signs for this API, and names the caller from it.
func TestATokenOfTheIssuer(t *testing.T) {
	f := boot(t)
	wantCaller(t, f.get(t, "/schemes/sso", f.sso.token(t, nil)), "sso:ann")
	wantCaller(t, f.get(t, "/schemes/sso", f.sso.token(t, jwt.MapClaims{"sub": "bob", "aud": []string{"other-api", ssoAudience}})), "sso:bob")
	f.wantChecks(t, "sso", "sso")
}

// A token the issuer signed for another use, and one it did not sign, are refused before the check of
// the project gets the claims.
func TestATokenTheIssuerDoesNotVouchFor(t *testing.T) {
	f := boot(t)
	_, another := newEd25519(t)
	for name, c := range map[string]credential{
		"another issuer":            f.sso.token(t, jwt.MapClaims{"iss": "https://elsewhere.example.com"}),
		"another audience":          f.sso.token(t, jwt.MapClaims{"aud": "other-api"}),
		"an unknown kid":            f.sso.sign(t, jwt.SigningMethodEdDSA, f.sso.key, "k2", nil),
		"another key of the kid":    f.sso.sign(t, jwt.SigningMethodEdDSA, another, ssoKeyID, nil),
		"HS256 with the public key": f.sso.sign(t, jwt.SigningMethodHS256, []byte(f.sso.key.Public().(ed25519.PublicKey)), ssoKeyID, nil),
		"a token of this server":    f.token(t),
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, f.get(t, "/schemes/sso", c), http.StatusUnauthorized, unauthorized, badBearer)
		})
	}
	expired := f.sso.token(t, jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()})
	wantRefusal(t, f.get(t, "/schemes/sso", expired), http.StatusUnauthorized, unauthorized, staleBearer)
	f.wantChecks(t)

	// Nor does the jwt scheme, which has a key of its own, take the issuer's.
	wantRefusal(t, f.get(t, "/schemes/jwt", f.sso.token(t, nil)), http.StatusUnauthorized, unauthorized, badBearer)
}

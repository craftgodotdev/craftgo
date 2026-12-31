package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/zap/zapcore"
)

// keysPath is where an [issuer] has its key set.
const keysPath = "/keys"

// issuer is a server that publishes a key set and the discovery document of it.
type issuer struct {
	url     string
	fetches atomic.Int32 // of the key set
	handler atomic.Pointer[http.HandlerFunc]
}

// newIssuer returns an issuer of keys that runs until the test ends.
func newIssuer(t *testing.T, keys ...map[string]any) *issuer {
	t.Helper()
	i := &issuer{}
	i.publish(t, keys...)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+keysPath, func(w http.ResponseWriter, r *http.Request) {
		i.fetches.Add(1)
		(*i.handler.Load())(w, r)
	})
	mux.HandleFunc("GET "+discoveryPath, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": i.url, "jwks_uri": i.url + keysPath})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	i.url = srv.URL
	return i
}

// publish makes keys the key set of i.
func (i *issuer) publish(t *testing.T, keys ...map[string]any) {
	t.Helper()
	i.answer(http.StatusOK, string(must[[]byte](t)(json.Marshal(map[string]any{"keys": keys}))))
}

// answer makes i answer status and body for its key set.
func (i *issuer) answer(status int, body string) {
	h := answers(status, body)
	i.handler.Store(&h)
}

// answers returns the handler that writes status and body.
func answers(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// serve returns the URL of a server that answers every request with h, until the test ends.
func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// jwkOf returns the public half of key as a JWK, with the members of change set, or left out when nil.
func jwkOf(t *testing.T, key crypto.Signer, change map[string]any) map[string]any {
	t.Helper()
	text := base64.RawURLEncoding.EncodeToString
	var out map[string]any
	switch k := key.Public().(type) {
	case *rsa.PublicKey:
		out = map[string]any{"kty": "RSA", "n": text(k.N.Bytes()), "e": text(big.NewInt(int64(k.E)).Bytes())}
	case *ecdsa.PublicKey:
		point := must[[]byte](t)(k.Bytes())[1:]
		out = map[string]any{"kty": "EC", "crv": k.Curve.Params().Name, "x": text(point[:len(point)/2]), "y": text(point[len(point)/2:])}
	case ed25519.PublicKey:
		out = map[string]any{"kty": "OKP", "crv": "Ed25519", "x": text(k)}
	default:
		t.Fatalf("no JWK of a %T", k)
	}
	maps.Copy(out, change)
	maps.DeleteFunc(out, func(_ string, v any) bool { return v == nil })
	return out
}

// kid is the change of [jwkOf] that names a key.
func kid(id string) map[string]any { return map[string]any{"kid": id} }

// newRemote is [newJWT] for the keys of an issuer, fetched at start.
func newRemote(t *testing.T, cfg JWTConfig) *JWT {
	t.Helper()
	j := newJWT(t, cfg)
	j.remote.tried = start
	j.remote.set.Store(&keySet{keys: j.remote.set.Load().keys, fetchedAt: start})
	return j
}

// setClock moves the clock of j to d past start.
func setClock(j *JWT, d time.Duration) { j.now = func() time.Time { return start.Add(d) } }

// signAs is [sign] for a token of u1 with the kid id, none when it is nil, that expires a day after
// start.
func signAs(t *testing.T, method jwt.SigningMethod, key, id any, change jwt.MapClaims) string {
	t.Helper()
	claims := jwt.MapClaims{"sub": "u1", "exp": start.Add(24 * time.Hour).Unix()}
	maps.Copy(claims, change)
	token := jwt.NewWithClaims(method, claims)
	if id != nil {
		token.Header["kid"] = id
	}
	return must[string](t)(token.SignedString(key))
}

// accepts fails t unless j verifies token as one of u1.
func accepts(t *testing.T, j *JWT, token string) {
	t.Helper()
	if c, err := j.Verify(token); err != nil || c.Subject != "u1" {
		t.Errorf("got %+v, %v; want the claims of u1", c, err)
	}
}

// rejects fails t unless j refuses token with [ErrInvalid].
func rejects(t *testing.T, j *JWT, token string) {
	t.Helper()
	if c, err := j.Verify(token); c != nil || !errors.Is(err, ErrInvalid) {
		t.Errorf("got %+v, %v; want %v", c, err, ErrInvalid)
	}
}

// Every kind of key verifies each of its algorithms, whether the token names the key or not; a
// configured algorithm is the only one taken.
func TestRemoteAlgorithms(t *testing.T) {
	r := rsaKey(t, 2048)
	p256, p384, p521 := ecKey(t, elliptic.P256()), ecKey(t, elliptic.P384()), ecKey(t, elliptic.P521())
	ed := edKey(t)
	i := newIssuer(t, jwkOf(t, r, kid("rsa")), jwkOf(t, p256, kid("p256")), jwkOf(t, p384, kid("p384")),
		jwkOf(t, p521, kid("p521")), jwkOf(t, ed, kid("ed")))
	j := newRemote(t, JWTConfig{JWKSURL: i.url + keysPath})
	only := newRemote(t, JWTConfig{Algorithm: "ES256", JWKSURL: i.url + keysPath})
	keys := map[string]crypto.Signer{"rsa": r, "p256": p256, "p384": p384, "p521": p521, "ed": ed}
	var tried []string
	for _, tc := range []struct{ algorithm, id string }{
		{"RS256", "rsa"}, {"RS384", "rsa"}, {"RS512", "rsa"}, {"PS256", "rsa"}, {"PS384", "rsa"}, {"PS512", "rsa"},
		{"ES256", "p256"}, {"ES384", "p384"}, {"ES512", "p521"}, {"EdDSA", "ed"},
	} {
		tried = append(tried, tc.algorithm)
		t.Run(tc.algorithm, func(t *testing.T) {
			method := jwt.GetSigningMethod(tc.algorithm)
			named := signAs(t, method, keys[tc.id], tc.id, nil)
			accepts(t, j, named)
			accepts(t, j, signAs(t, method, keys[tc.id], nil, nil))
			if tc.algorithm == "ES256" {
				accepts(t, only, named)
			} else {
				rejects(t, only, named)
			}
		})
	}
	if !slices.Equal(tried, publicKeyAlgorithms) {
		t.Errorf("tried %v, not every one of %v", tried, publicKeyAlgorithms)
	}
}

// The document names the key set and the issuer, whose tokens alone pass; a configured issuer takes
// the place of the document's, and audience is required when set.
func TestOpenIDConnect(t *testing.T) {
	key := ecKey(t, elliptic.P256())
	i := newIssuer(t, jwkOf(t, key, kid("k1")))
	token := func(claims jwt.MapClaims) string { return signAs(t, jwt.SigningMethodES256, key, "k1", claims) }

	j := newRemote(t, JWTConfig{OpenIDConnectURL: i.url + discoveryPath})
	accepts(t, j, token(jwt.MapClaims{"iss": i.url}))
	accepts(t, j, token(jwt.MapClaims{"iss": i.url, "aud": "any"}))
	rejects(t, j, token(jwt.MapClaims{"iss": "https://other.example"}))
	rejects(t, j, token(jwt.MapClaims{"iss": i.url + "/"}))
	rejects(t, j, token(nil))

	j = newRemote(t, JWTConfig{OpenIDConnectURL: i.url + discoveryPath, Issuer: "https://shop.example", Audience: "web"})
	accepts(t, j, token(jwt.MapClaims{"iss": "https://shop.example", "aud": "web"}))
	rejects(t, j, token(jwt.MapClaims{"iss": i.url, "aud": "web"}))
	rejects(t, j, token(jwt.MapClaims{"iss": "https://shop.example", "aud": "app"}))
	rejects(t, j, token(jwt.MapClaims{"iss": "https://shop.example"}))
}

// The document may name an issuer that ends in a slash, which its tokens then have; one of another
// place is taken once issuer is set.
func TestOpenIDConnectIssuer(t *testing.T) {
	key := edKey(t)
	i := newIssuer(t, jwkOf(t, key, nil))
	var named atomic.Pointer[string]
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": *named.Load(), "jwks_uri": i.url + keysPath})
	})
	token := func(iss string) string {
		return signAs(t, jwt.SigningMethodEdDSA, key, nil, jwt.MapClaims{"iss": iss})
	}

	slash := url + "/"
	named.Store(&slash)
	j := newRemote(t, JWTConfig{OpenIDConnectURL: url + discoveryPath})
	accepts(t, j, token(slash))
	rejects(t, j, token(url))

	elsewhere := "https://elsewhere.example"
	named.Store(&elsewhere)
	cfg := JWTConfig{OpenIDConnectURL: url + discoveryPath}
	if _, err := NewJWT(cfg); err == nil || !strings.HasPrefix(err.Error(), "auth: openIdConnectUrl: ") || !strings.Contains(err.Error(), "set issuer") {
		t.Errorf("got %v, want an error that says to set issuer", err)
	}
	cfg.Issuer = elsewhere
	accepts(t, newRemote(t, cfg), token(elsewhere))
}

// A configured issuer that is not the document's is logged with it, as every token of the document's
// issuer is then refused.
func TestOpenIDConnectIssuerWarning(t *testing.T) {
	i := newIssuer(t, jwkOf(t, edKey(t), nil))
	document := i.url + discoveryPath
	for name, tc := range map[string]struct {
		cfg  JWTConfig
		want int
	}{
		"another":            {JWTConfig{OpenIDConnectURL: document, Issuer: "shop"}, 1},
		"a slash more":       {JWTConfig{OpenIDConnectURL: document, Issuer: i.url + "/"}, 1},
		"the document's":     {JWTConfig{OpenIDConnectURL: document, Issuer: i.url}, 0},
		"none":               {JWTConfig{OpenIDConnectURL: document}, 0},
		"without a document": {JWTConfig{JWKSURL: i.url + keysPath, Issuer: "shop"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			logs := observeLogs(t)
			newJWT(t, tc.cfg)
			entries := logs.All()
			if len(entries) != tc.want {
				t.Fatalf("logged %v, want %d entries", entries, tc.want)
			}
			fields := map[string]any{"issuer": tc.cfg.Issuer, "document_issuer": i.url}
			for _, e := range entries {
				if e.Level != zapcore.WarnLevel || !strings.HasPrefix(e.Message, "auth: tokens must have the configured issuer") || !maps.Equal(e.ContextMap(), fields) {
					t.Errorf("logged %s %q %v, want a warning with %v", e.Level, e.Message, e.ContextMap(), fields)
				}
			}
		})
	}
}

// A document read over https names a key set of https, and one read over http names either.
func TestOpenIDConnectOverHTTPS(t *testing.T) {
	i := newIssuer(t, jwkOf(t, edKey(t), nil))
	secure := httptest.NewTLSServer(*i.handler.Load())
	t.Cleanup(secure.Close)
	// Every TLS server of httptest has the certificate this transport trusts.
	prev := keyClient.Transport
	keyClient.Transport = secure.Client().Transport
	t.Cleanup(func() { keyClient.Transport = prev })

	overHTTP, overHTTPS := i.url+keysPath, secure.URL
	read := func(start func(http.Handler) *httptest.Server, keysURL string) error {
		srv := start(answers(http.StatusOK, `{"issuer":"x","jwks_uri":"`+keysURL+`"}`))
		t.Cleanup(srv.Close)
		_, err := NewJWT(JWTConfig{OpenIDConnectURL: srv.URL, Issuer: "x"})
		return err
	}
	for name, err := range map[string]error{
		"https names https": read(httptest.NewTLSServer, overHTTPS),
		"http names https":  read(httptest.NewServer, overHTTPS),
		"http names http":   read(httptest.NewServer, overHTTP),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	want := `auth: openIdConnectUrl: jwks_uri of the document: "` + overHTTP + `" is not an https URL`
	if err := read(httptest.NewTLSServer, overHTTP); err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("https names http: got %v, want %s", err, want)
	}
}

// The kid of a token picks its key; without one, every key that can do the algorithm is tried.
func TestRemoteKeyChoice(t *testing.T) {
	k1, k2, k3 := ecKey(t, elliptic.P256()), ecKey(t, elliptic.P256()), ecKey(t, elliptic.P256())
	i := newIssuer(t, jwkOf(t, k1, kid("k1")), jwkOf(t, k2, kid("k2")), jwkOf(t, k3, nil))
	j := newRemote(t, JWTConfig{JWKSURL: i.url + keysPath})
	es := func(key crypto.Signer, id any) string { return signAs(t, jwt.SigningMethodES256, key, id, nil) }

	accepts(t, j, es(k1, "k1"))
	accepts(t, j, es(k2, "k2"))
	for _, key := range []crypto.Signer{k1, k2, k3} {
		accepts(t, j, es(key, nil))
	}
	rejects(t, j, es(k1, "k2"))
	rejects(t, j, es(k3, "k3"))
	rejects(t, j, es(k3, ""))
	rejects(t, j, es(ecKey(t, elliptic.P256()), nil))

	setClock(j, time.Minute)
	rejects(t, j, es(k1, 1))
	rejects(t, j, es(k1, []string{"k1"}))
	rejects(t, j, es(k1, json.RawMessage("null")))
	if got := i.fetches.Load(); got != 1 {
		t.Errorf("%d fetches, want none for a kid that is no text", got-1)
	}
}

// A token whose key is not in the set has it fetched again, at most once a minute.
func TestRemoteRotation(t *testing.T) {
	k1, k2 := edKey(t), edKey(t)
	i := newIssuer(t, jwkOf(t, k1, kid("k1")))
	j := newRemote(t, JWTConfig{JWKSURL: i.url + keysPath})
	ed := func(key crypto.Signer, id string) string { return signAs(t, jwt.SigningMethodEdDSA, key, id, nil) }
	fetched := func(want int32) {
		t.Helper()
		if got := i.fetches.Load(); got != want {
			t.Errorf("%d fetches, want %d", got, want)
		}
	}
	accepts(t, j, ed(k1, "k1"))
	fetched(1)

	i.publish(t, jwkOf(t, k2, kid("k2")))
	setClock(j, time.Minute-time.Second)
	rejects(t, j, ed(k2, "k2"))
	fetched(1)
	setClock(j, time.Minute)
	accepts(t, j, ed(k2, "k2"))
	rejects(t, j, ed(k1, "k1"))
	fetched(2)

	setClock(j, 2*time.Minute)
	rejects(t, j, ed(k1, "x1"))
	rejects(t, j, ed(k1, "x2"))
	fetched(3)
	setClock(j, 3*time.Minute-time.Second)
	rejects(t, j, ed(k1, "x3"))
	fetched(3)
	setClock(j, 3*time.Minute)
	rejects(t, j, ed(k1, "x3"))
	fetched(4)
	accepts(t, j, ed(k2, "k2"))
	fetched(4)
}

// The first token past an hour has the set fetched again, so a key taken out of it stops.
func TestRemoteStaleSet(t *testing.T) {
	k1, k2 := edKey(t), edKey(t)
	i := newIssuer(t, jwkOf(t, k1, kid("k1")), jwkOf(t, k2, kid("k2")))
	j := newRemote(t, JWTConfig{JWKSURL: i.url + keysPath})
	i.publish(t, jwkOf(t, k2, kid("k2")))
	revoked := signAs(t, jwt.SigningMethodEdDSA, k1, "k1", nil)
	setClock(j, time.Hour)
	accepts(t, j, revoked)
	if got := i.fetches.Load(); got != 1 {
		t.Errorf("%d fetches within the hour, want 1", got)
	}
	setClock(j, time.Hour+time.Second)
	rejects(t, j, revoked)
	accepts(t, j, signAs(t, jwt.SigningMethodEdDSA, k2, "k2", nil))
	setClock(j, 2*time.Hour)
	accepts(t, j, signAs(t, jwt.SigningMethodEdDSA, k2, "k2", nil))
	if got := i.fetches.Load(); got != 2 {
		t.Errorf("%d fetches past the hour, want 2", got)
	}
}

// A refresh that fails keeps the keys, is logged, and is tried again a minute later.
func TestRemoteFailedRefresh(t *testing.T) {
	key := edKey(t)
	set := func(key crypto.Signer) string {
		return string(must[[]byte](t)(json.Marshal(map[string]any{"keys": []any{jwkOf(t, key, kid("k2"))}})))
	}
	next := set(key)
	token := signAs(t, jwt.SigningMethodEdDSA, key, "k1", nil)
	for name, tc := range map[string]struct {
		status    int
		body      string
		algorithm string
	}{
		"status":                  {http.StatusInternalServerError, next, ""},
		"no JSON":                 {http.StatusOK, "<html>", ""},
		"no usable key":           {http.StatusOK, `{"keys":[]}`, ""},
		"no key of the algorithm": {http.StatusOK, set(ecKey(t, elliptic.P256())), "EdDSA"},
		"too large":               {http.StatusOK, next + strings.Repeat(" ", maxDocument), ""},
	} {
		t.Run(name, func(t *testing.T) {
			logs := observeLogs(t)
			i := newIssuer(t, jwkOf(t, key, kid("k1")))
			j := newRemote(t, JWTConfig{Algorithm: tc.algorithm, JWKSURL: i.url + keysPath})
			i.answer(tc.status, tc.body)
			setClock(j, 2*time.Hour)
			accepts(t, j, token)
			accepts(t, j, token)
			rejects(t, j, signAs(t, jwt.SigningMethodEdDSA, key, "k2", nil))
			if got := i.fetches.Load(); got != 2 {
				t.Errorf("%d fetches, want 2", got)
			}
			if got := logs.FilterMessage("auth: key set refresh failed").Len(); got != 1 {
				t.Errorf("logged %d times, want once", got)
			}
			i.publish(t, jwkOf(t, key, kid("k2")))
			setClock(j, 2*time.Hour+time.Minute)
			rejects(t, j, token)
			accepts(t, j, signAs(t, jwt.SigningMethodEdDSA, key, "k2", nil))
		})
	}
}

// No token passes on the public key as a secret, on no signature, or on a key that is not for its
// algorithm.
func TestRemoteRefuses(t *testing.T) {
	r, p256, p384 := rsaKey(t, 2048), ecKey(t, elliptic.P256()), ecKey(t, elliptic.P384())
	pinned := rsaKey(t, 2048)
	i := newIssuer(t, jwkOf(t, r, kid("rsa")), jwkOf(t, p384, kid("p384")),
		jwkOf(t, pinned, map[string]any{"kid": "pinned", "alg": "RS256"}))
	j := newRemote(t, JWTConfig{JWKSURL: i.url + keysPath})
	accepts(t, j, signAs(t, jwt.SigningMethodRS256, r, "rsa", nil))
	accepts(t, j, signAs(t, jwt.SigningMethodRS256, pinned, "pinned", nil))

	_, public := pemPair(t, r)
	hmac := func(secret []byte, id any) string { return signAs(t, jwt.SigningMethodHS256, secret, id, nil) }
	for name, token := range map[string]string{
		"HS256 by the PEM":             hmac([]byte(public), "rsa"),
		"HS256 by the PEM, no kid":     hmac([]byte(public), nil),
		"HS256 by the DER":             hmac(must[[]byte](t)(x509.MarshalPKIXPublicKey(r.Public())), "rsa"),
		"HS256 by PKCS #1":             hmac(x509.MarshalPKCS1PublicKey(&r.PublicKey), "rsa"),
		"HS256 by the modulus":         hmac(r.N.Bytes(), "rsa"),
		"HS256 by nothing":             hmac([]byte{}, "rsa"),
		"alg none":                     signAs(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, "rsa", nil),
		"alg none, no kid":             signAs(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, nil, nil),
		"another alg than the key's":   signAs(t, jwt.SigningMethodRS512, pinned, "pinned", nil),
		"PS256 by an RS256 key":        signAs(t, jwt.SigningMethodPS256, pinned, "pinned", nil),
		"RS512 by an RS256 key alone":  signAs(t, jwt.SigningMethodRS512, pinned, nil, nil),
		"ES256 against a P-384 key":    signAs(t, jwt.SigningMethodES256, p256, "p384", nil),
		"RS256 by a key of nobody":     signAs(t, jwt.SigningMethodRS256, rsaKey(t, 2048), "rsa", nil),
		"RS256 with the kid of an EC":  signAs(t, jwt.SigningMethodRS256, r, "p384", nil),
		"no token":                     "a.b.c",
		"no exp":                       sign(t, jwt.SigningMethodRS256, r, jwt.MapClaims{"sub": "u1"}),
		"sub is a number":              signAs(t, jwt.SigningMethodRS256, r, "rsa", jwt.MapClaims{"sub": 7}),
		"not yet valid":                signAs(t, jwt.SigningMethodRS256, r, "rsa", jwt.MapClaims{"nbf": start.Add(time.Second).Unix()}),
		"a jti that is no text":        signAs(t, jwt.SigningMethodRS256, r, "rsa", jwt.MapClaims{"jti": 7}),
		"an iat that is no number":     signAs(t, jwt.SigningMethodRS256, r, "rsa", jwt.MapClaims{"iat": "today"}),
		"the key in the token's jwk":   embedded(t, "jwk"),
		"a key set URL in the token":   embedded(t, "jku"),
		"a certificate URL in a token": embedded(t, "x5u"),
	} {
		t.Run(name, func(t *testing.T) { rejects(t, j, token) })
	}
	if _, err := j.Verify(signAs(t, jwt.SigningMethodRS256, r, "rsa", jwt.MapClaims{"exp": start.Unix()})); !errors.Is(err, ErrExpired) {
		t.Errorf("at its end: got %v, want %v", err, ErrExpired)
	}
}

// embedded returns a token signed by a key of its own, which the header member called name offers.
func embedded(t *testing.T, name string) string {
	t.Helper()
	key := rsaKey(t, 2048)
	own := jwkOf(t, key, nil)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": "u1", "exp": start.Add(time.Hour).Unix()})
	token.Header[name] = own
	if name != "jwk" {
		token.Header[name] = newIssuer(t, own).url + keysPath
	}
	return must[string](t)(token.SignedString(key))
}

// The set uses the keys that verify signatures and passes over every other; a set of others alone is
// an error.
func TestRemoteKeysUsed(t *testing.T) {
	r, e := rsaKey(t, 2048), ecKey(t, elliptic.P256())
	text := base64.RawURLEncoding.EncodeToString
	with := func(key crypto.Signer, name string, value any) map[string]any {
		return jwkOf(t, key, map[string]any{name: value})
	}
	point := must[[]byte](t)(e.PublicKey.Bytes())
	good := edKey(t)
	for name, tc := range map[string]struct {
		jwk  map[string]any
		used bool
	}{
		"use sig":                  {with(e, "use", "sig"), true},
		"use enc":                  {with(e, "use", "enc"), false},
		"use is empty":             {with(e, "use", ""), false},
		"key_ops verify":           {with(e, "key_ops", []string{"sign", "verify"}), true},
		"key_ops without verify":   {with(e, "key_ops", []string{"encrypt"}), false},
		"key_ops is empty":         {with(e, "key_ops", []string{}), false},
		"alg of the key":           {with(r, "alg", "PS384"), true},
		"alg of another key":       {with(r, "alg", "ES256"), false},
		"alg of another curve":     {with(e, "alg", "ES384"), false},
		"alg HS256":                {with(r, "alg", "HS256"), false},
		"alg none":                 {with(r, "alg", "none"), false},
		"alg of encryption":        {with(r, "alg", "RSA-OAEP"), false},
		"a secret":                 {map[string]any{"kty": "oct", "k": text([]byte(secret32))}, false},
		"no kty":                   {with(e, "kty", nil), false},
		"RSA of 1024 bits":         {jwkOf(t, rsaKey(t, 1024), nil), false},
		"RSA without n":            {with(r, "n", nil), false},
		"RSA without e":            {with(r, "e", nil), false},
		"RSA, e is 3":              {with(r, "e", text([]byte{3})), true},
		"RSA, e is 0":              {with(r, "e", text([]byte{0})), false},
		"RSA, e is 1":              {with(r, "e", text([]byte{1})), false},
		"RSA, e is even":           {with(r, "e", text([]byte{1, 0, 0})), false},
		"RSA, e is over an int":    {with(r, "e", text([]byte{1, 0, 0, 0, 0, 0, 0, 0, 1})), false},
		"RSA, n with padding":      {with(r, "n", base64.URLEncoding.EncodeToString(r.N.Bytes())), false},
		"RSA, n is a number":       {with(r, "n", 7), false},
		"EC off the curve":         {with(e, "y", text(point[1:33])), false},
		"EC at infinity":           {jwkOf(t, e, map[string]any{"x": text(make([]byte, 32)), "y": text(make([]byte, 32))}), false},
		"EC without y":             {with(e, "y", nil), false},
		"EC, x cut and y longer":   {jwkOf(t, e, map[string]any{"x": text(point[1:32]), "y": text(point[32:])}), false},
		"EC of another crv":        {with(e, "crv", "P-384"), false},
		"EC on P-224":              {jwkOf(t, ecKey(t, elliptic.P224()), nil), false},
		"EC on secp256k1":          {with(e, "crv", "secp256k1"), false},
		"OKP":                      {jwkOf(t, edKey(t), nil), true},
		"OKP, x cut":               {with(good, "x", text(good.Public().(ed25519.PublicKey)[1:])), false},
		"OKP for a key agreement":  {with(good, "crv", "X25519"), false},
		"a kid that is a number":   {with(e, "kid", 7), false},
		"members it does not know": {with(e, "x5t", 7), true},
	} {
		t.Run(name, func(t *testing.T) {
			keys := newRemote(t, JWTConfig{JWKSURL: newIssuer(t, tc.jwk, jwkOf(t, good, nil)).url + keysPath}).remote.set.Load().keys
			if used := len(keys) == 2; used != tc.used {
				t.Errorf("used = %t, want %t", used, tc.used)
			}
			j, err := NewJWT(JWTConfig{JWKSURL: newIssuer(t, tc.jwk).url + keysPath})
			if (j != nil) != tc.used || (err == nil) != tc.used {
				t.Errorf("alone in its set: got %v, want used = %t", err, tc.used)
			}
		})
	}
}

// NewJWT names the config key that is wrong, and does not start without the keys.
func TestRemoteConfigErrors(t *testing.T) {
	i := newIssuer(t, jwkOf(t, edKey(t), nil))
	private, public := pemPair(t, edKey(t))
	keys, document := i.url+keysPath, i.url+discoveryPath
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	doc := func(text string) string {
		return serve(t, answers(http.StatusOK, strings.ReplaceAll(text, "KEYS", keys))) + discoveryPath
	}
	rs256 := newIssuer(t, jwkOf(t, rsaKey(t, 2048), map[string]any{"alg": "RS256"})).url + keysPath
	large := serve(t, answers(http.StatusOK, "{}"+strings.Repeat(" ", 1<<20-1)))
	for name, tc := range map[string]struct {
		cfg  JWTConfig
		want string
	}{
		"both URLs":                     {JWTConfig{JWKSURL: keys, OpenIDConnectURL: document}, "jwksUrl is set together with openIdConnectUrl; keep one kind of key"},
		"jwksUrl and a secret":          {JWTConfig{JWKSURL: keys, Secret: secret32}, "secret is set together with jwksUrl; keep one kind of key"},
		"openIdConnectUrl and a secret": {JWTConfig{OpenIDConnectURL: document, Secret: secret32}, "secret is set together with openIdConnectUrl; keep one kind of key"},
		"jwksUrl and a private key":     {JWTConfig{JWKSURL: keys, PrivateKey: private}, "privateKey or publicKey is set together with jwksUrl; keep one kind of key"},
		"jwksUrl and a public key":      {JWTConfig{JWKSURL: keys, PublicKey: public}, "privateKey or publicKey is set together with jwksUrl; keep one kind of key"},
		"jwksUrl is relative":           {JWTConfig{JWKSURL: "/keys"}, `jwksUrl: "/keys" is not an absolute http or https URL`},
		"jwksUrl has no scheme":         {JWTConfig{JWKSURL: "shop.example/keys"}, "jwksUrl: "},
		"jwksUrl has no host":           {JWTConfig{JWKSURL: "https:///keys"}, "jwksUrl: "},
		"jwksUrl is a file":             {JWTConfig{JWKSURL: "file:///keys"}, "jwksUrl: "},
		"jwksUrl is of ftp":             {JWTConfig{JWKSURL: "ftp://shop.example/keys"}, "jwksUrl: "},
		"openIdConnectUrl is relative":  {JWTConfig{OpenIDConnectURL: discoveryPath}, "openIdConnectUrl: "},
		"openIdConnectUrl is no URL":    {JWTConfig{OpenIDConnectURL: "http://shop example"}, "openIdConnectUrl: "},
		"HS256 with jwksUrl":            {JWTConfig{Algorithm: "HS256", JWKSURL: keys}, `algorithm "HS256"`},
		"HS512 with openIdConnectUrl":   {JWTConfig{Algorithm: "HS512", OpenIDConnectURL: document}, `algorithm "HS512"`},
		"none with jwksUrl":             {JWTConfig{Algorithm: "none", JWKSURL: keys}, `algorithm "none"`},
		"negative ttl":                  {JWTConfig{JWKSURL: keys, TTL: -time.Second}, "ttl "},
		"negative leeway":               {JWTConfig{JWKSURL: keys, Leeway: -time.Second}, "leeway "},
		"nobody answers":                {JWTConfig{JWKSURL: closed.URL}, "jwksUrl: "},
		"nobody answers a document":     {JWTConfig{OpenIDConnectURL: closed.URL}, "openIdConnectUrl: "},
		"status 404":                    {JWTConfig{JWKSURL: i.url + "/other"}, "jwksUrl: " + i.url + "/other answers 404 Not Found, not 200"},
		"status 201":                    {JWTConfig{JWKSURL: serve(t, answers(http.StatusCreated, "{}"))}, "jwksUrl: "},
		"a redirect":                    {JWTConfig{JWKSURL: serve(t, http.RedirectHandler(keys, http.StatusFound).ServeHTTP)}, "jwksUrl: "},
		"status 404 of a document":      {JWTConfig{OpenIDConnectURL: i.url + "/other"}, "openIdConnectUrl: "},
		"over 1 MiB":                    {JWTConfig{JWKSURL: large}, "jwksUrl: " + large + " answers more than 1048576 bytes"},
		"bad JSON":                      {JWTConfig{JWKSURL: serve(t, answers(http.StatusOK, "keys"))}, "jwksUrl: decode "},
		"bad JSON of a document":        {JWTConfig{OpenIDConnectURL: doc("issuer")}, "openIdConnectUrl: decode "},
		"an empty set":                  {JWTConfig{JWKSURL: serve(t, answers(http.StatusOK, "{}"))}, "jwksUrl: the key set has no key that verifies tokens"},
		"no key of the algorithm":       {JWTConfig{Algorithm: "ES256", JWKSURL: keys}, "jwksUrl: the key set has no key that verifies tokens with ES256"},
		"nor behind a document":         {JWTConfig{Algorithm: "ES256", OpenIDConnectURL: document}, "openIdConnectUrl: the key set has no key that verifies tokens with ES256"},
		"a key of another alg":          {JWTConfig{Algorithm: "RS512", JWKSURL: rs256}, "jwksUrl: the key set has no key that verifies tokens with RS512"},
		"a document without jwks_uri":   {JWTConfig{OpenIDConnectURL: doc(`{"issuer":"https://shop.example"}`), Issuer: "x"}, "openIdConnectUrl: jwks_uri "},
		"a relative jwks_uri":           {JWTConfig{OpenIDConnectURL: doc(`{"issuer":"https://shop.example","jwks_uri":"/keys"}`), Issuer: "x"}, "openIdConnectUrl: jwks_uri "},
		"a document without issuer":     {JWTConfig{OpenIDConnectURL: doc(`{"jwks_uri":"KEYS"}`), Issuer: "x"}, "openIdConnectUrl: the document has no issuer"},
		"a document of another issuer":  {JWTConfig{OpenIDConnectURL: doc(`{"issuer":"https://shop.example","jwks_uri":"KEYS"}`)}, `openIdConnectUrl: the document is of the issuer "https://shop.example"`},
		"no key behind a document":      {JWTConfig{OpenIDConnectURL: doc(`{"issuer":"x","jwks_uri":"KEYS/none"}`), Issuer: "x"}, "openIdConnectUrl: "},
	} {
		t.Run(name, func(t *testing.T) {
			j, err := NewJWT(tc.cfg)
			if j != nil || err == nil || !strings.HasPrefix(err.Error(), "auth: "+tc.want) {
				t.Errorf("got %v, want auth: %s", err, tc.want)
			}
		})
	}
}

// An issuer that stops halfway through its answer does not hold the boot.
func TestRemoteTimeout(t *testing.T) {
	prev := keyClient.Timeout
	keyClient.Timeout = 50 * time.Millisecond
	t.Cleanup(func() { keyClient.Timeout = prev })
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"keys":`)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	if j, err := NewJWT(JWTConfig{JWKSURL: url}); j != nil || err == nil {
		t.Errorf("got %v, want an error", err)
	}
}

// The keys of another party do not sign.
func TestRemoteSign(t *testing.T) {
	i := newIssuer(t, jwkOf(t, edKey(t), nil))
	for name, cfg := range map[string]JWTConfig{
		"jwksUrl":          {JWKSURL: i.url + keysPath, Algorithm: "EdDSA"},
		"openIdConnectUrl": {OpenIDConnectURL: i.url + discoveryPath},
	} {
		if token, _, err := newRemote(t, cfg).Sign(Claims{Subject: "u1"}); token != "" || err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %q, %v", name, token, err)
		}
	}
}

// While one token waits for a fetch, a token whose key is there does not, a stale set included; the
// tokens that need the fetch share it.
func TestRemoteConcurrentRefresh(t *testing.T) {
	k1, k2 := edKey(t), edKey(t)
	known, unknown := signAs(t, jwt.SigningMethodEdDSA, k1, "k1", nil), signAs(t, jwt.SigningMethodEdDSA, k2, "k2", nil)
	i := newIssuer(t, jwkOf(t, k1, kid("k1")))
	j := newRemote(t, JWTConfig{JWKSURL: i.url + keysPath})
	i.publish(t, jwkOf(t, k1, kid("k1")), jwkOf(t, k2, kid("k2")))
	publishBoth := *i.handler.Load()
	asked, release := make(chan struct{}), make(chan struct{})
	held := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-release
		publishBoth(w, r)
	})
	i.handler.Store(&held)
	setClock(j, 2*time.Hour)

	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { accepts(t, j, unknown) })
	}
	<-asked
	for range 32 {
		accepts(t, j, known)
	}
	close(release)
	wg.Wait()
	for range 32 {
		wg.Go(func() { accepts(t, j, known) })
		wg.Go(func() { accepts(t, j, unknown) })
	}
	wg.Wait()
	if got := i.fetches.Load(); got != 2 {
		t.Errorf("%d fetches, want 2", got)
	}
}

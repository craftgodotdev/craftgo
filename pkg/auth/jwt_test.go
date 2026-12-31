package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"gopkg.in/yaml.v3"
)

// secret32 is as short as HS256 allows.
const secret32 = "0123456789abcdef0123456789abcdef"

// start is where the clock of [newJWT] stands.
var start = time.Unix(1_800_000_000, 0)

// newJWT returns the JWT of cfg with its clock stopped at start.
func newJWT(t *testing.T, cfg JWTConfig) *JWT {
	t.Helper()
	j, err := NewJWT(cfg)
	if err != nil {
		t.Fatal(err)
	}
	j.now = func() time.Time { return start }
	return j
}

// must returns v, failing t on err.
func must[T any](t *testing.T) func(v T, err error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// pemOf returns der as one PEM block.
func pemOf(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

// pemPair returns key as PKCS #8 and its public half as PKIX.
func pemPair(t *testing.T, key crypto.Signer) (private, public string) {
	t.Helper()
	return pemOf("PRIVATE KEY", must[[]byte](t)(x509.MarshalPKCS8PrivateKey(key))),
		pemOf("PUBLIC KEY", must[[]byte](t)(x509.MarshalPKIXPublicKey(key.Public())))
}

func rsaKey(t *testing.T, bits int) *rsa.PrivateKey {
	t.Helper()
	return must[*rsa.PrivateKey](t)(rsa.GenerateKey(rand.Reader, bits))
}

func ecKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	return must[*ecdsa.PrivateKey](t)(ecdsa.GenerateKey(curve, rand.Reader))
}

func edKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// sign returns a token of claims made without the package.
func sign(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	return must[string](t)(jwt.NewWithClaims(method, claims).SignedString(key))
}

// A token carries its claims from Sign to Verify, for each algorithm; an empty algorithm is the one
// the key implies, and the public key alone verifies but does not sign.
func TestJWTRoundTrip(t *testing.T) {
	rsaPrivate, rsaPublic := pemPair(t, rsaKey(t, 2048))
	p256, p256Public := pemPair(t, ecKey(t, elliptic.P256()))
	p384, p384Public := pemPair(t, ecKey(t, elliptic.P384()))
	p521, p521Public := pemPair(t, ecKey(t, elliptic.P521()))
	ed, edPublic := pemPair(t, edKey(t))
	for _, tc := range []struct{ algorithm, secret, private, public, want string }{
		{"", secret32, "", "", "HS256"},
		{"HS256", secret32, "", "", "HS256"},
		{"HS384", secret32 + secret32[:16], "", "", "HS384"},
		{"HS512", secret32 + secret32, "", "", "HS512"},
		{"", "", rsaPrivate, rsaPublic, "RS256"},
		{"RS384", "", rsaPrivate, rsaPublic, "RS384"},
		{"RS512", "", rsaPrivate, rsaPublic, "RS512"},
		{"PS256", "", rsaPrivate, rsaPublic, "PS256"},
		{"PS384", "", rsaPrivate, rsaPublic, "PS384"},
		{"PS512", "", rsaPrivate, rsaPublic, "PS512"},
		{"", "", p256, p256Public, "ES256"},
		{"ES256", "", p256, p256Public, "ES256"},
		{"", "", p384, p384Public, "ES384"},
		{"", "", p521, p521Public, "ES512"},
		{"", "", ed, edPublic, "EdDSA"},
		{"EdDSA", "", ed, edPublic, "EdDSA"},
	} {
		t.Run(tc.want+" from "+tc.algorithm, func(t *testing.T) {
			cfg := JWTConfig{Algorithm: tc.algorithm, Secret: tc.secret, PrivateKey: tc.private, Issuer: "shop", Audience: "web"}
			signer := newJWT(t, cfg)
			token, expiresAt, err := signer.Sign(Claims{Subject: "u1", ID: "t1", Extra: map[string]any{"role": admin, "level": 3}})
			if err != nil {
				t.Fatal(err)
			}
			if !expiresAt.Equal(start.Add(15 * time.Minute)) {
				t.Errorf("expires at %s", expiresAt)
			}
			header, _, _ := strings.Cut(token, ".")
			if raw, _ := base64.RawURLEncoding.DecodeString(header); !strings.Contains(string(raw), `"alg":"`+tc.want+`"`) {
				t.Errorf("header = %s, want %s", raw, tc.want)
			}
			verifiers := []*JWT{signer}
			if tc.public != "" {
				cfg.PrivateKey, cfg.PublicKey = "", tc.public
				public := newJWT(t, cfg)
				if _, _, err := public.Sign(Claims{Subject: "u1"}); err == nil {
					t.Error("a public key alone signed")
				}
				verifiers = append(verifiers, public)
			}
			for _, v := range verifiers {
				c, err := v.Verify(token)
				if err != nil {
					t.Fatal(err)
				}
				if c.Subject != "u1" || c.ID != "t1" || !c.IssuedAt.Equal(start) || !c.ExpiresAt.Equal(expiresAt) {
					t.Errorf("claims = %+v", c)
				}
				if len(c.Extra) != 2 || c.Extra["role"] != "admin" || c.Extra["level"] != 3.0 {
					t.Errorf("extra = %v", c.Extra)
				}
			}
		})
	}
}

// The PEM of openssl reads too: PKCS #1, and SEC 1 behind its EC PARAMETERS block.
func TestJWTReadsTheOlderPEMForms(t *testing.T) {
	r, e := rsaKey(t, 2048), ecKey(t, elliptic.P256())
	_, ePublic := pemPair(t, e)
	for name, cfg := range map[string]JWTConfig{
		"PKCS #1": {
			PrivateKey: pemOf("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(r)),
			PublicKey:  pemOf("RSA PUBLIC KEY", x509.MarshalPKCS1PublicKey(&r.PublicKey)),
		},
		"SEC 1": {
			PrivateKey: pemOf("EC PARAMETERS", []byte{6, 8, 42, 134, 72, 206, 61, 3, 1, 7}) +
				pemOf("EC PRIVATE KEY", must[[]byte](t)(x509.MarshalECPrivateKey(e))),
			PublicKey: ePublic,
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJWT(t, cfg)
			token, _, err := j.Sign(Claims{Subject: "u1"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := j.Verify(token); err != nil {
				t.Error(err)
			}
		})
	}
}

// Sign writes the claims the config and Claims set and no empty one but sub, and refuses a
// registered claim in Extra.
func TestJWTSign(t *testing.T) {
	j := newJWT(t, JWTConfig{Secret: secret32, TTL: time.Hour})
	token, expiresAt, err := j.Sign(Claims{})
	if err != nil || !expiresAt.Equal(start.Add(time.Hour)) {
		t.Errorf("expires at %s, %v; want the config's TTL", expiresAt, err)
	}
	payload, _ := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
	if want := `{"exp":1800003600,"iat":1800000000,"sub":""}`; string(payload) != want {
		t.Errorf("payload = %s, want %s", payload, want)
	}
	at := start.Add(time.Minute + 700*time.Millisecond)
	token, expiresAt, err = j.Sign(Claims{ExpiresAt: at})
	if err != nil || !expiresAt.Equal(start.Add(time.Minute)) {
		t.Errorf("expires at %s, %v; want that of the claims in whole seconds", expiresAt, err)
	}
	if c, err := j.Verify(token); err != nil || !c.ExpiresAt.Equal(expiresAt) {
		t.Errorf("the token says %+v, %v; Sign said %s", c, err, expiresAt)
	}
	for _, name := range []string{"iss", "sub", "aud", "exp", "nbf", "iat", "jti"} {
		if _, _, err := j.Sign(Claims{Extra: map[string]any{name: "x"}}); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("Extra with %s: %v", name, err)
		}
	}
	if _, _, err := j.Sign(Claims{Extra: map[string]any{"f": func() {}}}); err == nil {
		t.Error("a claim that has no JSON was signed")
	}
}

// Verify refuses what the key, the clock or the config does not back: ErrExpired for an expired
// token, ErrInvalid for any other.
func TestJWTVerifyRefuses(t *testing.T) {
	key := rsaKey(t, 2048)
	private, public := pemPair(t, key)
	j := newJWT(t, JWTConfig{Algorithm: "RS256", PrivateKey: private, Issuer: "shop", Audience: "web"})
	claims := func(change jwt.MapClaims) jwt.MapClaims {
		c := jwt.MapClaims{"sub": "u1", "iss": "shop", "aud": "web", "exp": start.Add(time.Minute).Unix()}
		for name, value := range change {
			c[name] = value
			if value == nil {
				delete(c, name)
			}
		}
		return c
	}
	rs := func(change jwt.MapClaims) string { return sign(t, jwt.SigningMethodRS256, key, claims(change)) }
	good := rs(nil)
	if _, err := j.Verify(good); err != nil {
		t.Fatalf("the token the others are made from: %v", err)
	}
	if _, err := j.Verify(rs(jwt.MapClaims{"aud": []string{"app", "web"}})); err != nil {
		t.Errorf("one audience of two: %v", err)
	}
	parts := strings.Split(good, ".")
	tampered := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"root","iss":"shop","aud":"web","exp":1900000000}`))
	hmac := func(secret []byte) string { return sign(t, jwt.SigningMethodHS256, secret, claims(nil)) }
	for name, tc := range map[string]struct {
		token string
		want  error
	}{
		"empty":                         {"", ErrInvalid},
		"not a token":                   {"a.b.c", ErrInvalid},
		"alg none":                      {sign(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims(nil)), ErrInvalid},
		"HS256 by the public key":       {hmac([]byte(public)), ErrInvalid},
		"HS256 by its DER":              {hmac(must[[]byte](t)(x509.MarshalPKIXPublicKey(key.Public()))), ErrInvalid},
		"another algorithm":             {sign(t, jwt.SigningMethodRS512, key, claims(nil)), ErrInvalid},
		"another key":                   {sign(t, jwt.SigningMethodRS256, rsaKey(t, 2048), claims(nil)), ErrInvalid},
		"a tampered payload":            {parts[0] + "." + tampered + "." + parts[2], ErrInvalid},
		"no signature":                  {parts[0] + "." + parts[1] + ".", ErrInvalid},
		"expired":                       {rs(jwt.MapClaims{"exp": start.Add(-time.Second).Unix()}), ErrExpired},
		"expires now":                   {rs(jwt.MapClaims{"exp": start.Unix()}), ErrExpired},
		"expired, by another key":       {sign(t, jwt.SigningMethodRS256, rsaKey(t, 2048), claims(jwt.MapClaims{"exp": 1})), ErrInvalid},
		"no exp":                        {rs(jwt.MapClaims{"exp": nil}), ErrInvalid},
		"exp is text":                   {rs(jwt.MapClaims{"exp": "tomorrow"}), ErrInvalid},
		"not yet valid":                 {rs(jwt.MapClaims{"nbf": start.Add(time.Second).Unix()}), ErrInvalid},
		"wrong iss":                     {rs(jwt.MapClaims{"iss": "other"}), ErrInvalid},
		"no iss":                        {rs(jwt.MapClaims{"iss": nil}), ErrInvalid},
		"wrong aud":                     {rs(jwt.MapClaims{"aud": "app"}), ErrInvalid},
		"no aud":                        {rs(jwt.MapClaims{"aud": nil}), ErrInvalid},
		"sub is a number":               {rs(jwt.MapClaims{"sub": 7}), ErrInvalid},
		"iat is text":                   {rs(jwt.MapClaims{"iat": "today"}), ErrInvalid},
		"jti is a number":               {rs(jwt.MapClaims{"jti": 7}), ErrInvalid},
		"a claim set that is no object": {parts[0] + ".W10." + parts[2], ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := j.Verify(tc.token)
			if c != nil || !errors.Is(err, tc.want) {
				t.Errorf("got %+v, %v; want %v", c, err, tc.want)
			}
		})
	}
}

// Leeway stretches exp and nbf by the same time, and no further.
func TestJWTLeeway(t *testing.T) {
	j := newJWT(t, JWTConfig{Secret: secret32, Leeway: 30 * time.Second})
	at := func(name string, d time.Duration) string {
		claims := jwt.MapClaims{"exp": start.Add(time.Hour).Unix()}
		claims[name] = start.Add(d).Unix()
		return sign(t, jwt.SigningMethodHS256, []byte(secret32), claims)
	}
	for name, tc := range map[string]struct {
		token string
		want  error
	}{
		"expired within":       {at("exp", -29*time.Second), nil},
		"expired past":         {at("exp", -30*time.Second), ErrExpired},
		"not yet valid within": {at("nbf", 30*time.Second), nil},
		"not yet valid past":   {at("nbf", 31*time.Second), ErrInvalid},
	} {
		if _, err := j.Verify(tc.token); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
	}
}

// A token runs out as the clock moves.
func TestJWTExpiresWithTheClock(t *testing.T) {
	j := newJWT(t, JWTConfig{Secret: secret32})
	token, _, err := j.Sign(Claims{Subject: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	j.now = func() time.Time { return start.Add(15*time.Minute - time.Second) }
	if _, err := j.Verify(token); err != nil {
		t.Errorf("a second before its end: %v", err)
	}
	j.now = func() time.Time { return start.Add(15 * time.Minute) }
	if _, err := j.Verify(token); !errors.Is(err, ErrExpired) {
		t.Errorf("at its end: %v", err)
	}
}

// NewJWT names the config key that is wrong.
func TestNewJWTErrors(t *testing.T) {
	rsaPrivate, rsaPublic := pemPair(t, rsaKey(t, 2048))
	smallRSA, _ := pemPair(t, rsaKey(t, 1024))
	p224, _ := pemPair(t, ecKey(t, elliptic.P224()))
	p384, p384Public := pemPair(t, ecKey(t, elliptic.P384()))
	ed, _ := pemPair(t, edKey(t))
	for name, tc := range map[string]struct {
		cfg  JWTConfig
		want string
	}{
		"no key":                     {JWTConfig{}, "secret"},
		"secret and private key":     {JWTConfig{Secret: secret32, PrivateKey: rsaPrivate}, "secret"},
		"secret and public key":      {JWTConfig{Secret: secret32, PublicKey: rsaPublic}, "secret"},
		"HS256, short secret":        {JWTConfig{Secret: secret32[1:]}, "secret"},
		"HS384, short secret":        {JWTConfig{Algorithm: "HS384", Secret: secret32 + secret32[:15]}, "secret"},
		"HS512, short secret":        {JWTConfig{Algorithm: "HS512", Secret: secret32 + secret32[1:]}, "secret"},
		"none":                       {JWTConfig{Algorithm: "none", Secret: secret32}, "algorithm"},
		"unknown algorithm":          {JWTConfig{Algorithm: "hs256", Secret: secret32}, "algorithm"},
		"RS256 with a secret":        {JWTConfig{Algorithm: "RS256", Secret: secret32}, "algorithm"},
		"HS256 with a public key":    {JWTConfig{Algorithm: "HS256", PublicKey: rsaPublic}, "algorithm"},
		"ES256 with an RSA key":      {JWTConfig{Algorithm: "ES256", PrivateKey: rsaPrivate}, "algorithm"},
		"ES256 with a P-384 key":     {JWTConfig{Algorithm: "ES256", PrivateKey: p384}, "algorithm"},
		"RS256 with an Ed25519 key":  {JWTConfig{Algorithm: "RS256", PrivateKey: ed}, "algorithm"},
		"an RSA key of 1024 bits":    {JWTConfig{PrivateKey: smallRSA}, "privateKey"},
		"a P-224 key":                {JWTConfig{PrivateKey: p224}, "privateKey"},
		"privateKey is no PEM":       {JWTConfig{PrivateKey: "key"}, "privateKey"},
		"privateKey is a public key": {JWTConfig{PrivateKey: rsaPublic}, "privateKey"},
		"privateKey is garbage":      {JWTConfig{PrivateKey: pemOf("PRIVATE KEY", []byte("key"))}, "privateKey"},
		"publicKey is no PEM":        {JWTConfig{PublicKey: "key"}, "publicKey"},
		"publicKey is a private key": {JWTConfig{PublicKey: rsaPrivate}, "publicKey"},
		"publicKey is garbage":       {JWTConfig{PublicKey: pemOf("PUBLIC KEY", []byte("key"))}, "publicKey"},
		"publicKey of another pair":  {JWTConfig{PrivateKey: rsaPrivate, PublicKey: p384Public}, "publicKey"},
		"negative ttl":               {JWTConfig{Secret: secret32, TTL: -time.Second}, "ttl"},
		"negative leeway":            {JWTConfig{Secret: secret32, Leeway: -time.Second}, "leeway"},
	} {
		t.Run(name, func(t *testing.T) {
			j, err := NewJWT(tc.cfg)
			if j != nil || err == nil || !strings.HasPrefix(err.Error(), "auth: "+tc.want) && !strings.Contains(err.Error(), " "+tc.want+",") {
				t.Errorf("got %v, want an error about %s", err, tc.want)
			}
		})
	}
}

// The keys of the `auth` block of config.yaml.
func TestJWTConfigYAML(t *testing.T) {
	var cfg struct {
		Auth JWTConfig `yaml:"auth"`
	}
	const text = `
auth:
  algorithm: HS256
  secret: s
  privateKey: private
  publicKey: public
  jwksUrl: keys
  openIdConnectUrl: document
  issuer: shop
  audience: web
  ttl: 15m
  leeway: 30s
`
	if err := yaml.Unmarshal([]byte(text), &cfg); err != nil {
		t.Fatal(err)
	}
	if want := (JWTConfig{"HS256", "s", "private", "public", "keys", "document", "shop", "web", 15 * time.Minute, 30 * time.Second}); cfg.Auth != want {
		t.Errorf("got %+v, want %+v", cfg.Auth, want)
	}
}

// JWTVerifier hands verified claims to its function, whose caller and error go out as they are; a
// token Verify refuses does not reach it.
func TestJWTVerifier(t *testing.T) {
	j := newJWT(t, JWTConfig{Secret: secret32})
	suspended := projectError{"SUSPENDED", http.StatusLocked}
	var asked int
	bearer := Bearer(JWTVerifier(j, func(_ *http.Request, c *Claims) (*user, error) {
		asked++
		if c.Subject == "suspended" {
			return nil, suspended
		}
		return &user{ID: c.Subject}, nil
	}))
	token := func(c Claims) string {
		signed, _, err := j.Sign(c)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + signed
	}
	reqs := []Requirement{bearer}
	want(t, get(t, reqs, "Authorization", token(Claims{Subject: "u1"})), http.StatusOK, "u1")
	want(t, get(t, reqs, "Authorization", token(Claims{Subject: "suspended"})), http.StatusLocked, `{"code":"SUSPENDED"}`)
	asked = 0
	rec := get(t, reqs, "Authorization", token(Claims{Subject: "u1", ExpiresAt: start.Add(-time.Hour)}))
	want(t, rec, http.StatusUnauthorized, unauthorized)
	if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer error="invalid_token", error_description="the token expired"` {
		t.Errorf("WWW-Authenticate = %q", got)
	}
	want(t, get(t, reqs, "Authorization", "Bearer x"), http.StatusUnauthorized, unauthorized)
	if asked != 0 {
		t.Errorf("asked %d times about a refused token", asked)
	}
}

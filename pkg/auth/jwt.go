package auth

import (
	"cmp"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// JWTConfig is the `auth` block of a project's config.yaml: the keys of a [JWT] and what its tokens
// say. The keys are of one kind: a Secret, a pair of PEM keys, or those another party publishes at a
// JWKSURL or through an OpenIDConnectURL.
type JWTConfig struct {
	// Algorithm is HS256, HS384 or HS512 with a Secret; RS256 to RS512 or PS256 to PS512 with an RSA
	// key of 2048 bits or more; ES256, ES384 or ES512 with an ECDSA key on P-256, P-384 or P-521; and
	// EdDSA with an Ed25519 key. Empty is the first of these the key can do, or, with the keys of
	// another party, any that the key of the token can do.
	Algorithm string `yaml:"algorithm"`
	// Secret signs and verifies. It is at least as long as the hash: 32 bytes for HS256, 48 for HS384
	// and 64 for HS512.
	Secret string `yaml:"secret"`
	// PrivateKey is the PEM key that signs: PKCS #8, PKCS #1 or SEC 1.
	PrivateKey string `yaml:"privateKey"`
	// PublicKey is the PEM key that verifies: PKIX or PKCS #1. Empty is the public half of PrivateKey;
	// alone, it makes a JWT that cannot sign.
	PublicKey string `yaml:"publicKey"`
	// JWKSURL is the URL of the JSON Web Key Set of another party, which signs the tokens; the JWT
	// verifies them and cannot sign.
	JWKSURL string `yaml:"jwksUrl"`
	// OpenIDConnectURL is the URL of that party's OpenID Connect discovery document
	// (.../.well-known/openid-configuration), which names the key set, an https one when the document
	// is read over https, and, when Issuer is empty, the issuer.
	OpenIDConnectURL string `yaml:"openIdConnectUrl"`
	// Issuer and Audience, when set, are written into every token and required of every token.
	Issuer   string `yaml:"issuer"`
	Audience string `yaml:"audience"`
	// TTL is the life of a token whose [Claims.ExpiresAt] is not set; 0 is 15 minutes.
	TTL time.Duration `yaml:"ttl"`
	// Leeway is how far the clocks of the signer and the verifier may be apart.
	Leeway time.Duration `yaml:"leeway"`
}

// defaultTTL is the life of a token when [JWTConfig.TTL] is 0.
const defaultTTL = 15 * time.Minute

// Claims is what a token says. [JWT.Sign] sets IssuedAt itself, and ExpiresAt when it is zero.
type Claims struct {
	Subject   string
	ID        string
	IssuedAt  time.Time
	ExpiresAt time.Time
	// Extra holds the claims that are not registered ones (iss, sub, aud, exp, nbf, iat, jti). In a
	// verified token they are as encoding/json decodes them, a number as a float64.
	Extra map[string]any
}

// registered are the claims [Claims.Extra] cannot hold.
var registered = []string{"iss", "sub", "aud", "exp", "nbf", "iat", "jti"}

// JWT verifies tokens, and signs them when its config has a key for that; [NewJWT] makes it. It is
// safe for concurrent use.
type JWT struct {
	cfg       JWTConfig
	method    jwt.SigningMethod // nil for remote keys of any algorithm
	signKey   any               // nil when the config has a public key alone, or remote keys
	verifyKey any               // nil with remote keys
	remote    *remoteKeys       // nil with a key of the config
	parser    *jwt.Parser
	now       func() time.Time
}

// NewJWT returns the JWT of cfg, or an error naming the config key that is wrong. It reads the keys
// behind a JWKSURL or an OpenIDConnectURL before it returns, and fails when it cannot; [JWT.Verify]
// reads them again as they change.
func NewJWT(cfg JWTConfig) (*JWT, error) {
	signKey, verifyKey, err := cfg.keys()
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	can := publicKeyAlgorithms
	if verifyKey != nil {
		if can = algorithms(verifyKey); len(can) == 0 {
			return nil, errors.New("auth: privateKey and publicKey take an RSA key of 2048 bits or more, " +
				"an ECDSA key on P-256, P-384 or P-521, or an Ed25519 key")
		}
		cfg.Algorithm = cmp.Or(cfg.Algorithm, can[0])
	}
	if cfg.Algorithm != "" {
		if !slices.Contains(can, cfg.Algorithm) {
			return nil, fmt.Errorf("auth: algorithm %q does not go with the key, which takes %s", cfg.Algorithm, strings.Join(can, ", "))
		}
		can = []string{cfg.Algorithm}
	}
	method := jwt.GetSigningMethod(cfg.Algorithm)
	if m, ok := method.(*jwt.SigningMethodHMAC); ok && len(cfg.Secret) < m.Hash.Size() {
		return nil, fmt.Errorf("auth: secret is shorter than the %d bytes %s needs", m.Hash.Size(), cfg.Algorithm)
	}
	if cfg.TTL < 0 {
		return nil, fmt.Errorf("auth: ttl %s is negative", cfg.TTL)
	}
	if cfg.Leeway < 0 {
		return nil, fmt.Errorf("auth: leeway %s is negative", cfg.Leeway)
	}
	cfg.TTL = cmp.Or(cfg.TTL, defaultTTL)
	j := &JWT{method: method, signKey: signKey, verifyKey: verifyKey, now: time.Now}
	now := func() time.Time { return j.now() }
	if verifyKey == nil {
		if j.remote, cfg.Issuer, err = newRemoteKeys(cfg, now); err != nil {
			return nil, fmt.Errorf("auth: %w", err)
		}
	}
	j.cfg = cfg
	opts := []jwt.ParserOption{
		jwt.WithValidMethods(can),
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithLeeway(cfg.Leeway),
		jwt.WithTimeFunc(now),
	}
	if cfg.Audience != "" {
		opts = append(opts, jwt.WithAudience(cfg.Audience))
	}
	j.parser = jwt.NewParser(opts...)
	return j, nil
}

// keys returns the key that signs, nil when c has a public key alone, and the one that verifies; both
// are nil when c has the URL of the keys instead.
func (c JWTConfig) keys() (sign, verify any, err error) {
	var kinds []string
	for _, kind := range []struct{ name, value string }{
		{"secret", c.Secret},
		{"privateKey or publicKey", c.PrivateKey + c.PublicKey},
		{"jwksUrl", c.JWKSURL},
		{"openIdConnectUrl", c.OpenIDConnectURL},
	} {
		if kind.value != "" {
			kinds = append(kinds, kind.name)
		}
	}
	switch {
	case len(kinds) == 0:
		return nil, nil, errors.New("none of secret, privateKey, publicKey, jwksUrl and openIdConnectUrl is set")
	case len(kinds) > 1:
		return nil, nil, fmt.Errorf("%s is set together with %s; keep one kind of key", kinds[0], strings.Join(kinds[1:], " and "))
	case c.Secret != "":
		return []byte(c.Secret), []byte(c.Secret), nil
	case c.JWKSURL != "" || c.OpenIDConnectURL != "":
		if err := checkURL(c.JWKSURL + c.OpenIDConnectURL); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", kinds[0], err)
		}
		return nil, nil, nil
	}
	if c.PrivateKey != "" {
		private, err := parsePrivateKey(c.PrivateKey)
		if err != nil {
			return nil, nil, fmt.Errorf("privateKey: %w", err)
		}
		sign, verify = private, private.Public()
	}
	if c.PublicKey != "" {
		public, err := parsePublicKey(c.PublicKey)
		if err != nil {
			return nil, nil, fmt.Errorf("publicKey: %w", err)
		}
		if own, ok := verify.(interface{ Equal(crypto.PublicKey) bool }); ok && !own.Equal(public) {
			return nil, nil, errors.New("publicKey is not the public half of privateKey")
		}
		verify = public
	}
	return sign, verify, nil
}

// The algorithms of each kind of key, the default first.
var (
	secretAlgorithms  = []string{"HS256", "HS384", "HS512"}
	rsaAlgorithms     = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512"}
	p256Algorithms    = []string{"ES256"}
	p384Algorithms    = []string{"ES384"}
	p521Algorithms    = []string{"ES512"}
	ed25519Algorithms = []string{"EdDSA"}

	publicKeyAlgorithms = slices.Concat(rsaAlgorithms, p256Algorithms, p384Algorithms, p521Algorithms, ed25519Algorithms)
)

// algorithms returns the algorithms key, a secret or a public key, can do, the default first; none
// for a key too weak or of another kind.
func algorithms(key any) []string {
	switch k := key.(type) {
	case []byte:
		return secretAlgorithms
	case *rsa.PublicKey:
		if k.N.BitLen() >= 2048 {
			return rsaAlgorithms
		}
	case *ecdsa.PublicKey:
		switch k.Curve {
		case elliptic.P256():
			return p256Algorithms
		case elliptic.P384():
			return p384Algorithms
		case elliptic.P521():
			return p521Algorithms
		}
	case ed25519.PublicKey:
		return ed25519Algorithms
	}
	return nil
}

// pemBlock returns the first block of text whose type ends in kind, past the EC PARAMETERS block
// openssl writes ahead of a key.
func pemBlock(text, kind string) (*pem.Block, error) {
	for block, rest := pem.Decode([]byte(text)); block != nil; block, rest = pem.Decode(rest) {
		if strings.HasSuffix(block.Type, kind) {
			return block, nil
		}
	}
	return nil, fmt.Errorf("no PEM block of a %s", kind)
}

// parsePrivateKey returns the private key in text.
func parsePrivateKey(text string) (crypto.Signer, error) {
	block, err := pemBlock(text, "PRIVATE KEY")
	if err != nil {
		return nil, err
	}
	var key any
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	if err != nil {
		return nil, err
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("a %T does not sign", key)
	}
	return signer, nil
}

// parsePublicKey returns the public key in text.
func parsePublicKey(text string) (crypto.PublicKey, error) {
	block, err := pemBlock(text, "PUBLIC KEY")
	if err != nil {
		return nil, err
	}
	if block.Type == "RSA PUBLIC KEY" {
		return x509.ParsePKCS1PublicKey(block.Bytes)
	}
	return x509.ParsePKIXPublicKey(block.Bytes)
}

// Sign returns a token that says c, issued now, and when it expires, in whole seconds as the token
// has it. It fails when c.Extra has a registered claim, and on a JWT that only verifies: one with a
// public key alone, a JWKSURL or an OpenIDConnectURL.
func (j *JWT) Sign(c Claims) (token string, expiresAt time.Time, err error) {
	if j.signKey == nil {
		return "", time.Time{}, errors.New("auth: a JWT with a publicKey alone, a jwksUrl or an openIdConnectUrl cannot sign; " +
			"that takes a secret or a privateKey")
	}
	claims := jwt.MapClaims{}
	for name, value := range c.Extra {
		if slices.Contains(registered, name) {
			return "", time.Time{}, fmt.Errorf("auth: %s is a registered claim, which Extra cannot hold", name)
		}
		claims[name] = value
	}
	now := j.now()
	expiresAt = c.ExpiresAt
	if expiresAt.IsZero() {
		expiresAt = now.Add(j.cfg.TTL)
	}
	expiresAt = expiresAt.Truncate(time.Second)
	claims["sub"], claims["iat"], claims["exp"] = c.Subject, now.Unix(), expiresAt.Unix()
	for name, value := range map[string]string{"iss": j.cfg.Issuer, "aud": j.cfg.Audience, "jti": c.ID} {
		if value != "" {
			claims[name] = value
		}
	}
	token, err = jwt.NewWithClaims(j.method, claims).SignedString(j.signKey)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: sign a token: %w", err)
	}
	return token, expiresAt, nil
}

// Verify returns what token says once its signature, algorithm, expiry, issuer and audience hold. The
// error is [ErrExpired] for a token that has expired, and [ErrInvalid] for any other, wrapped with
// the reason. With the keys of another party, it may wait for them to be read again: at most once a
// minute, for a token whose key it does not have or once they are an hour old.
func (j *JWT) Verify(token string) (*Claims, error) {
	c, err := j.parse(token)
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return nil, fmt.Errorf("%w: %v", ErrExpired, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return c, nil
}

// parse is [JWT.Verify] with the parser's own errors.
func (j *JWT) parse(token string) (*Claims, error) {
	key := func(*jwt.Token) (any, error) { return j.verifyKey, nil }
	if j.remote != nil {
		key = j.remote.keyFor
	}
	claims := jwt.MapClaims{}
	_, err := j.parser.ParseWithClaims(token, claims, key)
	if err != nil {
		return nil, err
	}
	// The parser leaves the types of sub, iat and jti unchecked.
	subject, err := claims.GetSubject()
	if err != nil {
		return nil, err
	}
	issuedAt, err := claims.GetIssuedAt()
	if err != nil {
		return nil, err
	}
	expiresAt, err := claims.GetExpirationTime()
	if err != nil {
		return nil, err
	}
	id, isText := claims["jti"].(string)
	if _, ok := claims["jti"]; ok && !isText {
		return nil, errors.New("jti is invalid")
	}
	c := &Claims{Subject: subject, ID: id, ExpiresAt: expiresAt.Time, Extra: claims}
	if issuedAt != nil {
		c.IssuedAt = issuedAt.Time
	}
	maps.DeleteFunc(c.Extra, func(name string, _ any) bool { return slices.Contains(registered, name) })
	return c, nil
}

// errNoJWT refuses every token of a [JWTVerifier] that has nothing to check it with.
var errNoJWT = errors.New("auth: JWTVerifier has a nil JWT or a nil function")

// JWTVerifier returns the [Verifier] of the tokens j takes: once [JWT.Verify] passes, fn turns the
// claims into the caller, or refuses them with an error of its own. A nil j or fn refuses every
// request.
func JWTVerifier[P any](j *JWT, fn func(r *http.Request, c *Claims) (P, error)) Verifier {
	return func(r *http.Request, token string) (any, error) {
		if j == nil || fn == nil {
			return nil, errNoJWT
		}
		c, err := j.Verify(token)
		if err != nil {
			return nil, err
		}
		return fn(r, c)
	}
}

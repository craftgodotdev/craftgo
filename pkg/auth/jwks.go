package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/craftgodotdev/craftgo/pkg/log"
)

const (
	// fetchEvery is the least time between two tries to fetch a key set.
	fetchEvery = time.Minute
	// staleAfter is the age past which a key set is fetched again.
	staleAfter = time.Hour
	// maxDocument is the size, in bytes, past which a key set or a discovery document is refused.
	maxDocument = 1 << 20
	// discoveryPath is where an OpenID Connect issuer has its discovery document.
	discoveryPath = "/.well-known/openid-configuration"
)

// keyClient fetches key sets and discovery documents. It follows no redirect: what it reads comes
// from the URL asked.
var keyClient = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// remoteKeys are the keys another party publishes, fetched again by the tokens that need it.
type remoteKeys struct {
	url       string
	algorithm string // the one tokens must have, "" for any
	now       func() time.Time
	set       atomic.Pointer[keySet]

	mu    sync.Mutex // held during a fetch
	tried time.Time  // when the last fetch began
}

// keySet is what one fetch brought; it does not change.
type keySet struct {
	keys      []remoteKey
	fetchedAt time.Time
}

// remoteKey is a public key and the algorithms it may verify.
type remoteKey struct {
	id         *string // nil for a key without a kid
	algorithms []string
	key        crypto.PublicKey
}

// newRemoteKeys fetches the keys cfg names, and returns them with the issuer their tokens must have,
// "" for any.
func newRemoteKeys(cfg JWTConfig, now func() time.Time) (*remoteKeys, string, error) {
	name, keysURL, issuer := "jwksUrl", cfg.JWKSURL, cfg.Issuer
	if cfg.OpenIDConnectURL != "" {
		name = "openIdConnectUrl"
		var err error
		if keysURL, issuer, err = discover(cfg.OpenIDConnectURL, cfg.Issuer); err != nil {
			return nil, "", fmt.Errorf("%s: %w", name, err)
		}
	}
	r := &remoteKeys{url: keysURL, algorithm: cfg.Algorithm, now: now}
	if err := r.fetch(); err != nil {
		return nil, "", fmt.Errorf("%s: %w", name, err)
	}
	return r, issuer, nil
}

// discover returns the URL of the key set in the discovery document at documentURL, and the issuer:
// want, or the document's own when want is empty. It warns of a want that is not the document's.
func discover(documentURL, want string) (keysURL, issuer string, err error) {
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := getJSON(documentURL, &doc); err != nil {
		return "", "", err
	}
	if err := checkURL(doc.JWKSURI); err != nil {
		return "", "", fmt.Errorf("jwks_uri of the document: %w", err)
	}
	if isHTTPS(documentURL) && !isHTTPS(doc.JWKSURI) {
		return "", "", fmt.Errorf("jwks_uri of the document: %q is not an https URL, although the document was read over https", doc.JWKSURI)
	}
	switch {
	case doc.Issuer == "":
		return "", "", errors.New("the document has no issuer")
	case want != "":
		if want != doc.Issuer {
			log.Default().Warn("auth: tokens must have the configured issuer, which is not the one the discovery document names",
				log.String("issuer", want), log.String("document_issuer", doc.Issuer))
		}
		return doc.JWKSURI, want, nil
	case strings.TrimSuffix(doc.Issuer, "/")+discoveryPath != documentURL:
		return "", "", fmt.Errorf("the document is of the issuer %q, which is not where it was read from; "+
			"set issuer to take the tokens anyway", doc.Issuer)
	}
	return doc.JWKSURI, doc.Issuer, nil
}

// checkURL refuses text unless it is an absolute URL of http or https.
func checkURL(text string) error {
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("%q is not an absolute http or https URL", text)
	}
	return nil
}

// isHTTPS reports whether text, a URL [checkURL] takes, is of https.
func isHTTPS(text string) bool {
	u, err := url.Parse(text)
	return err == nil && u.Scheme == "https"
}

// getJSON decodes the document at rawURL into v.
func getJSON(rawURL string, v any) error {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := keyClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	from := req.URL.Redacted()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answers %s, not 200", from, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument+1))
	if err != nil {
		return fmt.Errorf("read %s: %w", from, err)
	}
	if len(body) > maxDocument {
		return fmt.Errorf("%s answers more than %d bytes", from, maxDocument)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode %s: %w", from, err)
	}
	return nil
}

// keyFor is the [jwt.Keyfunc] of r: the keys that can do the algorithm of t and have its kid, if it
// has one. It fetches the set again when that is stale or has no such key.
func (r *remoteKeys) keyFor(t *jwt.Token) (any, error) {
	var id *string
	if header, ok := t.Header["kid"]; ok {
		text, isText := header.(string)
		if !isText {
			return nil, errors.New("kid is invalid")
		}
		id = &text
	}
	if r.now().Sub(r.set.Load().fetchedAt) > staleAfter {
		r.refresh(false)
	}
	keys := r.set.Load().find(t.Method.Alg(), id)
	if len(keys) == 0 {
		r.refresh(true)
		keys = r.set.Load().find(t.Method.Alg(), id)
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set has no key for the alg and kid of the token")
	}
	return jwt.VerificationKeySet{Keys: keys}, nil
}

// refresh fetches the set again, unless the last try is less than [fetchEvery] ago. A fetch that
// fails leaves the set as it is. While another caller fetches, refresh waits for the end of that
// when wait is set, and returns at once when it is not.
func (r *remoteKeys) refresh(wait bool) {
	if wait {
		r.mu.Lock()
	} else if !r.mu.TryLock() {
		return
	}
	defer r.mu.Unlock()
	if r.now().Sub(r.tried) < fetchEvery {
		return
	}
	if err := r.fetch(); err != nil {
		log.Default().Warn("auth: key set refresh failed", log.Err(err))
	}
}

// fetch replaces the set with the one at r.url; its caller has r to itself.
func (r *remoteKeys) fetch() error {
	r.tried = r.now()
	var doc struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := getJSON(r.url, &doc); err != nil {
		return err
	}
	set := &keySet{fetchedAt: r.tried}
	for _, raw := range doc.Keys {
		var k jwk
		if json.Unmarshal(raw, &k) != nil {
			continue
		}
		if key, can := k.verifies(r.algorithm); len(can) > 0 {
			set.keys = append(set.keys, remoteKey{id: k.ID, algorithms: can, key: key})
		}
	}
	if len(set.keys) == 0 {
		text := "the key set has no key that verifies tokens"
		if r.algorithm != "" {
			text += " with " + r.algorithm
		}
		return errors.New(text)
	}
	r.set.Store(set)
	return nil
}

// find returns the keys that can do algorithm and, unless id is nil, have that id.
func (s *keySet) find(algorithm string, id *string) []jwt.VerificationKey {
	var out []jwt.VerificationKey
	for _, k := range s.keys {
		if slices.Contains(k.algorithms, algorithm) && (id == nil || k.id != nil && *k.id == *id) {
			out = append(out, k.key)
		}
	}
	return out
}

// jwk is a JSON Web Key, RFC 7517, with the members of a public key alone.
type jwk struct {
	Type  string    `json:"kty"`
	ID    *string   `json:"kid"`
	Use   *string   `json:"use"`
	Ops   []string  `json:"key_ops"`
	Alg   *string   `json:"alg"`
	Curve string    `json:"crv"`
	N     base64url `json:"n"`
	E     base64url `json:"e"`
	X     base64url `json:"x"`
	Y     base64url `json:"y"`
}

// base64url is a member of a [jwk] in base64url without padding.
type base64url []byte

// UnmarshalText implements [encoding.TextUnmarshaler].
func (b *base64url) UnmarshalText(text []byte) (err error) {
	*b, err = base64.RawURLEncoding.AppendDecode(nil, text)
	return err
}

// verifies returns the key of k and the algorithms it may verify, wanted alone unless that is "". There
// are none for a key of another use or one [algorithms] does not take.
func (k jwk) verifies(wanted string) (key crypto.PublicKey, can []string) {
	if k.Use != nil && *k.Use != "sig" || k.Ops != nil && !slices.Contains(k.Ops, "verify") {
		return nil, nil
	}
	key = k.publicKey()
	for _, algorithm := range algorithms(key) {
		if (k.Alg == nil || *k.Alg == algorithm) && (wanted == "" || wanted == algorithm) {
			can = append(can, algorithm)
		}
	}
	return key, can
}

// jwkCurves are the curves of an EC [jwk] by crv.
var jwkCurves = map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}

// publicKey returns the key k describes, nil when it is malformed or of another kind.
func (k jwk) publicKey() crypto.PublicKey {
	switch k.Type {
	case "RSA":
		// crypto/rsa takes an odd exponent from 3 to 1<<31-1.
		if e := new(big.Int).SetBytes(k.E); e.Bit(0) == 1 && e.BitLen() > 1 && e.BitLen() < 32 {
			return &rsa.PublicKey{N: new(big.Int).SetBytes(k.N), E: int(e.Int64())}
		}
	case "EC":
		curve, ok := jwkCurves[k.Curve]
		if !ok || len(k.X) != len(k.Y) {
			return nil
		}
		if key, err := ecdsa.ParseUncompressedPublicKey(curve, slices.Concat([]byte{4}, k.X, k.Y)); err == nil {
			return key
		}
	case "OKP":
		if k.Curve == "Ed25519" && len(k.X) == ed25519.PublicKeySize {
			return ed25519.PublicKey(k.X)
		}
	}
	return nil
}

package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
)

// StaticKey returns the [Verifier] that accepts key alone and names no caller. An empty key accepts
// nothing.
func StaticKey(key string) Verifier {
	return func(_ *http.Request, credential string) (any, error) {
		if key == "" || !Equal(credential, key) {
			return nil, ErrInvalid
		}
		return nil, nil
	}
}

// HashKey returns the SHA-256 of key in hex, the form to store an API key in and to look it up by. It
// is for keys made at random; a password needs a slow hash.
func HashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Equal reports whether a and b are the same, in a time that tells neither where they differ nor
// whether their lengths do. Two empty strings are equal: refuse an unset secret before the call.
func Equal(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

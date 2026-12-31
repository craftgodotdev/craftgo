package auth

import (
	"errors"
	"testing"
)

// StaticKey accepts its key alone and names no caller; an empty key accepts nothing.
func TestStaticKey(t *testing.T) {
	for _, tc := range []struct {
		key, credential string
		ok              bool
	}{
		{"k1", "k1", true}, {"k1", "k2", false}, {"k1", "k11", false}, {"k1", "", false},
		{"", "", false}, {"", "k1", false},
	} {
		caller, err := StaticKey(tc.key)(nil, tc.credential)
		if caller != nil || tc.ok != (err == nil) || !tc.ok && !errors.Is(err, ErrInvalid) {
			t.Errorf("StaticKey(%q) of %q = %v, %v", tc.key, tc.credential, caller, err)
		}
	}
}

func TestHashKey(t *testing.T) {
	if got := HashKey("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("HashKey(abc) = %s", got)
	}
}

func TestEqual(t *testing.T) {
	if !Equal("abc", "abc") || !Equal("", "") || Equal("abc", "abd") || Equal("abc", "ab") || Equal("", "a") {
		t.Error("Equal is not equality")
	}
}

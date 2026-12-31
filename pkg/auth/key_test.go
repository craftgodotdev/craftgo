package auth

import (
	"errors"
	"net/http"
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

// StaticBasic accepts its pair alone and names no caller; one half may be empty, and with both empty
// it accepts nothing.
func TestStaticBasic(t *testing.T) {
	for _, tc := range []struct {
		username, password, u, p string
		ok                       bool
	}{
		{"pay", "pw", "pay", "pw", true}, {"pay", "pw", "pat", "pw", false}, {"pay", "pw", "pay", "px", false},
		{"pay", "pw", "pw", "pay", false}, {"pay", "pw", "", "", false},
		{"", "pw", "", "pw", true}, {"", "pw", "pay", "pw", false}, {"", "pw", "", "", false},
		{"pay", "", "pay", "", true}, {"pay", "", "pay", "pw", false}, {"pay", "", "", "", false},
		{"", "", "", "", false}, {"", "", "pay", "pw", false},
	} {
		caller, err := StaticBasic(tc.username, tc.password)(nil, tc.u, tc.p)
		if caller != nil || tc.ok != (err == nil) || !tc.ok && !errors.Is(err, ErrInvalid) {
			t.Errorf("StaticBasic(%q, %q) of %q, %q = %v, %v", tc.username, tc.password, tc.u, tc.p, caller, err)
		}
	}
	// "Og==" is the empty username and the empty password.
	want(t, get(t, []Requirement{Basic(StaticBasic("", ""))}, "Authorization", "Basic Og=="), http.StatusUnauthorized, unauthorized)
	want(t, get(t, []Requirement{Basic(StaticBasic("pay", "pw"))}, "Authorization", "Basic cGF5OnB3"), http.StatusOK, "nobody")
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

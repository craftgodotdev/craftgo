package auth

import (
	"fmt"
	"net/http"
	"testing"

	designauth "github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/types/auth"
)

// The project's role function is asked once per @roles, the service's first, with the names of that
// @roles, until one refuses.
func TestRolesOfEachPlace(t *testing.T) {
	const reader, writer, admin = designauth.RoleReader, designauth.RoleWriter, designauth.RoleAdmin
	type roles = []designauth.Role
	f := boot(t)
	three := []credential{apiKey, feedKey}
	for _, c := range []struct {
		name, path string
		has        roles
		beside     []credential
		passes     bool
		asked      []roles
	}{
		{"one place", "one", roles{reader}, nil, true, []roles{{reader}}},
		{"one place, another role", "one", roles{writer}, nil, false, []roles{{reader}}},
		{"one place, no role", "one", nil, nil, false, []roles{{reader}}},

		{"two places", "two", roles{reader, admin}, nil, true, []roles{{reader}, {writer, admin}}},
		{"two places, the service's alone", "two", roles{reader}, nil, false, []roles{{reader}, {writer, admin}}},
		{"two places, the method's alone", "two", roles{writer, admin}, nil, false, []roles{{reader}}},

		{"three places", "three", roles{reader, writer, admin}, three, true, []roles{{reader}, {writer}, {admin}}},
		{"three places, not the method's", "three", roles{reader, writer}, three, false, []roles{{reader}, {writer}, {admin}}},
		{"three places, not the block's", "three", roles{reader, admin}, three, false, []roles{{reader}, {writer}}},

		{"@ignoreSecurity drops the service's", "no-roles", nil, nil, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.log.Take()
			a := f.get(t, "/roles/"+c.path, append(c.beside, f.token(t, c.has...))...)
			if c.passes {
				wantCaller(t, a, "jwt:ann")
			} else {
				wantRefusal(t, a, http.StatusForbidden, forbidden)
			}
			if _, asked := f.log.Take(); fmt.Sprint(asked) != fmt.Sprint(c.asked) {
				t.Errorf("asked about %v, want %v", asked, c.asked)
			}
		})
	}
}

// The roles of a block that has @ignoreSecurity take the place of the service's.
func TestRolesOfABlockThatIgnoresTheService(t *testing.T) {
	f := boot(t)
	wantCaller(t, f.get(t, "/roles/own-block", apiKey), "apiKey:ann")
	if _, asked := f.log.Take(); fmt.Sprint(asked) != "[[writer]]" {
		t.Errorf("asked about %v, want the block's [writer]", asked)
	}
	wantRefusal(t, f.get(t, "/roles/own-block-method", apiKey), http.StatusForbidden, forbidden)
	if _, asked := f.log.Take(); fmt.Sprint(asked) != "[[writer] [reader]]" {
		t.Errorf("asked about %v, want the block's [writer], then the method's [reader]", asked)
	}
}

// Every scheme of a request passes before a role is asked about: here the caller has each role, and
// lacks the method's credential.
func TestSchemesOfEveryPlaceComeBeforeRoles(t *testing.T) {
	f := boot(t)
	admin := f.token(t, designauth.RoleReader, designauth.RoleWriter, designauth.RoleAdmin)
	wantRefusal(t, f.get(t, "/roles/one"), http.StatusUnauthorized, unauthorized, askBearer)
	wantRefusal(t, f.get(t, "/roles/three", admin, apiKey), http.StatusUnauthorized, unauthorized)
	if _, asked := f.log.Take(); len(asked) != 0 {
		t.Errorf("asked about %v for requests without a credential", asked)
	}
}

// The role function sees the caller of the alternative that passed.
func TestRolesOfTheAlternativeThatPassed(t *testing.T) {
	f := boot(t)
	const path = "/roles/either-scheme"
	wantCaller(t, f.get(t, path, f.token(t, designauth.RoleWriter)), "jwt:ann")
	wantCaller(t, f.get(t, path, apiKey), "apiKey:ann") // whose caller has the role
	wantRefusal(t, f.get(t, path, f.token(t, designauth.RoleReader)), http.StatusForbidden, forbidden)
	// A role is no part of an alternative: the token passes first, and its caller is the one asked
	// about, though the key's has the role.
	wantRefusal(t, f.get(t, path, f.token(t, designauth.RoleReader), apiKey), http.StatusForbidden, forbidden)
}

// A route whose scheme names no caller has nobody to ask about.
func TestRolesWithoutACaller(t *testing.T) {
	f := boot(t)
	wantRefusal(t, f.get(t, "/roles/no-caller", header("X-Ops-Token", opsToken)), http.StatusForbidden, forbidden)
	if _, asked := f.log.Take(); len(asked) != 0 {
		t.Errorf("asked about %v with no caller", asked)
	}
}

// The role function reads the path of the request, and its error of the design is the answer.
func TestRolesReadThePath(t *testing.T) {
	f := boot(t)
	wantCaller(t, f.get(t, "/roles/owned/ann", f.token(t)), "jwt:ann")
	wantRefusal(t, f.get(t, "/roles/owned/bob%2Fx", f.token(t)), http.StatusForbidden, `{"owner":"bob/x"}`)
}

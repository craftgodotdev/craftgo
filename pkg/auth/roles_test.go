package auth

import (
	"net/http"
	"slices"
	"testing"
)

// The role function gets the caller and the names of the line, after the schemes: a refused scheme
// leaves it unasked.
func TestRolesOf(t *testing.T) {
	var asked [][]role
	roles := RoleCheck(func(_ *http.Request, p *user, list []role) error {
		asked = append(asked, list)
		if slices.Contains(list, p.Role) {
			return nil
		}
		return ErrForbidden
	})
	bearer := Bearer(only("t", &user{ID: "s", Role: seller}))
	cases := map[string]struct {
		reqs   []Requirement
		token  string
		status int
		body   string
		asked  [][]role
	}{
		"one of the roles":        {[]Requirement{bearer, roles.Of(admin, seller)}, "t", 200, "s", [][]role{{admin, seller}}},
		"none of the roles":       {[]Requirement{bearer, roles.Of(admin)}, "t", 403, forbidden, [][]role{{admin}}},
		"two lines, both asked":   {[]Requirement{bearer, roles.Of(seller, admin), roles.Of(seller)}, "t", 200, "s", [][]role{{seller, admin}, {seller}}},
		"two lines, the first no": {[]Requirement{bearer, roles.Of(admin), roles.Of(seller)}, "t", 403, forbidden, [][]role{{admin}}},
		"a refused scheme":        {[]Requirement{bearer, roles.Of(seller)}, "x", 401, unauthorized, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			asked = nil
			want(t, get(t, tc.reqs, "Authorization", "Bearer "+tc.token), tc.status, tc.body)
			if !slices.EqualFunc(asked, tc.asked, slices.Equal[[]role]) {
				t.Errorf("asked about %v, want %v", asked, tc.asked)
			}
		})
	}
}

// RoleCheck refuses a request without a caller of its type, and does not ask.
func TestRoleCheckNeedsACaller(t *testing.T) {
	roles := RoleCheck(func(*http.Request, *user, []role) error {
		t.Error("asked without a caller")
		return nil
	})
	var none *user
	for name, caller := range map[string]any{"none": nil, "a nil pointer": none, "of another type": "u1"} {
		t.Run(name, func(t *testing.T) {
			rec := get(t, []Requirement{Header("A", only("1", caller)), roles.Of(admin)}, "A", "1")
			want(t, rec, http.StatusForbidden, forbidden)
		})
	}
}

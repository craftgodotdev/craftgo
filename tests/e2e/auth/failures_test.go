package auth

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/pkg/auth"
	"github.com/craftgodotdev/craftgo/pkg/log"

	"github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/security"
)

// An error of the design a verifier returns reaches the client with its own status, headers and body,
// the challenge added when it is a 401.
func TestAVerifiersOwnError(t *testing.T) {
	f := boot(t)
	throttled := header("X-Api-Key", "throttled")
	wantRefusal(t, f.get(t, "/schemes/opaque", bearer("revoked")), http.StatusUnauthorized, `{"code":"TOKEN_REVOKED","message":"Unauthorized"}`, badBearer)

	for _, path := range []string{"/schemes/header", "/alternatives/either"} {
		a := f.get(t, path, throttled)
		wantRefusal(t, a, http.StatusTooManyRequests, `{"key":"throttled"}`)
		if got := a.header.Get("Retry-After"); got != "30" {
			t.Errorf("%s: Retry-After = %q, want 30", path, got)
		}
	}
	// Another way in still opens, and the first refusal of several is the answer.
	wantCaller(t, f.get(t, "/alternatives/either", throttled, f.token(t)), "jwt:ann")
	wantRefusal(t, f.get(t, "/alternatives/either", throttled, bearer("guess")), http.StatusUnauthorized, unauthorized, badBearer)
}

// An error with no status is a 500 that keeps its text off the wire, and never lets a request
// through.
func TestAVerifiersUnknownError(t *testing.T) {
	was := log.Default()
	log.SetDefault(log.Discard())
	t.Cleanup(func() { log.SetDefault(was) })
	f := boot(t)
	wantRefusal(t, f.get(t, "/schemes/opaque", bearer("outage")), http.StatusInternalServerError, `{"message":"internal server error"}`)
}

// unread fails the test when the request's body is read.
type unread struct{ t *testing.T }

func (b unread) Read([]byte) (int, error) {
	b.t.Error("the body of a refused request was read")
	return 0, io.EOF
}

// The guard answers ahead of the body: nothing reads, limits or validates that of a refused request.
func TestARefusedRequestKeepsItsBody(t *testing.T) {
	f := boot(t)
	for _, c := range []struct {
		body   string
		status int
		holds  string // part of the answer to an accepted request
	}{
		{`{"text":"a note"}`, http.StatusCreated, `{"text":"a note"}`},
		{`{"text":"x"}`, http.StatusBadRequest, "text"},
		{`{`, http.StatusBadRequest, "message"},
	} {
		wantRefusal(t, f.do(t, http.MethodPost, "/bodies", c.body), http.StatusUnauthorized, unauthorized, askBearer)
		if a := f.do(t, http.MethodPost, "/bodies", c.body, f.token(t)); a.status != c.status || !strings.Contains(a.body, c.holds) {
			t.Errorf("%s with a token: %d %s, want %d with %q", c.body, a.status, a.body, c.status, c.holds)
		}
	}

	// The size limit of the route holds its guard too, and refuses a body by its declared length.
	tooLarge := `{"text":"` + strings.Repeat("x", 64) + `"}`
	if a := f.do(t, http.MethodPost, "/bodies", tooLarge); a.status != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the limit answered %d %s, want 413", a.status, a.body)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/bodies", unread{t})
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("answered %d, want 401", rec.Code)
	}
}

// auth.SetHandleFailure renders each refusal of a guard, with the challenge already set and the
// caller of a 403 on the context; nil restores the default.
func TestSetHandleFailure(t *testing.T) {
	f := boot(t)
	t.Cleanup(func() { auth.SetHandleFailure(nil) })
	auth.SetHandleFailure(func(w http.ResponseWriter, r *http.Request, err error) {
		who := security.Who(r.Context())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTeapot)
		fmt.Fprintf(w, `{"via":%q,"missing":%t,"forbidden":%t}`, who.Via, errors.Is(err, auth.ErrMissing), errors.Is(err, auth.ErrForbidden))
	})
	wantRefusal(t, f.get(t, "/schemes/jwt"), http.StatusTeapot, `{"via":"none","missing":true,"forbidden":false}`, askBearer)
	wantRefusal(t, f.get(t, "/roles/one", f.token(t)), http.StatusTeapot, `{"via":"jwt","missing":false,"forbidden":true}`)
	wantCaller(t, f.get(t, "/schemes/jwt", f.token(t)), "jwt:ann")

	auth.SetHandleFailure(nil)
	wantRefusal(t, f.get(t, "/schemes/jwt"), http.StatusUnauthorized, unauthorized, askBearer)
}

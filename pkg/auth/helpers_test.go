package auth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// role is the enum of a design's roles.
type role string

const (
	admin  role = "admin"
	seller role = "seller"
)

// user is the caller the test verifiers name.
type user struct {
	ID   string
	Role role
}

// observeLogs points log.Default at an observer until the test ends.
func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.InfoLevel)
	prev := log.Default()
	log.SetDefault(log.NewZap(zap.New(core)))
	t.Cleanup(func() { log.SetDefault(prev) })
	return logs
}

// only returns a Verifier that accepts credential alone, naming caller.
func only(credential string, caller any) Verifier {
	return func(_ *http.Request, got string) (any, error) {
		if got != credential {
			return nil, ErrInvalid
		}
		return caller, nil
	}
}

// refuses returns a Verifier that answers every credential with err.
func refuses(err error) Verifier {
	return func(*http.Request, string) (any, error) { return nil, err }
}

// whoami writes the ID of the request's caller, or "nobody".
func whoami(w http.ResponseWriter, r *http.Request) {
	id := "nobody"
	if u, ok := PrincipalFrom[*user](r.Context()); ok {
		id = u.ID
	}
	_, _ = io.WriteString(w, id)
}

// get asks a server whose one route is [whoami] behind Require(reqs...), sending header, pairs of a
// name and a value.
func get(t *testing.T, reqs []Requirement, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	s := server.New(nil)
	s.Handle("GET /x", http.HandlerFunc(whoami), Require(reqs...))
	r := httptest.NewRequest(http.MethodGet, "/x?key=q1", nil)
	for i := 0; i < len(header); i += 2 {
		r.Header.Add(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

// want fails t unless rec answers status and body, blanks around the body aside.
func want(t *testing.T, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Errorf("got %d %s, want %d %s", rec.Code, got, status, body)
	}
}

// The bodies of the default failure handler.
const (
	unauthorized = `{"message":"unauthorized"}`
	forbidden    = `{"message":"forbidden"}`
	internal     = `{"message":"internal server error"}`
)

// Package auth runs the guards craftgo generated for ./design, in process.
package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/craftgodotdev/craftgo/pkg/auth"
	"github.com/craftgodotdev/craftgo/pkg/server"

	"github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/middleware"
	"github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/security"
	designauth "github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/types/auth"
	"github.com/craftgodotdev/craftgo/tests/e2e/auth/internal/wiring"
	"github.com/craftgodotdev/craftgo/tests/e2e/auth/svccontext"
)

// The bodies and the challenges of the guard's own refusals.
const (
	unauthorized = `{"message":"unauthorized"}`
	forbidden    = `{"message":"forbidden"}`

	askBearer   = `Bearer`
	badBearer   = `Bearer error="invalid_token"`
	staleBearer = `Bearer error="invalid_token", error_description="the token expired"`
	askBasic    = `Basic realm="api", charset="UTF-8"`
	opsToken    = "ops-token"
)

// fixture is the design's server, the key its tokens are signed with, the issuer of the sso ones and
// the log of its checks.
type fixture struct {
	handler http.Handler
	ts      *httptest.Server
	jwt     *auth.JWT
	sso     *issuer
	log     *security.Log
}

// wiredContext returns a service context with every check the design needs assigned, as
// wiring.Register requires, and a fixture of what they are made of, which serves nothing yet.
func wiredContext(t *testing.T) (*svccontext.ServiceContext, *fixture) {
	t.Helper()
	sso := newIssuer(t)
	newJWT := func(cfg auth.JWTConfig) *auth.JWT {
		jwt, err := auth.NewJWT(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return jwt
	}
	jwt := newJWT(auth.JWTConfig{Secret: strings.Repeat("s", 32), Issuer: "e2e"})
	log := &security.Log{}
	svc := &svccontext.ServiceContext{}
	svc.Trace = middleware.NewTraceMiddleware()
	svc.Security = svccontext.Security{
		APIKey:  security.NewAPIKeySecurity(log),
		Basic:   security.NewBasicSecurity(log),
		FeedKey: security.NewFeedKeySecurity(log),
		Github:  security.NewGithubSecurity(log),
		Jwt:     security.NewJwtSecurity(jwt, log),
		Opaque:  security.NewOpaqueSecurity(log),
		Ops:     security.NewOpsSecurity(opsToken),
		Session: security.NewSessionSecurity(log),
		Sso:     security.NewSsoSecurity(newJWT(auth.JWTConfig{OpenIDConnectURL: sso.url + discoveryPath, Audience: ssoAudience}), log),
		Roles:   security.NewRoles(log),
	}
	return svc, &fixture{jwt: jwt, sso: sso, log: log}
}

// boot serves the generated wiring.
func boot(t *testing.T) *fixture {
	t.Helper()
	svc, f := wiredContext(t)
	srv := server.New(svc)
	if _, err := wiring.Register(context.Background(), srv, svc); err != nil {
		t.Fatal(err)
	}
	f.handler = srv.Handler()
	f.ts = httptest.NewServer(f.handler)
	t.Cleanup(f.ts.Close)
	return f
}

// credential puts one credential on a request.
type credential func(r *http.Request)

func bearer(token string) credential {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func basic(username, password string) credential {
	return func(r *http.Request) { r.SetBasicAuth(username, password) }
}

func header(name, value string) credential {
	return func(r *http.Request) { r.Header.Set(name, value) }
}

func query(name, value string) credential {
	return func(r *http.Request) {
		q := r.URL.Query()
		q.Set(name, value)
		r.URL.RawQuery = q.Encode()
	}
}

func cookie(name, value string) credential {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: name, Value: value}) }
}

// The credential each scheme whose tokens are no JWT accepts.
var (
	apiKey    = header("X-Api-Key", "api-key")
	badAPIKey = header("X-Api-Key", "guess")
	feedKey   = query("key", "feed-key")
	session   = cookie("sid", "session-id")
	password  = basic("ann", "password")
)

// token signs a JWT of Ann with roles.
func (f *fixture) token(t *testing.T, roles ...designauth.Role) credential {
	t.Helper()
	return f.sign(t, auth.Claims{Subject: "ann", Extra: map[string]any{"roles": roles}})
}

func (f *fixture) sign(t *testing.T, c auth.Claims) credential {
	t.Helper()
	token, _, err := f.jwt.Sign(c)
	if err != nil {
		t.Fatal(err)
	}
	return bearer(token)
}

// expired signs a JWT of Ann that ran out a minute ago.
func (f *fixture) expired(t *testing.T) credential {
	t.Helper()
	return f.sign(t, auth.Claims{Subject: "ann", ExpiresAt: time.Now().Add(-time.Minute)})
}

// answer is a response with its body read.
type answer struct {
	status int
	header http.Header
	body   string
}

// do sends method path under /api with creds, and a JSON body unless it is "".
func (f *fixture) do(t *testing.T, method, path, body string, creds ...credential) answer {
	t.Helper()
	req, err := http.NewRequest(method, f.ts.URL+"/api"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range creds {
		c(req)
	}
	resp, err := f.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header, strings.TrimSpace(string(got))}
}

func (f *fixture) get(t *testing.T, path string, creds ...credential) answer {
	t.Helper()
	return f.do(t, http.MethodGet, path, "", creds...)
}

// wantCaller checks that a went through, with who, as `via:id`, on the context of the route's
// middleware and of its handler.
func wantCaller(t *testing.T, a answer, who string) {
	t.Helper()
	via, id, _ := strings.Cut(who, ":")
	if want := `{"id":"` + id + `","via":"` + via + `"}`; a.status != http.StatusOK || a.body != want {
		t.Errorf("the handler answered %d %s, want 200 %s", a.status, a.body, want)
	}
	if got := a.header.Get("X-Trace-Caller"); got != who {
		t.Errorf("the middleware saw %q, want %q", got, who)
	}
}

// wantRefusal checks that the guard refused a with status and body, asked for challenges and did not
// run the route's middleware.
func wantRefusal(t *testing.T, a answer, status int, body string, challenges ...string) {
	t.Helper()
	if a.status != status || a.body != body {
		t.Errorf("answered %d %s, want %d %s", a.status, a.body, status, body)
	}
	if got := a.header.Values("WWW-Authenticate"); !slices.Equal(got, challenges) {
		t.Errorf("WWW-Authenticate = %q, want %q", got, challenges)
	}
	if ct := a.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want JSON", ct)
	}
	if got, ran := a.header["X-Trace-Caller"]; ran {
		t.Errorf("the middleware of a refused request ran, and saw %q", got)
	}
}

// wantChecks checks the schemes whose verifier ran since the last call.
func (f *fixture) wantChecks(t *testing.T, want ...string) {
	t.Helper()
	if got, _ := f.log.Take(); !slices.Equal(got, want) {
		t.Errorf("the verifiers of %q ran, want %q", got, want)
	}
}

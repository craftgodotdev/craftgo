package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/craftgodotdev/craftgo/pkg/auth"
	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"

	"github.com/craftgodotdev/craftgo/example/auth/config"
	"github.com/craftgodotdev/craftgo/example/auth/internal/middleware"
	"github.com/craftgodotdev/craftgo/example/auth/internal/security"
	"github.com/craftgodotdev/craftgo/example/auth/internal/wiring"
	"github.com/craftgodotdev/craftgo/example/auth/svccontext"
)

// boot serves the generated wiring under config/config.yaml, assigned the way main.go assigns it.
func boot(t *testing.T) *httptest.Server {
	t.Helper()
	cfg, err := config.Load(config.Path())
	if err != nil {
		t.Fatal(err)
	}
	was := log.Default()
	log.SetDefault(log.Discard())
	t.Cleanup(func() { log.SetDefault(was) })

	svc := svccontext.NewServiceContext(cfg)
	svc.Audit = middleware.NewAuditMiddleware()
	jwt, err := auth.NewJWT(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	svc.JWT = jwt
	svc.Security.Bearer = security.NewBearerSecurity(jwt)
	svc.Security.OpsToken = security.NewOpsTokenSecurity(cfg.Ops.Token)
	svc.Security.PartnerKey = security.NewPartnerKeySecurity(svc.Store)
	svc.Security.Provider = security.NewProviderSecurity(cfg.Provider.Username, cfg.Provider.Password)
	svc.Security.Roles = security.NewRoles()

	srv := server.New(svc)
	shutdown, err := wiring.Register(context.Background(), srv, svc)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = shutdown(context.Background())
	})
	return ts
}

// call sends body, "" for none, with the headers given as name, value pairs, and returns the status
// and the body.
func call(t *testing.T, ts *httptest.Server, method, path, body string, headers ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, strings.TrimSpace(string(got))
}

// login signs in and returns the Authorization header of the user.
func login(t *testing.T, ts *httptest.Server, email, password string) string {
	t.Helper()
	start := time.Now().Unix()
	status, body := call(t, ts, "POST", "/api/account/login", `{"email":"`+email+`","password":"`+password+`"}`)
	took := int(time.Now().Unix() - start)
	var tokens struct {
		AccessToken string
		ExpiresIn   int
	}
	if err := json.Unmarshal([]byte(body), &tokens); err != nil || status != http.StatusCreated {
		t.Fatalf("login of %s = %d %s", email, status, body)
	}
	if tokens.ExpiresIn < 900-took || tokens.ExpiresIn > 900 {
		t.Errorf("expiresIn = %d, want the 15 minutes of config.yaml", tokens.ExpiresIn)
	}
	return "Bearer " + tokens.AccessToken
}

// TestShop runs the story of README.md.
func TestShop(t *testing.T) {
	ts := boot(t)
	seller := login(t, ts, "sam@shop.test", "seller-password")
	admin := login(t, ts, "ada@shop.test", "admin-password")

	const unauthorized, forbidden = `{"message":"unauthorized"}`, `{"message":"forbidden"}`
	const partnerKey, opsToken = "acme-key-1f6b0c52", "example-ops-token"
	provider := "Basic cHJvdmlkZXI6ZXhhbXBsZS1wcm92aWRlci1wYXNzd29yZA==" // provider:example-provider-password

	for _, step := range []struct {
		name, method, path, body string
		headers                  []string
		status                   int
		want                     string
	}{
		{"a wrong password", "POST", "/api/account/login", `{"email":"sam@shop.test","password":"admin-password"}`,
			nil, 401, `{"code":"INVALID_CREDENTIALS","message":"Unauthorized"}`},
		{"an unknown email", "POST", "/api/account/login", `{"email":"eve@shop.test","password":"admin-password"}`,
			nil, 401, `{"code":"INVALID_CREDENTIALS","message":"Unauthorized"}`},

		{"a guarded route", "GET", "/api/account/me", "", []string{"Authorization", seller}, 200, `{"id":"sam","email":"sam@shop.test","role":"seller"}`},
		{"without a token", "GET", "/api/account/me", "", nil, 401, unauthorized},
		{"a role that is not listed", "GET", "/api/reports/sales", "", []string{"Authorization", seller}, 403, forbidden},

		{"an order of the seller", "POST", "/api/orders", `{"sku":"mug","quantity":2}`, []string{"Authorization", seller},
			201, `{"id":"1","sku":"mug","quantity":2,"status":"placed","placedBy":"sam"}`},
		{"an order of the partner", "POST", "/api/orders", `{"sku":"mug","quantity":3}`, []string{"X-Partner-Key", partnerKey},
			201, `{"id":"2","sku":"mug","quantity":3,"status":"placed","placedBy":"partner:acme"}`},
		{"a key nobody has", "POST", "/api/orders", `{"sku":"mug","quantity":3}`, []string{"X-Partner-Key", "guess"}, 401, unauthorized},
		{"an admin places no orders", "POST", "/api/orders", `{"sku":"mug","quantity":3}`, []string{"Authorization", admin}, 403, forbidden},
		{"the orders of the caller", "GET", "/api/orders/mine", "", []string{"Authorization", seller},
			200, `{"items":[{"id":"1","sku":"mug","quantity":2,"status":"placed","placedBy":"sam"}]}`},
		{"a partner's key where a token is asked for", "GET", "/api/orders/mine", "", []string{"X-Partner-Key", partnerKey}, 401, unauthorized},

		{"the payment provider", "POST", "/api/webhooks/payment", `{"orderId":"1","paid":true}`, []string{"Authorization", provider}, 201, `{"ok":true}`},
		{"someone else", "POST", "/api/webhooks/payment", `{"orderId":"1","paid":true}`, []string{"Authorization", seller}, 401, unauthorized},
		{"tracking is public", "GET", "/api/orders/1/track", "", nil, 200, `{"id":"1","status":"paid"}`},
		{"a refund by the seller", "POST", "/api/orders/1/refund", "", []string{"Authorization", seller},
			201, `{"id":"1","sku":"mug","quantity":2,"status":"refunded","placedBy":"sam"}`},

		{"the report of the admin", "GET", "/api/reports/sales", "", []string{"Authorization", admin}, 200, `{"orders":2,"items":5}`},
		{"a token without the operations token", "DELETE", "/api/orders/1", "", []string{"Authorization", admin}, 401, unauthorized},
		{"the operations token without a token", "DELETE", "/api/orders/1", "", []string{"X-Ops-Token", opsToken}, 401, unauthorized},
		{"both, by a seller", "DELETE", "/api/orders/1", "", []string{"Authorization", seller, "X-Ops-Token", opsToken}, 403, forbidden},
		{"both, by an admin", "DELETE", "/api/orders/1", "", []string{"Authorization", admin, "X-Ops-Token", opsToken}, 204, ""},
		{"the deleted order", "GET", "/api/orders/1/track", "", nil, 404, `{"code":"ORDER_NOT_FOUND","message":"Not found"}`},
	} {
		status, body := call(t, ts, step.method, step.path, step.body, step.headers...)
		if status != step.status || body != step.want {
			t.Errorf("%s: %s %s = %d %s, want %d %s", step.name, step.method, step.path, status, body, step.status, step.want)
		}
	}
}

// auditLines collects what the Audit middleware logs.
type auditLines struct {
	log.Logger
	got *[]string
}

func (l auditLines) WithContext(context.Context) log.Logger { return l }

func (l auditLines) Info(msg string, fields ...log.Field) {
	if msg == "audit" {
		*l.got = append(*l.got, fmt.Sprint(fields))
	}
}

// The guard runs ahead of Audit, which finds the caller and never sees a refused request.
func TestAuditNamesTheCaller(t *testing.T) {
	ts := boot(t)
	var got []string
	log.SetDefault(auditLines{log.Discard(), &got})

	call(t, ts, "GET", "/api/orders/mine", "", "Authorization", login(t, ts, "sam@shop.test", "seller-password"))
	call(t, ts, "GET", "/api/orders/mine", "")
	call(t, ts, "GET", "/api/orders/1/track", "")

	want := []string{"[{who sam} {route GET /api/orders/mine}]", "[{who anonymous} {route GET /api/orders/{id}/track}]"}
	if !slices.Equal(got, want) {
		t.Errorf("audit lines = %q, want %q", got, want)
	}
}

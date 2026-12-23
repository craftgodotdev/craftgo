package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// readOf returns the resources/read of uri, which goes in a header too, escaped as any value may be.
func readOf(ctx context.Context, url, version, uri string) *http.Request {
	r := message(ctx, url, version, "resources/read", "1", map[string]any{"uri": uri})
	if version == v2026 {
		r.Header.Set("Mcp-Name", "=?base64?"+base64.StdEncoding.EncodeToString([]byte(uri))+"?=")
	}
	return r
}

// What the handler of a resource writes is its text: of a text type the string, of any other the JSON.
func TestTextOfAResource(t *testing.T) {
	object := returning(map[string]string{"note": `<b> & "7"`})
	for name, tc := range map[string]struct {
		mimeType string
		h        http.HandlerFunc
		text     string
	}{
		"an object":                 {"application/json", object, `{"note":"<b> & \"7\""}`},
		"a string as JSON":          {"application/json", returning("<b> & \"7\""), `"<b> & \"7\""`},
		"an empty string as JSON":   {"application/json", returning(""), `""`},
		"a string of no type":       {"", returning("<b> & \"7\""), `"<b> & \"7\""`},
		"a string":                  {"text/plain", returning("<b> & \"7\"\n"), "<b> & \"7\"\n"},
		"an empty string":           {"text/markdown", returning(""), ""},
		"text a middleware answers": {"text/plain", answering(200, "ready\n"), "ready"},
	} {
		block, _ := serveMembers(t, server.New(nil), Resource{Name: "note", URI: "shop://notes/{id}", MIMEType: tc.mimeType, Handler: tc.h})
		want := map[string]any{"uri": "shop://notes/7", "text": tc.text}
		if tc.mimeType != "" {
			want["mimeType"] = tc.mimeType
		}
		for _, version := range versions {
			_, body := send(t, readOf(t.Context(), block, version, "shop://notes/7"))
			var answer struct {
				Result struct {
					CacheScope string
					Contents   []map[string]any
				}
			}
			if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Result.CacheScope != "private" || fmt.Sprint(answer.Result.Contents) != fmt.Sprint([]map[string]any{want}) {
				t.Errorf("%s, %s: answered %s, want %v for one user's cache", name, version, body, want)
			}
		}
	}
}

// A URI is read from the resource whose path net/http would pick for it, which gets the values of its
// variables without their escapes. Any other is not found, as is one whose handler answers a 404.
func TestReads(t *testing.T) {
	var ran string
	var members []Member
	for name, uri := range map[string]string{
		"catalog":  "shop://catalog",
		"product":  "shop://products/{id}",
		"featured": "shop://products/featured",
		"order":    "shop://users/{id}/orders/{order}",
		// By their spelling, "~" sorts behind "{".
		"mine": "shop://users/~me/orders/{order}",
		"faq":  "help-desk.v2://products/{id}",
	} {
		members = append(members, Resource{Name: name, URI: uri, MIMEType: "text/plain", Hidden: name == "faq", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.PathValue("id") == "gone" {
				answering(http.StatusNotFound, "no such product")(w, r)
				return
			}
			ran = name
			returning(fmt.Sprintf("%s %q %q", name, r.PathValue("id"), r.PathValue("order")))(w, r)
		})})
	}
	block, _ := serveMembers(t, server.New(nil), members...)
	cs := dial(t, block)
	for uri, want := range map[string]string{
		"shop://catalog":               `catalog "" ""`,
		"shop://products/7":            `product "7" ""`,
		"shop://products/featured":     `featured "" ""`,
		"shop://users/7/orders/8":      `order "7" "8"`,
		"shop://users/~me/orders/8":    `mine "" "8"`,
		"help-desk.v2://products/7":    `faq "7" ""`,
		"shop://products/a%2Fb":        `product "a/b" ""`,
		"shop://products/a%20b%25":     `product "a b%" ""`,
		"shop://products/a b":          `product "a b" ""`,
		"shop://products/caf%C3%A9":    `product "café" ""`,
		"shop://products/café":         `product "café" ""`,
		"shop://products/café%2F\"7\"": `product "café/\"7\"" ""`,
		"shop://products/a:b@c;d=e+f":  `product "a:b@c;d=e+f" ""`,
		"shop://products/%3Fa%23b":     `product "?a#b" ""`,

		"shop://products/gone":  "",
		"shop://products":       "",
		"shop://products/":      "",
		"shop://products/..":    "",
		"shop://products/./7":   "",
		"shop://products//7":    "",
		"shop://products/7/":    "",
		"shop://products/7/8":   "",
		"shop://catalog/":       "",
		"shop://products/7?a=b": "",
		"shop://products/7#a":   "",
		"shop://products/%zz":   "",
		"shop://nothing":        "",
		"shop:/products/7":      "",
		"shop:///products/7":    "",
		"shop://":               "",
		"desk://products/7":     "",
		"products/7":            "",
		"":                      "",
	} {
		for _, version := range versions {
			ran = ""
			_, body := send(t, readOf(t.Context(), block, version, uri))
			var answer struct {
				Result struct{ Contents []sdk.ResourceContents }
				Error  struct {
					Code    int
					Message string
					Data    struct{ URI *string }
				}
			}
			if err := json.Unmarshal([]byte(body), &answer); err != nil {
				t.Fatalf("%q, %s: answered %s", uri, version, body)
			}
			if want == "" {
				if e := answer.Error; e.Code != -32602 || e.Message != "Resource not found" || e.Data.URI == nil || *e.Data.URI != uri || ran != "" {
					t.Errorf("%q, %s: answered %s after %q ran, want it not found", uri, version, body, ran)
				}
				continue
			}
			if c := answer.Result.Contents; len(c) != 1 || c[0].URI != uri || c[0].Text != want {
				t.Errorf("%q, %s: answered %s, want %s", uri, version, body, want)
			}
		}
		res, err := cs.ReadResource(t.Context(), &sdk.ReadResourceParams{URI: uri})
		if (err == nil) != (want != "") || err == nil && res.Contents[0].Text != want {
			t.Errorf("%q: the SDK's client got %+v, %v, want %s", uri, res, err, want)
		}
	}
}

// The variables of a resource come beside those of the block's path, and before one of the same name.
func TestResourceGetsItsVariables(t *testing.T) {
	var got []string
	srv := server.New(nil)
	srv.Handle("POST /{shop}/{id}/mcp", Handler(srv, Info{Name: "shop", Version: "1"}, Resource{Name: "product", URI: "shop://products/{id}/{size}", Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = append(got, r.PathValue("shop"), r.PathValue("id"), r.PathValue("size"))
	})}), func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)
			got = append(got, r.PathValue("id"), r.PathValue("size"))
		})
	})
	for _, version := range versions {
		got = nil
		srv.Handler().ServeHTTP(httptest.NewRecorder(), readOf(t.Context(), "http://x/north/1/mcp", version, "shop://products/7/XL"))
		if want := []string{"north", "7", "XL", "1", ""}; fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: the resource and then the block have %q, want %q", version, got, want)
		}
	}
}

// The URL of a read has the resource's URI beside the block's own query, for a middleware that keeps
// answers by it, as a cache does.
func TestURLOfARead(t *testing.T) {
	var got url.Values
	var target string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, target = r.URL.Query(), r.RequestURI
		returning("")(w, r)
	})
	block, _ := serveMembers(t, server.New(nil), Resource{Name: "product", URI: "shop://products/{id}", Handler: h}, Resource{Name: "catalog", URI: "shop://catalog", Handler: h})
	for _, uri := range []string{"shop://products/7", "shop://products/8&uri=9", "shop://catalog"} {
		for _, version := range versions {
			got = nil
			_, body := send(t, readOf(t.Context(), block+"?token=t&uri=x", version, uri))
			if want := (url.Values{"token": {"t"}, "uri": {uri}}); !reflect.DeepEqual(got, want) || target != "/mcp/shop?"+want.Encode() {
				t.Errorf("%s, %s: got %q of %s, want %q; answered %s", uri, version, got, target, want, body)
			}
		}
	}
}

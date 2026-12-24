package golang

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/config"
)

// genBlocks writes the routes of the design sources, each tool's schema naming the tool, and
// returns the project root.
func genBlocks(t *testing.T, cfg *config.Config, sources ...string) string {
	t.Helper()
	proj, root := analyzeProject(t, sources...), t.TempDir()
	schemas := map[*ast.Method]ClientDoc{}
	for s := range projectSegments(proj, cfg.Output.FileCase) {
		for m := range s.methods() {
			schemas[m] = ClientDoc{InputSchema: `{"title":"` + m.Name + `"}`, FormSchema: `{"title":"` + m.Name + ` form"}`}
			if m.Verb == ast.VerbPrompt && m.Request != nil {
				schemas[m] = ClientDoc{Arguments: []Argument{{Name: "occasion", Description: "For \"what\".\n\nDefault: tea", Required: true}, {Name: "budget"}}}
			}
		}
	}
	for _, name := range proj.PackageNames() {
		if err := generateRoutes(proj.Packages[name], cfg, root, buildProjectResolver(proj, cfg, name), schemas); err != nil {
			t.Fatal(err)
		}
	}
	if err := generateProjectRoutesUmbrella(proj, cfg, root); err != nil {
		t.Fatal(err)
	}
	return root
}

// The routes file of an mcp block matches its golden: one route, and of each tool what the design
// says, but for a `//` comment.
func TestGenerateMCPRoute(t *testing.T) {
	root := genBlocks(t, sampleConfig(), `package shop

middleware SignedIn
middleware Audit
middleware Limit

type ParcelReq {
	@doc("Parcel id.")
	parcel string
}

@doc("Ask for the number on the shipping mail.")
error NotFound ParcelMissing

// The block is for the shop's own AI.
@doc(`+"`"+`
Shopping for the signed-in customer.
Look a product up first.
`+"`"+`)
@prefix("/ai")
@middlewares(SignedIn)
mcp Assistant {
	// The API of the carrier is slow.
	@doc("Where a parcel is now.")
	@summary("Parcel status")
	@errors(shared.Busy, ParcelMissing)
	@middlewares(SignedIn, Audit)
	@readOnly
	@closedWorld
	@timeout(5s)
	tool TrackParcel { request ParcelReq }

	@doc(" Say \"open\". ")
	@summary(" ")
	@middlewares(SignedIn)
	tool ListSKUs {}
}

@group("v2")
@middlewares(shop.Limit)
@deprecated("Use track_parcel.")
extend mcp Assistant {
	@doc("Where a parcel was.")
	@middlewares(Audit, Limit)
	@additive
	@idempotent
	@hidden
	tool FindParcel { request ParcelReq }
}`, `package shared
@doc("Try again in a minute.")
error Conflict Busy`)
	src := readGen(t, root, "internal/routes/assistant/routes.go")
	mustParseGo(t, src)
	expectGolden(t, "routes-assistant.go", src)
}

// The routes file of a block with every kind of member matches its golden: the members keep the order
// of the design, a tool that asks with a form has the schema of the form, a prompt its arguments, and
// a resource its URI and the type of its text.
func TestGenerateMCPMembers(t *testing.T) {
	root := genBlocks(t, sampleConfig(), `package shop

middleware SignedIn
middleware Audit

type OrderReq { id string }
type GiftReq { occasion string  budget int? }
type ProductReq { id string }

@doc("Help with orders.")
@middlewares(SignedIn)
@closedWorld
mcp Concierge {
	@doc("Give money back.")
	@timeout(30s)
	tool RefundOrder {
		response shared.Order
		ask      shared.Form
		request  OrderReq
	}

	@doc("Ideas for a gift.")
	@summary("Gift ideas")
	@middlewares(Audit)
	prompt GiftIdeas { request GiftReq  response shared.Text }

	@doc("A product of the shop.")
	@summary("Product")
	@middlewares(Audit)
	@timeout(2s)
	resource ProductPage /products/{id} { request ProductReq  response shared.Order }

	@doc("Look an order up.")
	@readOnly
	tool FindOrder { request OrderReq  response shared.Order }
}

@group("orders")
@middlewares(Audit)
@idempotent
extend mcp Concierge {
	@doc("Cancel an order.")
	@hidden
	tool CancelOrder { ask shared.Form }

	@doc("A thank-you note.")
	@hidden
	@timeout(5s)
	prompt ThankYou { response shared.Text }

	@doc("The rules of the house.")
	@hidden
	resource HouseRules { response shared.Text }
}`, `package shared
scalar Text string
type Form { reason string }
type Order { id string }`)
	src := readGen(t, root, "internal/routes/concierge/routes.go")
	mustParseGo(t, src)
	expectGolden(t, "routes-concierge.go", src)
}

// A resource's URI has the block's name for its scheme and the resource's own path, which no
// @prefix is part of; its text is plain for a string scalar and a string enum, and JSON for any other.
func TestMCPResourceURIAndMIMEType(t *testing.T) {
	const decls = `package shop
scalar Text string
scalar Cents int64
scalar Blob bytes
enum Mood { Good  Bad }
enum Level { Low = 1 }
type Page<T> { items T[] }
type Of { id string  line uint8 }
@prefix("/mcp/{tenant}")
@doc("Shopping.")
mcp ShopDesk { @doc("d") resource `
	for member, want := range map[string][2]string{
		"HouseRules { response Text }":                {"shop-desk://house-rules", "text/plain"},
		"Rules /house/rules { response Mood }":        {"shop-desk://house/rules", "text/plain"},
		"Rules { response shared.Note }":              {"shop-desk://rules", "text/plain"},
		"Rules { response Cents }":                    {"shop-desk://rules", "application/json"},
		"Rules { response Blob }":                     {"shop-desk://rules", "application/json"},
		"Rules { response Level }":                    {"shop-desk://rules", "application/json"},
		"Rules { response Page<Text> }":               {"shop-desk://rules", "application/json"},
		"L /o/{id}/{line} { request Of response Of }": {"shop-desk://o/{id}/{line}", "application/json"},
	} {
		root := genBlocks(t, sampleConfig(), decls+member+" }", "package shared\nscalar Note string")
		src := readGen(t, root, "internal/routes/shop-desk/routes.go")
		mustParseGo(t, src)
		mustContainAll(t, src, `URI:         "`+want[0]+`",`, `MIMEType:    "`+want[1]+`",`)
	}
}

// The handler of a prompt reads the arguments as a GET's reads its query, that of a resource the
// variables of its URI as path values; each is called what clients call it, and its logic stub is a
// method's.
func TestGenerateMCPHandlers(t *testing.T) {
	proj, root := analyzeProject(t, `package shop
scalar Text string
type GiftReq { occasion string  budget int? }
@doc("Shopping.")
mcp Desk {
	@doc("Ideas for a gift.")
	prompt GiftIdeas { request GiftReq  response Text }
	@doc("Give money back.")
	tool RefundOrder { ask GiftReq }
	@doc("A gift.")
	resource GiftPage /gifts/{no} { request GiftPageReq  response Text }
}
type GiftPageReq { no uint8 }`), t.TempDir()
	if err := Generate(proj, nil, sampleConfig(), root, nil); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string][]string{
		"internal/transport/desk/gift-ideas.go": {
			"// Ideas for a gift.\n//\n// GiftIdeas returns the handler of prompt gift_ideas.\nfunc GiftIdeas(",
			`_q := r.URL.Query()`,
			`req.Occasion = _q.Get("occasion")`,
			`server.WriteResponse(w, r, http.StatusOK, resp)`,
		},
		"internal/service/desk/gift-ideas.go": {
			"// GiftIdeas implements Desk.GiftIdeas.\nfunc (l *GiftIdeasService) GiftIdeas(req *types.GiftReq) (*types.Text, error) {",
		},
		"internal/transport/desk/gift-page.go": {
			"// A gift.\n//\n// GiftPage returns the handler of resource gift_page.\nfunc GiftPage(",
			`"no", "uint8", r.PathValue("no"), &req.No,`,
			`server.WriteResponse(w, r, http.StatusOK, resp)`,
		},
		"internal/service/desk/gift-page.go": {
			"// GiftPage implements Desk.GiftPage.\nfunc (l *GiftPageService) GiftPage(req *types.GiftPageReq) (*types.Text, error) {",
		},
		"internal/transport/desk/refund-order.go": {"// RefundOrder returns the handler of tool refund_order.\n"},
		"internal/service/desk/refund-order.go":   {"func (l *RefundOrderService) RefundOrder() error {"},
	} {
		src := readGen(t, root, file)
		mustParseGo(t, src)
		mustContainAll(t, src, want...)
	}
}

// A block has one routes file, in the directory of its first tool, for the tools of every @group:
// their transport packages go by two names where the groups spell one.
func TestMCPRouteStandsWithTheFirstTool(t *testing.T) {
	root := genBlocks(t, sampleConfig(), `package shop

mcp Assistant {}

@group("a/b")
extend mcp Assistant {
	@doc("Say open.")
	tool Ping {}
}

@group("a_b")
extend mcp Assistant {
	@doc("Say closed.")
	tool Pong {}
}`)
	src := readGen(t, root, "internal/routes/a/b/routes.go")
	mustParseGo(t, src)
	mustContainAll(t, src,
		"// RegisterRoutes registers the Assistant routes on srv.",
		`transportAB "github.com/example/app/internal/transport/a/b"`,
		`transportAB2 "github.com/example/app/internal/transport/a_b"`,
		"transportAB.Ping(svcCtx)",
		"transportAB2.Pong(svcCtx)",
	)
	for _, dir := range []string{"a_b", "assistant"} {
		if _, err := os.Stat(filepath.Join(root, "internal/routes", dir)); !os.IsNotExist(err) {
			t.Errorf("routes/%s must not exist: %v", dir, err)
		}
	}
	all := readGen(t, root, "internal/routes/routes.go")
	mustParseGo(t, all)
	if n := strings.Count(all, ".RegisterRoutes(srv, svcCtx)"); n != 1 {
		t.Errorf("want 1 umbrella call for the block, got %d:\n%s", n, all)
	}
}

// A service and mcp blocks sharing a @group share one routes file.
func TestMCPBlocksShareTheRoutesFileOfTheirGroup(t *testing.T) {
	cfg := sampleConfig()
	cfg.OpenAPI = config.OpenAPI{Version: "2.0.0"}
	root := genBlocks(t, cfg, `package shop

@group("shared")
@prefix("/")
@doc(" ")
mcp Clerk {
	@doc("Say open.")
	tool Ping {}
}

// Clients do not read this.
@group("shared")
@closedWorld
mcp Desk {
	@doc("Say closed.")
	tool Pong {}
}

@group("shared")
service Orders {
	get List /orders {}
}`)
	src := readGen(t, root, "internal/routes/shared/routes.go")
	mustParseGo(t, src)
	mustContainAll(t, src,
		"// RegisterRoutes registers the Clerk, Desk and Orders routes of group shared on srv.",
		`srv.Handle("GET /orders", transportShared.List(svcCtx))`,
		`srv.Handle("POST /{$}", mcp.Handler(srv, mcp.Info{`,
		`srv.Handle("POST /mcp/desk", mcp.Handler(srv, mcp.Info{`,
		"transportShared.Ping(svcCtx)",
		"transportShared.Pong(svcCtx)",
		`Version: "2.0.0",`,
		"ClosedWorld: true,",
	)
	mustContainNone(t, src, "Instructions")
}

// The @errors of a tool give the @doc of each error once, by the code the error answers with. An
// error without text says nothing, and two of one code say both.
func TestMCPErrorTexts(t *testing.T) {
	proj := analyzeProject(t, `package shop
@doc("Ask for the number.")
error NotFound Missing
@doc(" ")
error NotFound Blank
// The model does not read this.
error NotFound Bare

mcp Assistant {
	@doc("Say open.")
	@errors(Missing, Blank, Closed, Bare)
	@errors(shop.Missing, shared.Missing)
	tool Ping {}
}`, `package shared
@doc("Give another number.")
error NotFound Missing
@doc("Come back tomorrow. ")
error Conflict Closed`)
	svc := proj.Packages["shop"].Services["Assistant"]
	got := errorTexts(svc.Decorators(svc.Methods[0]), "shop", proj)
	want := map[string]string{
		"MISSING": "Ask for the number.\nGive another number.",
		"CLOSED":  "Come back tomorrow.",
	}
	if !maps.Equal(got, want) {
		t.Errorf("errorTexts = %q, want %q", got, want)
	}
}

// The Go target shares no code with the document's: codegen hands it the schemas of the tools.
func TestTheGoTargetDoesNotImportTheDocsTarget(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "internal/codegen/docs") {
		t.Error("codegen/golang imports codegen/docs")
	}
}

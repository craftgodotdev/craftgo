package matrix

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"

	runtimetypes "github.com/craftgodotdev/craftgo/tests/e2e/matrix/internal/types/runtime"
)

// bearer sends itself as the Authorization header of every request.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// dialMCP connects an MCP client that sends token to the block at path of ts.
func dialMCP(t *testing.T, ts *httptest.Server, path string, token bearer) *mcp.ClientSession {
	t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "matrix", Version: "1"}, nil).Connect(callCtx(t),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + path, HTTPClient: &http.Client{Transport: token}}, nil)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTool returns whether a call of tool failed, and its text.
func callTool(t *testing.T, cs *mcp.ClientSession, tool string, args any) (failed bool, text string) {
	t.Helper()
	res, err := cs.CallTool(callCtx(t), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res.IsError, res.Content[0].(*mcp.TextContent).Text
}

// A block is one more route of the server the services use: the method Refund and the tool
// refund_order take one type, run one logic and change one order, which OrdersService and the tool
// over it both read.
func TestMCP_BlockAndServicesShareOneServer(t *testing.T) {
	ts := bootAll(t)
	desk := dialMCP(t, ts, "/api/mcp/desk", authToken)
	refund := map[string]any{"orderId": "ord-1", "amount": 900}

	code, body := reqJSON(t, ts, http.MethodPost, "/api/refunds", refund)
	if code != http.StatusCreated || strings.TrimSpace(string(body)) != `{"id":"ord-1","total":9000}` {
		t.Errorf("the method answers %d %s, want 201 with 9000 left of 9900", code, body)
	}
	if failed, text := callTool(t, desk, "refund_order", refund); failed || text != `{"id":"ord-1","total":8100}` {
		t.Errorf("the tool answers %s (failed %v), want 8100 left of the method's 9000", text, failed)
	}
	var order runtimetypes.RtOrder
	if code := getJSON(t, ts, "/api/orders/latest", &order); code != http.StatusOK || order.Total != 8100 {
		t.Errorf("OrdersService answers %d %+v, want the tool's 8100", code, order)
	}
	if failed, text := callTool(t, desk, "latest_order", nil); failed || text != `{"id":"ord-1","total":8100}` {
		t.Errorf("the tool over OrdersService answers %s (failed %v), want the same 8100", text, failed)
	}
}

// The list tells what the design says of each tool, those of an `extend mcp` too, and leaves out the
// @hidden one and every `//` comment.
func TestMCP_ListTellsTheDesign(t *testing.T) {
	type told struct {
		name, title, description                string
		readOnly, destructive, idempotent, open bool
	}
	ts := bootAll(t)
	arguments := map[string]any{}
	for path, want := range map[string]struct {
		server string
		tools  []told
	}{
		"/api/mcp/desk": {"Desk 1.0.0: Orders of the signed-in customer.", []told{
			{"find_orders", "Find orders", "Find orders by the words in them.", true, false, false, true},
			{"latest_order", "Latest order", "The latest order.", true, false, false, true},
			{"newest_order", "Newest order", "The newest order.\n\nDeprecated: Call latest_order.", true, false, false, true},
			{"refund_order", "Refund order", "Pay back part of an order.", false, true, false, true},
		}},
		"/api/shop-floor": {"ShopFloor 1.0.0: The shop floor.", []told{
			{"await_delivery", "Await delivery", "Wait for the next delivery.", true, false, false, false},
			{"close_shop", "Lock up", "Close the shop.", false, true, true, false},
			{"count_stock", "Count stock", "Count the stock.", true, false, false, false},
			{"pin_note", "Pin note", "Pin a note to the board.", false, false, false, false},
		}},
	} {
		cs := dialMCP(t, ts, path, authToken)
		block := cs.InitializeResult()
		if got := block.ServerInfo.Name + " " + block.ServerInfo.Version + ": " + block.Instructions; got != want.server {
			t.Errorf("%s is %q, want %q", path, got, want.server)
		}
		list, err := cs.ListTools(callCtx(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		var got []told
		for _, tool := range list.Tools {
			hints := tool.Annotations
			got = append(got, told{tool.Name, tool.Title, tool.Description, hints.ReadOnlyHint, *hints.DestructiveHint, hints.IdempotentHint, *hints.OpenWorldHint})
			arguments[tool.Name] = tool.InputSchema
		}
		if !slices.Equal(got, want.tools) {
			t.Errorf("%s lists\n%+v\nwant\n%+v", path, got, want.tools)
		}
	}

	var want any
	if err := json.Unmarshal([]byte(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "Words to look for.", "minLength": 1},
			"limit": {"type": ["integer", "null"], "description": "How many to return.", "default": 20, "minimum": 1, "maximum": 100},
			"sort": {"type": ["string", "null"], "description": "Order of the result.\n\nnewest: Newest first.", "enum": ["newest", "total", null]},
			"total": {
				"type": ["object", "null"],
				"description": "Only orders in this range.",
				"properties": {"min": {"type": ["integer", "null"], "description": "Lowest total, in cents.", "minimum": 0}},
				"additionalProperties": false
			}
		},
		"required": ["query"],
		"additionalProperties": false
	}`), &want); err != nil {
		t.Fatal(err)
	}
	if got := arguments["find_orders"]; !reflect.DeepEqual(got, want) {
		t.Errorf("find_orders takes\n%v\nwant\n%v", got, want)
	}
}

// A call runs the generated handler: the model reads the answer, or what is wrong with the call and
// what the design says to do about it.
func TestMCP_Calls(t *testing.T) {
	ts := bootAll(t)
	desk := dialMCP(t, ts, "/api/mcp/desk", authToken)
	floor, staff := dialMCP(t, ts, "/api/shop-floor", ""), dialMCP(t, ts, "/api/shop-floor", authToken)
	type args = map[string]any
	for _, c := range []struct {
		block  *mcp.ClientSession
		tool   string
		args   args
		failed bool
		want   string
	}{
		{desk, "find_orders", args{"query": "x"}, false, `{"query":"x","limit":20}`},
		{desk, "find_orders", args{"query": "x", "limit": 5, "sort": "total", "total": args{"min": 0}}, false, `{"query":"x","limit":5,"sort":"total","total":{"min":0}}`},
		{desk, "find_orders", nil, true, "query: required"},
		{desk, "find_orders", args{"query": "x", "limit": 101}, true, "limit: out of range [1, 100]"},
		{desk, "find_orders", args{"query": "x", "sort": "oldest"}, true, "sort: must be one of [newest total]"},
		{desk, "find_orders", args{"query": "x", "words": "y"}, true, "words: unknown field"},
		{desk, "find_orders", args{"query": "x", "total": args{"max": 1}}, true, "total.max: unknown field"},

		{desk, "refund_order", args{"orderId": "ord-2", "amount": 1}, true, "UNKNOWN_ORDER: No order has this id. Take the one latest_order returns."},
		{desk, "refund_order", args{"orderId": "ord-1", "amount": 9901}, true, "OVER_TOTAL: The order has less than that. Pay back what is left.\n" + `{"left":9900}`},
		{desk, "refund_order", args{"orderId": "ord-1", "amount": 9900}, false, `{"id":"ord-1","total":0}`},
		// The tool does not name Settled, so the model reads its message and not its @doc.
		{desk, "refund_order", args{"orderId": "ord-1", "amount": 1}, true, "SETTLED: Conflict"},
		// The @hidden tool.
		{desk, "todays_order", nil, false, `{"id":"ord-1","total":0}`},

		{floor, "pin_note", args{"text": "back at noon"}, false, "OK"},
		{floor, "await_delivery", nil, true, "gateway timeout"},
		// The guard of one tool of an open block, which runs before the arguments are looked at.
		{floor, "close_shop", nil, true, "UNAUTHORIZED: missing or invalid bearer token"},
		{floor, "close_shop", args{"now": true}, true, "UNAUTHORIZED: missing or invalid bearer token"},
		{staff, "close_shop", args{"now": true}, true, "now: unknown field"},
		{staff, "close_shop", nil, false, "OK"},
	} {
		if failed, text := callTool(t, c.block, c.tool, c.args); failed != c.failed || text != c.want {
			t.Errorf("%s %v answers %q (failed %v), want %q (failed %v)", c.tool, c.args, text, failed, c.want, c.failed)
		}
	}
}

// A @timeout longer than the server's default handler timeout holds for its tool.
func TestMCP_TimeoutOverTheServersDefault(t *testing.T) {
	ts := bootAll(t, func(srv *server.Server) { srv.SetDefaultHandlerTimeout(5 * time.Millisecond) })
	if failed, text := callTool(t, dialMCP(t, ts, "/api/shop-floor", ""), "count_stock", nil); failed || text != "OK" {
		t.Errorf("count_stock answers %q (failed %v), want OK", text, failed)
	}
}

// The route takes one message a request, from a client the block's guard lets in, and answers
// anything else with a status.
func TestMCP_RawRequests(t *testing.T) {
	ts := bootAll(t)
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for _, c := range []struct {
		name, method, path, body string
		code                     int
		want, allow              string
	}{
		{"one message", "POST", "/api/shop-floor", list, http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{`, ""},
		{"one without the bearer", "POST", "/api/mcp/desk", list, http.StatusUnauthorized, `{"code":"UNAUTHORIZED","message":"missing or invalid bearer token"}`, ""},
		{"two messages", "POST", "/api/shop-floor", "[" + list + "," + list + "]", http.StatusBadRequest, `{"message":"batch requests are not supported"}`, ""},
		// The SDK words this refusal.
		{"no message", "POST", "/api/shop-floor", `{}`, http.StatusBadRequest, "", ""},
		{"a GET", "GET", "/api/shop-floor", "", http.StatusMethodNotAllowed, `{"message":"method not allowed"}`, "POST"},
	} {
		resp, body := rawDo(t, ts, c.method, c.path, map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}, strings.NewReader(c.body))
		if resp.StatusCode != c.code || !strings.HasPrefix(string(body), c.want) || resp.Header.Get("Allow") != c.allow {
			t.Errorf("%s: %d %s, Allow %q; want %d %s, %q", c.name, resp.StatusCode, body, resp.Header.Get("Allow"), c.code, c.want, c.allow)
		}
	}
}

// The document has the service and what it shares with a tool, and nothing of the blocks: no route,
// no tag and no type only tools use.
func TestMCP_Undocumented(t *testing.T) {
	doc := readOpenAPI(t)
	for text, want := range map[string]bool{
		"/refunds:": true, "RefundReq:": true, "OverTotalErr:": true, "RtOrder:": true,
		"/mcp/desk": false, "/shop-floor": false, "name: Desk": false, "name: ShopFloor": false,
		"FindOrders": false, "OrderSort": false, "TotalRange": false, "PinNote": false,
	} {
		if got := strings.Contains(doc, text); got != want {
			t.Errorf("openapi.yaml holds %s: %v, want %v", text, got, want)
		}
	}
}

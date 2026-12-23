package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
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
	return dialUser(t, ts, path, token, "", nil)
}

// asker puts the question of a tool to the user of a client.
type asker func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)

// dialUser is dialMCP for a client that speaks version, the latest when that is empty, and asks its
// user through ask. Without one it tells the block that it cannot.
func dialUser(t *testing.T, ts *httptest.Server, path string, token http.RoundTripper, version string, ask asker) *mcp.ClientSession {
	t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "matrix", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: ask}).Connect(callCtx(t),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + path, HTTPClient: &http.Client{Transport: token}},
		&mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// form is what a user fills in, by the names of its fields.
type form = map[string]any

// user sends back one of answers for each question, nil to decline it.
type user struct {
	answers []form
	asked   []string
}

func (u *user) answer(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	u.asked = append(u.asked, req.Params.Message)
	if len(u.asked) > len(u.answers) {
		return nil, errors.New("asked once more than there are answers")
	}
	if filled := u.answers[len(u.asked)-1]; filled != nil {
		return &mcp.ElicitResult{Action: "accept", Content: filled}, nil
	}
	return &mcp.ElicitResult{Action: "decline"}, nil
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

// refusalOf returns the message of the protocol error in err, which is how a prompt or a resource fails.
func refusalOf(t *testing.T, err error) string {
	t.Helper()
	var refused *jsonrpc.Error
	if !errors.As(err, &refused) {
		t.Fatal(err)
	}
	return refused.Message
}

// orderTotal returns the total of the order as OrdersService answers it.
func orderTotal(t *testing.T, ts *httptest.Server) int {
	t.Helper()
	var order runtimetypes.RtOrder
	if code := getJSON(t, ts, "/api/orders/latest", &order); code != http.StatusOK {
		t.Fatalf("OrdersService answers %d", code)
	}
	return order.Total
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
			{"cancel_order", "Cancel order", "Cancel the latest order and pay all of it back.", false, true, false, true},
			{"find_orders", "Find orders", "Find orders by the words in them.", true, false, false, true},
			{"latest_order", "Latest order", "The latest order.", true, false, false, true},
			{"newest_order", "Newest order", "The newest order.\n\nDeprecated: Call latest_order.", true, false, false, true},
			{"refund_order", "Refund order", "Pay back part of an order.", false, true, false, true},
			{"return_goods", "Return goods", "Take goods of an order back.", false, true, false, true},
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

// A tool that its own guard lets a call through to asks the user, and changes the order the services
// answer only once they have agreed.
func TestMCP_ToolsAskTheUser(t *testing.T) {
	ts := bootAll(t)
	const goods, cancel = "Take back goods of order ord-1?", "Cancel order ord-1 and get 9000 cents back?"
	own := map[string]any{"orderId": "ord-1"}
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		answers    []form
		asked      []string
		failed     bool
		want       string
		left       int
	}{
		{"a declined form", "return_goods", own, []form{nil}, []string{goods}, true, "the user declined", 9900},
		{"a default left alone", "return_goods", own, []form{{"amount": 200}}, []string{goods}, false, `{"id":"ord-1","total":9700,"paidTo":"card"}`, 9700},
		// The form says nothing of whole euros but in its text.
		{"a wrong answer", "return_goods", own, []form{{"amount": 750, "payTo": "voucher"}, {"amount": 700, "payTo": "voucher"}},
			[]string{goods, goods + "\n\namount: must be a multiple of 100"}, false, `{"id":"ord-1","total":9000,"paidTo":"voucher"}`, 9000},
		{"a refusal of the logic", "return_goods", own, []form{{"amount": 9100}}, []string{goods}, true, "OVER_TOTAL: The order has less than that. Pay back what is left.\n" + `{"left":9000}`, 9000},
		{"the guard of the tool", "return_goods", map[string]any{"orderId": "ord-2"}, nil, nil, true, "OTHER_CUSTOMER: The order is another customer's. Take the one latest_order returns.", 9000},
		{"no", "cancel_order", nil, []form{nil}, []string{cancel}, true, "the user declined", 9000},
		{"yes", "cancel_order", nil, []form{{}}, []string{cancel}, false, `{"id":"ord-1","total":0}`, 0},
		{"nothing left to pay back", "cancel_order", nil, nil, nil, true, "SETTLED: The order is paid back in full.", 0},
	} {
		user := &user{answers: c.answers}
		failed, text := callTool(t, dialUser(t, ts, "/api/mcp/desk", bearer(authToken), "", user.answer), c.tool, c.args)
		if failed != c.failed || text != c.want {
			t.Errorf("%s: %q (failed %v), want %q (failed %v)", c.name, text, failed, c.want, c.failed)
		}
		if !slices.Equal(user.asked, c.asked) {
			t.Errorf("%s: asked %q, want %q", c.name, user.asked, c.asked)
		}
		if left := orderTotal(t, ts); left != c.left {
			t.Errorf("%s: %d cents are left, want %d", c.name, left, c.left)
		}
	}
}

// A client that cannot put a question to its user has the call fail, and the order stays as it is.
func TestMCP_ClientsThatCannotAsk(t *testing.T) {
	ts := bootAll(t)
	for name, cs := range map[string]*mcp.ClientSession{
		"without forms":        dialMCP(t, ts, "/api/mcp/desk", authToken),
		"of an older protocol": dialUser(t, ts, "/api/mcp/desk", bearer(authToken), "2025-11-25", (&user{answers: []form{{"amount": 100}}}).answer),
	} {
		for tool, args := range map[string]any{"return_goods": map[string]any{"orderId": "ord-1"}, "cancel_order": nil} {
			if failed, text := callTool(t, cs, tool, args); !failed || text != "this needs the user's answer, and their client cannot ask them" {
				t.Errorf("%s of a client %s answers %q (failed %v)", tool, name, text, failed)
			}
		}
	}
	if left := orderTotal(t, ts); left != 9900 {
		t.Errorf("%d cents are left, want all 9900", left)
	}
}

// The block's guard runs around the call that brings the answer as around the one that asks: a user who
// signs out in between has agreed to nothing.
func TestMCP_SignedOutWhileAsked(t *testing.T) {
	ts := bootAll(t)
	token := bearer(authToken)
	cs := dialUser(t, ts, "/api/mcp/desk", &token, "", func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		token = ""
		return &mcp.ElicitResult{Action: "accept"}, nil
	})
	if res, err := cs.CallTool(callCtx(t), &mcp.CallToolParams{Name: "cancel_order"}); err == nil || !strings.Contains(err.Error(), "Unauthorized") {
		t.Errorf("the call ends with %+v, %v; want Unauthorized", res, err)
	}
	if left := orderTotal(t, ts); left != 9900 {
		t.Errorf("%d cents are left, want all 9900", left)
	}
}

// The list of prompts tells what the design says of each one and of its arguments, and leaves out the
// @hidden one.
func TestMCP_PromptsTellTheDesign(t *testing.T) {
	list, err := dialMCP(t, bootAll(t), "/api/mcp/desk", authToken).ListPrompts(callCtx(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(list.Prompts)
	want, _ := json.Marshal([]mcp.Prompt{
		{Name: "sum_up_orders", Title: "Sum up orders", Description: "Sum up the orders about something.", Arguments: []*mcp.PromptArgument{
			{Name: "about", Description: "What the orders are about.", Required: true},
			{Name: "limit", Description: "How many to look at.\n\nDefault: 20"},
			{Name: "sort", Description: "One of:\nnewest: Newest first.\ntotal\n\nDefault: newest"},
			{Name: "totals"},
		}},
		{Name: "write_to_shop", Title: "Write to shop", Description: "Write to the shop about the newest order."},
	})
	if string(got) != string(want) {
		t.Errorf("the desk lists\n%s\nwant\n%s", got, want)
	}
}

// A prompt answers with the text its logic makes of the arguments, which it gets in the types of the
// design. One it cannot take is refused by its name.
func TestMCP_Prompts(t *testing.T) {
	desk := dialMCP(t, bootAll(t), "/api/mcp/desk", authToken)
	type args = map[string]string
	for _, c := range []struct {
		prompt        string
		args          args
		want, refused string
	}{
		{"sum_up_orders", args{"about": "tea & cake", "limit": "5", "totals": "true"}, "Sum up 5 orders about tea & cake, sorted by newest. Add up what they cost.", ""},
		{"sum_up_orders", args{"about": "tea", "sort": "oldest"}, "", "sort: must be one of [newest total]"},
		{"sum_up_orders", args{"about": "tea", "query": "tea"}, "", "query: unknown argument"},
		// The one of the `extend mcp`, over the logic of OrdersService.
		{"write_to_shop", nil, "Write to the shop about order ord-1 of 9900 cents.", ""},
		// The @hidden one.
		{"plan_order", nil, "Plan my next order.", ""},
	} {
		var text, refused string
		if res, err := desk.GetPrompt(callCtx(t), &mcp.GetPromptParams{Name: c.prompt, Arguments: c.args}); err != nil {
			refused = refusalOf(t, err)
		} else {
			text = res.Messages[0].Content.(*mcp.TextContent).Text
		}
		if text != c.want || refused != c.refused {
			t.Errorf("%s %v answers %q, refused with %q; want %q, %q", c.prompt, c.args, text, refused, c.want, c.refused)
		}
	}
}

// The lists of resources tell the URI of each and the type of its text, those with a variable in a list of
// their own, and leave out the @hidden one.
func TestMCP_ResourcesTellTheDesign(t *testing.T) {
	ts := bootAll(t)
	for path, want := range map[string]struct {
		resources []mcp.Resource
		templates []mcp.ResourceTemplate
	}{
		"/api/mcp/desk": {[]mcp.Resource{
			{Name: "return_policy", Title: "Return policy", Description: "How the shop takes goods back.", URI: "desk://return-policy", MIMEType: "text/plain"},
		}, []mcp.ResourceTemplate{
			{Name: "orders_page", Title: "Orders page", Description: "One page of the orders.", URITemplate: "desk://orders/by/{sort}/{page}", MIMEType: "application/json"},
			{Name: "order", Title: "Order", Description: "An order and what is left of its total.", URITemplate: "desk://orders/{orderId}", MIMEType: "application/json"},
		}},
		"/api/shop-floor": {[]mcp.Resource{
			{Name: "shop_window", Title: "Shop window", Description: "The item in the shop window.", URI: "shop-floor://shop-window", MIMEType: "application/json"},
		}, []mcp.ResourceTemplate{}},
	} {
		cs := dialMCP(t, ts, path, authToken)
		resources, err := cs.ListResources(callCtx(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		templates, err := cs.ListResourceTemplates(callCtx(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		listed, _ := json.Marshal([]any{resources.Resources, templates.ResourceTemplates})
		wanted, _ := json.Marshal([]any{want.resources, want.templates})
		if string(listed) != string(wanted) {
			t.Errorf("%s lists\n%s\nwant\n%s", path, listed, wanted)
		}
	}
}

// A resource is read by its URI, and its logic gets the variables in the types of the design. A string
// comes as the text itself, anything else as JSON.
func TestMCP_Resources(t *testing.T) {
	ts := bootAll(t)
	desk := dialMCP(t, ts, "/api/mcp/desk", authToken)
	floor, staff := dialMCP(t, ts, "/api/shop-floor", ""), dialMCP(t, ts, "/api/shop-floor", authToken)
	for _, c := range []struct {
		block                    *mcp.ClientSession
		uri, mime, want, refused string
	}{
		{desk, "desk://return-policy", "text/plain", "Bring it back within 30 days.", ""},
		{desk, "desk://orders/by/total/2", "application/json", `{"sort":"total","page":2}`, ""},
		{desk, "desk://orders/by/oldest/2", "", "", "sort: must be one of [newest total]"},
		// The order of OrdersService, and one it does not have.
		{desk, "desk://orders/ord-1", "application/json", `{"id":"ord-1","total":9900}`, ""},
		{desk, "desk://orders/ord-2", "", "", "Resource not found"},
		// The @hidden one of the `extend mcp`.
		{desk, "desk://old-return-policy", "text/plain", "Bring it back within 14 days.", ""},

		// The path of a resource under the scheme of another block.
		{desk, "shop-floor://return-policy", "", "", "Resource not found"},

		// The resource of an open block has a guard of its own.
		{floor, "shop-floor://shop-window", "", "", "UNAUTHORIZED: missing or invalid bearer token"},
		{staff, "shop-floor://shop-window", "application/json", `{"sku":"sku-1","price":1990}`, ""},
	} {
		content, refused := &mcp.ResourceContents{}, ""
		if res, err := c.block.ReadResource(callCtx(t), &mcp.ReadResourceParams{URI: c.uri}); err != nil {
			refused = refusalOf(t, err)
		} else {
			content = res.Contents[0]
		}
		if content.MIMEType != c.mime || content.Text != c.want || refused != c.refused {
			t.Errorf("%s holds %s %q, refused with %q; want %s %q, %q", c.uri, content.MIMEType, content.Text, refused, c.mime, c.want, c.refused)
		}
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
		"OrderKey": false, "ReturnForm": false, "PayTo": false, "ReturnedGoods": false, "OtherCustomer": false,
		"SumUpReq": false, "Markdown": false, "OrdersPageKey": false,
	} {
		if got := strings.Contains(doc, text); got != want {
			t.Errorf("openapi.yaml holds %s: %v, want %v", text, got, want)
		}
	}
}

package codegen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// deskSrc is an mcp block whose members do in deskLogic what a client can see.
var deskSrc = []string{`package shop

@doc("Orders of the signed-in customer.")
@prefix("/mcp/desk")
@closedWorld
mcp Desk {
	@doc("Give money back.")
	tool RefundOrder {
		request  RefundOrderReq
		ask      RefundForm
		response Refund
	}

	@doc("Delete an order.")
	tool DeleteOrder {
		request  RefundOrderReq
		response shared.Text
	}

	@doc("Say what the user fills in.")
	tool Survey {
		ask      shared.Survey<shared.Size>
		response shared.Survey<shared.Size>
	}

	@doc("Ideas for a gift.")
	prompt GiftIdeas { request GiftReq  response shared.Text }

	@doc("A line of an order.")
	resource OrderLine /orders/{orderId}/lines/{line_no}/{size}/{open} { request LineReq  response Line }

	@doc("What the shop says of a word.")
	resource Word /words/{word} { request WordReq  response shared.Text }

	@doc("The size to take.")
	resource UsualSize { response shared.Size }
}

type LineReq {
	orderId string @minLength(2)
	line    uint8  @path("line_no") @gte(1)
	size    shared.Size
	open    bool
}
type Line {
	orderId string
	line    uint8
	size    shared.Size
	open    bool
}
type WordReq { word shared.Code }
error NotFound NoSuchWord

type GiftReq {
	occasion string       @minLength(2)
	size     shared.Size? @default(Large)
	budget   uint8?       @doc("In euros.")
	rate     float64?     @default(0.5)
	wrap     bool?
}

type RefundOrderReq { orderId string }

type RefundForm {
	@doc("Amount to refund, in cents.")
	amountCents int64 @gt(0) @multipleOf(50)
	reason      string? @default("damaged") @json("why")
}

type Refund {
	orderId string
	RefundForm
}`, `package shared

scalar Text string
scalar Code string @pattern("^[a-z]+$") @maxLength(8)
enum Size {
	Small = "S"
	Large = "L" @doc("Fits a sofa.")
}
type Contact {
	mail string   @format(email)
	at   datetime?
}
type Survey<T> {
	Contact
	size    T
	again   T?
	usual   Size?    @default(Large)
	code    Code
	other   Code?    @default("abc")
	agreed  bool
	news    bool?    @default(true)
	count   uint8    @range(1, 9)
	least   int64?   @default(12)
	ratio   float32  @gt(0)
	share   float64? @default(0.25)
	note    string   @nullable
	giftFor string?  @json("gift-for")
}`}

// deskLogic is the body of the logic of each member of deskSrc and the package it uses, by the file
// of its stub.
var deskLogic = map[string]struct{ uses, body string }{
	"refund_order": {askImport, `var form types.RefundForm
	if err := mcp.Ask(l.ctx, "Refund order "+req.OrderID+"?", &form); err != nil {
		return nil, err
	}
	return &types.Refund{OrderID: req.OrderID, RefundForm: form}, nil`},
	"delete_order": {askImport, `if err := mcp.Ask(l.ctx, "Delete order "+req.OrderID+"?", nil); err != nil {
		return nil, err
	}
	text := shared.Text("deleted " + req.OrderID)
	return &text, nil`},
	"survey": {askImport, `var form shared.Survey[shared.Size]
	if err := mcp.Ask(l.ctx, "What do you think?", &form); err != nil {
		return nil, err
	}
	return &form, nil`},
	"gift_ideas": {"encoding/json", `given, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	text := shared.Text("Gifts for " + string(given))
	return &text, nil`},
	"order_line": {"", `return &types.Line{OrderID: req.OrderID, Line: req.Line, Size: req.Size, Open: req.Open}, nil`},
	"word": {"", `if req.Word == "none" {
		return nil, types.NewNoSuchWordErr()
	}
	text := shared.Text("<" + req.Word + ">")
	return &text, nil`},
	"usual_size": {"", `size := shared.SizeLarge
	return &size, nil`},
}

const askImport = "github.com/craftgodotdev/craftgo/pkg/mcp"

// deskMain serves the project until its input closes, on the URL it prints first.
const deskMain = `package main

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"os"

	"github.com/craftgodotdev/craftgo/pkg/server"

	"example.com/app/internal/wiring"
	"example.com/app/svccontext"
)

func main() {
	srv, svcCtx := server.New(nil), svccontext.NewServiceContext(nil)
	if _, err := wiring.Register(context.Background(), srv, svcCtx); err != nil {
		panic(err)
	}
	ts := httptest.NewServer(srv.Handler())
	fmt.Println(ts.URL)
	_, _ = io.Copy(io.Discard, os.Stdin)
}
`

// The import a new stub has for its logic, and that logic.
const (
	stubImport = "\t\"github.com/craftgodotdev/craftgo/pkg/server\"\n"
	stubLogic  = "// TODO: implement\n\treturn nil, server.ErrNotImplemented"
)

// serveDesk generates the project of deskSrc, gives its stubs their logic, builds it, and serves it
// until the test ends. It returns the URL of the block.
func serveDesk(t *testing.T) string {
	t.Helper()
	dir, cfg := t.TempDir(), eventsConfig()
	cfg.Output.Main = "./main.go"
	cfg.OpenAPI.BasePath = "/api"
	if err := Generate(Inputs{Design: analyzeProject(t, deskSrc...)}, cfg, dir); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for file, logic := range deskLogic {
		name := filepath.Join("internal", "service", "desk", file+".go")
		stub, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(stub, []byte(stubImport)) || !bytes.Contains(stub, []byte(stubLogic)) {
			t.Fatalf("%s is no new stub:\n%s", name, stub)
		}
		uses := ""
		if logic.uses != "" {
			uses = "\t\"" + logic.uses + "\"\n"
		}
		write(name, strings.NewReplacer(stubImport, uses, stubLogic, logic.body).Replace(string(stub)))
	}
	write("desk/main.go", deskMain)

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	const craftgo = "github.com/craftgodotdev/craftgo"
	write("go.mod", strings.Replace(string(mod), "module "+craftgo, "module example.com/app", 1)+
		"\nrequire "+craftgo+" v0.0.0\n\nreplace "+craftgo+" => "+filepath.ToSlash(root)+"\n")
	write("go.sum", string(sum))

	build := exec.Command("go", "build", "-o", "bin/", "./...")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	run := exec.Command(filepath.Join(dir, "bin", "desk"))
	run.Stderr = os.Stderr
	stdin, err := run.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := run.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if err := run.Wait(); err != nil {
			t.Errorf("the project ended with %v", err)
		}
	})
	url, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("the project did not start: %v", err)
	}
	return strings.TrimSpace(url) + "/api/mcp/desk"
}

// connect returns a session of an AI client with the block at url, whose user answers each question
// with answer.
func connect(t *testing.T, url string, answer func(*mcp.ElicitParams) *mcp.ElicitResult) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return answer(req.Params), nil
		},
	})
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url}, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// What the clients of a generated block see, on one build of its project. The e2e matrix, whose
// output is committed, is a module that a run of this one's tests leaves out.
func TestAGeneratedBlock(t *testing.T) {
	url := serveDesk(t)
	t.Run("tool", func(t *testing.T) { assertToolAsksItsUser(t, url) })
	t.Run("prompt", func(t *testing.T) { assertPromptAnswersItsUser(t, url) })
	t.Run("resource", func(t *testing.T) { assertResourceIsReadByItsURI(t, url) })
}

// The answer reaches the logic in the type the design names, a user who declines ends the call, and
// an answer that breaks a rule the form cannot tell is asked for again with the reason.
func assertToolAsksItsUser(t *testing.T, url string) {
	type answer struct {
		action  string
		content map[string]any
	}
	const refundForm = `{"type":"object","properties":{` +
		`"amountCents":{"type":"integer","title":"Amount cents","description":"Amount to refund, in cents.","minimum":1},` +
		`"why":{"type":"string","title":"Reason","default":"damaged"}},"required":["amountCents"]}`
	for name, c := range map[string]struct {
		tool     string
		args     map[string]any
		answers  []answer
		messages []string
		form     string
		failed   bool
		text     string
	}{
		"accepted": {
			tool: "refund_order", args: map[string]any{"orderId": "7"},
			answers:  []answer{{"accept", map[string]any{"amountCents": 150, "why": "late"}}},
			messages: []string{"Refund order 7?"}, form: refundForm,
			text: `{"orderId":"7","amountCents":150,"why":"late"}`,
		},
		"a default": {
			tool: "refund_order", args: map[string]any{"orderId": "7"},
			answers:  []answer{{"accept", map[string]any{"amountCents": 50}}},
			messages: []string{"Refund order 7?"}, form: refundForm,
			text: `{"orderId":"7","amountCents":50,"why":"damaged"}`,
		},
		"asked again": {
			tool: "refund_order", args: map[string]any{"orderId": "7"},
			answers:  []answer{{"accept", map[string]any{"amountCents": 70}}, {"accept", map[string]any{"amountCents": 100}}},
			messages: []string{"Refund order 7?", "Refund order 7?\n\namountCents: must be a multiple of 50"}, form: refundForm,
			text: `{"orderId":"7","amountCents":100,"why":"damaged"}`,
		},
		"declined": {
			tool: "refund_order", args: map[string]any{"orderId": "7"},
			answers:  []answer{{action: "decline"}},
			messages: []string{"Refund order 7?"}, form: refundForm,
			failed: true, text: "the user declined",
		},
		"yes or no": {
			tool: "delete_order", args: map[string]any{"orderId": "8"},
			answers:  []answer{{action: "accept"}},
			messages: []string{"Delete order 8?"}, form: `{"type":"object","properties":{}}`,
			text: "deleted 8",
		},
		"every kind of field": {
			tool: "survey",
			answers: []answer{{"accept", map[string]any{
				"mail": "a@b.co", "size": "S", "code": "xyz", "agreed": false, "count": 9, "ratio": 0.5, "gift-for": "An",
			}}},
			messages: []string{"What do you think?"},
			text: `{"mail":"a@b.co","size":"S","usual":"L","code":"xyz","other":"abc","agreed":false,"news":true,` +
				`"count":9,"least":12,"ratio":0.5,"share":0.25,"note":null,"gift-for":"An"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var messages []string
			session := connect(t, url, func(q *mcp.ElicitParams) *mcp.ElicitResult {
				if len(messages) == len(c.answers) {
					t.Errorf("asked once more: %s", q.Message)
					return &mcp.ElicitResult{Action: "cancel"}
				}
				a := c.answers[len(messages)]
				messages = append(messages, q.Message)
				if c.form != "" {
					form, _ := json.Marshal(q.RequestedSchema)
					if !sameJSON(t, string(form), c.form) {
						t.Errorf("the form is %s\nwant %s", form, c.form)
					}
				}
				return &mcp.ElicitResult{Action: a.action, Content: a.content}
			})
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
			if err != nil {
				t.Fatal(err)
			}
			if text := res.Content[0].(*mcp.TextContent).Text; res.IsError != c.failed || text != c.text {
				t.Errorf("answered %v %s\nwant %v %s", res.IsError, text, c.failed, c.text)
			}
			if got, want := strings.Join(messages, " | "), strings.Join(c.messages, " | "); got != want {
				t.Errorf("asked %q, want %q", got, want)
			}
		})
	}
}

// A prompt answers with the text its logic returns; an argument that breaks its type or a rule of the
// design is refused by its name.
func assertPromptAnswersItsUser(t *testing.T, url string) {
	session := connect(t, url, nil)
	for name, c := range map[string]struct {
		args       map[string]string
		text, fail string
	}{
		"every argument": {
			args: map[string]string{"occasion": "tea & <cake>", "size": "S", "budget": "40", "rate": "1.25", "wrap": "false"},
			text: `Gifts for {"occasion":"tea \u0026 \u003ccake\u003e","size":"S","budget":40,"rate":1.25,"wrap":false}`,
		},
		"the defaults": {
			args: map[string]string{"occasion": "tea"},
			text: `Gifts for {"occasion":"tea","size":"L","rate":0.5}`,
		},
		"empty ones": {
			args: map[string]string{"occasion": "tea", "size": "", "budget": ""},
			text: `Gifts for {"occasion":"tea","size":"L","rate":0.5}`,
		},
		"a broken rule": {args: map[string]string{"occasion": "x"}, fail: "occasion: length less than 2"},
		"no enum value": {args: map[string]string{"occasion": "tea", "size": "M"}, fail: "size: must be one of [S L]"},
		"no number":     {args: map[string]string{"occasion": "tea", "budget": "300"}, fail: "budget: 300 is out of range for uint8"},
		"none it takes": {args: map[string]string{"occasion": "tea", "colour": "red"}, fail: "colour: unknown argument"},
		"a missing one": {fail: `missing required argument "occasion"`},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := session.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "gift_ideas", Arguments: c.args})
			if c.fail != "" {
				if err == nil || !strings.Contains(err.Error(), c.fail) {
					t.Errorf("answered %v, want an error with %q", err, c.fail)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if text := res.Messages[0].Content.(*mcp.TextContent).Text; len(res.Messages) != 1 || res.Messages[0].Role != "user" || text != c.text {
				t.Errorf("answered %d messages, first %s of %s\nwant one %s of user", len(res.Messages), text, res.Messages[0].Role, c.text)
			}
		})
	}
}

// A resource is read by a URI whose variables have the types of the design: JSON for a type, the text
// itself for a string, and an error with the reason for a value that is none of its type or breaks a
// rule.
func assertResourceIsReadByItsURI(t *testing.T, url string) {
	session := connect(t, url, nil)
	for uri, c := range map[string]struct{ mime, text, fail string }{
		"desk://orders/A%2F7/lines/3/S/true":  {mime: "application/json", text: `{"orderId":"A/7","line":3,"size":"S","open":true}`},
		"desk://orders/A7/lines/3/L/false":    {mime: "application/json", text: `{"orderId":"A7","line":3,"size":"L","open":false}`},
		"desk://words/tea":                    {mime: "text/plain", text: "<tea>"},
		"desk://usual-size":                   {mime: "text/plain", text: "L"},
		"desk://orders/A/lines/3/S/true":      {fail: "orderId: length less than 2"},
		"desk://orders/A7/lines/0/S/true":     {fail: "line_no: below minimum 1"},
		"desk://orders/A7/lines/three/S/true": {fail: `line_no: "three" is not a valid uint8`},
		"desk://orders/A7/lines/3/M/true":     {fail: "size: must be one of [S L]"},
		"desk://orders/A7/lines/3/S/maybe":    {fail: `open: "maybe" is not a valid bool`},
		"desk://words/TEA":                    {fail: "word: does not match pattern"},
		"desk://words/none":                   {fail: "Resource not found"},
		"desk://words":                        {fail: "Resource not found"},
	} {
		t.Run(uri, func(t *testing.T) {
			res, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
			if c.fail != "" {
				if err == nil || !strings.Contains(err.Error(), c.fail) {
					t.Errorf("answered %v, want an error with %q", err, c.fail)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Contents[0]; len(res.Contents) != 1 || got.URI != uri || got.MIMEType != c.mime || got.Text != c.text {
				t.Errorf("answered %d contents, first %s %s %s\nwant one %s %s %s", len(res.Contents), got.URI, got.MIMEType, got.Text, uri, c.mime, c.text)
			}
		})
	}
}

// sameJSON reports whether a and b are one JSON value.
func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	texts := [2]string{a, b}
	for i, text := range texts {
		var v any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			t.Fatal(err)
		}
		canonical, _ := json.Marshal(v)
		texts[i] = string(canonical)
	}
	return texts[0] == texts[1]
}

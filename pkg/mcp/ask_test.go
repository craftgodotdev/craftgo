package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/log"
	"github.com/craftgodotdev/craftgo/pkg/server"
)

// refund is a form as the generator writes the type of one.
type refund struct {
	Reason string `json:"reason"`
	Amount int64  `json:"amount"`
	Notify *bool  `json:"notify,omitempty"`
}

func (v *refund) Validate() error {
	switch {
	case v.Reason == "":
		return errors.New("reason: length less than 1")
	case v.Amount < 1:
		return errors.New("amount: below minimum 1")
	}
	return nil
}

// refundSchema has the properties of refund in the order of the design, which is not the alphabet's.
const refundSchema = `{"type":"object","properties":{"reason":{"type":"string","title":"Why","default":"damaged"},"amount":{"type":"integer","minimum":1},"notify":{"type":"boolean"}},"required":["reason","amount"]}`

// forms are the capabilities of a client that can put a form to its user.
const forms = `{"elicitation":{"form":{}}}`

// accept is the answer of a user who agrees and fills in the amount.
const accept = `{"action":"accept","content":{"amount":50}}`

// asking returns a tool with the form refund, whose logic is ask and which says "done" without an error.
func asking(ask func(ctx context.Context) error) Tool {
	t := tool("refund", func(w http.ResponseWriter, r *http.Request) {
		if err := ask(r.Context()); err != nil {
			server.WriteError(w, r, err)
			return
		}
		server.WriteResponse(w, r, http.StatusOK, "done")
	})
	t.FormSchema = refundSchema
	return t
}

// callRefund returns the tools/call of refund that a client with capabilities sends, with answers by
// the id of their question. Both are JSON.
func callRefund(ctx context.Context, url, version, capabilities, answers string) *http.Request {
	r := raw(ctx, url, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"refund","inputResponses":%s,"_meta":{%q:%q,%q:%s}}}`,
		answers, sdk.MetaKeyProtocolVersion, version, sdk.MetaKeyClientCapabilities, capabilities))
	r.Header.Set("Mcp-Protocol-Version", version)
	r.Header.Set("Mcp-Method", "tools/call")
	r.Header.Set("Mcp-Name", "refund")
	return r
}

// answered returns the answers of a client that has one, to question id.
func answered(id, answer string) string { return fmt.Sprintf(`{%q:%s}`, id, answer) }

// questionOf returns the id and the JSON of the question the call r is answered with, and nothing else.
func questionOf(t *testing.T, r *http.Request) (id, question string) {
	t.Helper()
	_, body := send(t, r)
	return questionIn(t, body)
}

// questionIn returns what questionOf does, for an answer that is there.
func questionIn(t *testing.T, body string) (id, question string) {
	t.Helper()
	var answer struct {
		Result struct {
			ResultType    string
			IsError       bool
			Content       []any
			InputRequests map[string]json.RawMessage
		}
	}
	res := &answer.Result
	if err := json.Unmarshal([]byte(body), &answer); err != nil || res.ResultType != "input_required" || res.IsError || res.Content != nil || len(res.InputRequests) != 1 {
		t.Fatalf("answered %s, want one question and nothing else", body)
	}
	for i, q := range res.InputRequests {
		id, question = i, string(q)
	}
	return id, question
}

// elicitation returns the JSON of a question.
func elicitation(message, schema string) string {
	return fmt.Sprintf(`{"method":"elicitation/create","params":{"mode":"form","message":%q,"requestedSchema":%s}}`, message, schema)
}

// dialUser connects the SDK's client, speaking version, to the block at url until the test ends, for
// a user who answers each question with answer.
func dialUser(t *testing.T, url, version string, answer func(*sdk.ElicitParams) *sdk.ElicitResult) *sdk.ClientSession {
	t.Helper()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ClientOptions{
		ElicitationHandler: func(_ context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
			return answer(req.Params), nil
		},
	})
	cs, err := client.Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: url}, &sdk.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// logged returns the answer of a block of one member to r, and the lines logged for it: the access
// line is the last.
func logged(t *testing.T, r *http.Request, m Member) (body string, lines []map[string]any) {
	t.Helper()
	logs := observeLogs(t)
	srv := server.New(nil).Use(server.AccessLog(log.Follow()))
	srv.Handle("POST /mcp/desk", Handler(srv, Info{Name: "desk", Version: "1"}, m))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, r)
	for _, line := range logs.All() {
		lines = append(lines, line.ContextMap())
	}
	return rec.Body.String(), lines
}

// resultIn returns whether body is the answer of a failed call and its text.
func resultIn(t *testing.T, body string) (failed bool, text string) {
	t.Helper()
	var answer struct{ Result sdk.CallToolResult }
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		t.Fatalf("answered %s: %v", body, err)
	}
	return resultOf(t, &answer.Result)
}

// Each round of a call runs the logic from its start, and it gets past Ask with the user's answer
// once that is one the form can take.
func TestAsk(t *testing.T) {
	var runs, questions []string
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error {
		var form refund
		err := Ask(ctx, "Refund order 7?", &form)
		runs = append(runs, fmt.Sprintf("%q %d: %v", form.Reason, form.Amount, err))
		return err
	}))
	cs := dialUser(t, url, v2026, func(q *sdk.ElicitParams) *sdk.ElicitResult {
		questions = append(questions, q.Mode+": "+q.Message)
		// The rule on reason is one of Validate's alone, so the client lets "" through.
		reason := ""
		if len(questions) > 1 {
			reason = "late"
		}
		return &sdk.ElicitResult{Action: "accept", Content: map[string]any{"reason": reason, "amount": 50}}
	})
	if failed, text := callTool(t, cs, "refund", nil); failed || text != "done" {
		t.Errorf("failed %v, %q", failed, text)
	}
	if want := []string{"form: Refund order 7?", "form: Refund order 7?\n\nreason: length less than 1"}; !slices.Equal(questions, want) {
		t.Errorf("the user was asked %q, want %q", questions, want)
	}
	if want := []string{`"" 0: waiting for the user's answer`, `"" 0: waiting for the user's answer`, `"late" 50: <nil>`}; !slices.Equal(runs, want) {
		t.Errorf("the runs got %q, want %q", runs, want)
	}
}

// A form goes out as the schema is given, whose order a client shows it in. Without a form the user
// has nothing to fill in, also when the tool has one.
func TestQuestion(t *testing.T) {
	bare := func(ask func(context.Context) error) Tool {
		t := asking(ask)
		t.FormSchema = ""
		return t
	}
	const yesOrNo = `{"type":"object","properties":{}}`
	for name, tc := range map[string]struct {
		tool   func(func(context.Context) error) Tool
		form   any
		schema string
		answer string
	}{
		"a form":                         {asking, new(refund), refundSchema, accept},
		"no form in a tool that has one": {asking, nil, yesOrNo, `{"action":"accept","content":{}}`},
		"no form in one that has none":   {bare, nil, yesOrNo, `{"action":"accept"}`},
	} {
		url, _ := serve(t, server.New(nil), tc.tool(func(ctx context.Context) error { return Ask(ctx, `Refund "7"?`, tc.form) }))
		id, question := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
		if want := elicitation(`Refund "7"?`, tc.schema); question != want {
			t.Errorf("%s: asked %s, want %s", name, question, want)
		}
		if failed, text := sendCall(t, callRefund(t.Context(), url, v2026, forms, answered(id, tc.answer))); failed || text != "done" {
			t.Errorf("%s: failed %v, %q", name, failed, text)
		}
	}
}

// The form holds what the user filled in and what its schema says of the rest, and nothing it held
// before. An answer it cannot take is put to the user again, under the same id, with the reason.
func TestAnswerOfAForm(t *testing.T) {
	const preset = `{"reason":"preset","amount":7,"notify":false}`
	var got string
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error {
		form := refund{Reason: "preset", Amount: 7, Notify: new(bool)}
		err := Ask(ctx, "Refund order 7?", &form)
		b, _ := json.Marshal(form)
		got = string(b)
		return err
	}))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	for name, tc := range map[string]struct{ content, form, wrong string }{
		"everything":                 {`{"reason":"late","amount":50,"notify":true}`, `{"reason":"late","amount":50,"notify":true}`, ""},
		"an optional one left out":   {`{"reason":"late","amount":50}`, `{"reason":"late","amount":50}`, ""},
		"a default left out":         {`{"amount":50}`, `{"reason":"damaged","amount":50}`, ""},
		"nulls":                      {`{"reason":null,"amount":50,"notify":null}`, `{"reason":"damaged","amount":50}`, ""},
		"names the schema has not":   {`{"amount":50,"Notify":true,"REASON":"late","order":[8]}`, `{"reason":"damaged","amount":50}`, ""},
		"an integer over 2^53":       {`{"amount":9007199254740993}`, `{"reason":"damaged","amount":9007199254740993}`, ""},
		"a required one left out":    {`{"reason":"late"}`, "", "amount: required"},
		"a required one null":        {`{"reason":"late","amount":null}`, "", "amount: required"},
		"nothing":                    {`null`, "", "amount: required"},
		"another JSON type":          {`{"amount":"50"}`, "", "amount: expected integer, got string"},
		"a value Validate refuses":   {`{"amount":0}`, "", "amount: below minimum 1"},
		"one Validate alone does so": {`{"reason":"","amount":50}`, "", "reason: length less than 1"},
	} {
		call := callRefund(t.Context(), url, v2026, forms, answered(id, `{"action":"accept","content":`+tc.content+`}`))
		if tc.wrong == "" {
			if failed, text := sendCall(t, call); failed || text != "done" || got != tc.form {
				t.Errorf("%s: failed %v, %q; the form is %s, want %s", name, failed, text, got, tc.form)
			}
			continue
		}
		again, question := questionOf(t, call)
		if want := elicitation("Refund order 7?\n\n"+tc.wrong, refundSchema); again != id || question != want {
			t.Errorf("%s: asked %s as %s, want %s as %s", name, question, again, want, id)
		}
		if got != preset {
			t.Errorf("%s: the form is %s, want it left as %s", name, got, preset)
		}
	}
}

// An answer is one to the question it was given to: a call that puts another message or another form
// asks anew. Any server that runs the block takes it, as there is no session to keep it in.
func TestAnswerHoldsForItsQuestion(t *testing.T) {
	message, form := "Refund 50?", any(new(refund))
	ask := func(ctx context.Context) error { return Ask(ctx, message, form) }
	url, _ := serve(t, server.New(nil), asking(ask))
	other, _ := serve(t, server.New(nil), asking(ask))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	if failed, text := sendCall(t, callRefund(t.Context(), other, v2026, forms, answered(id, accept))); failed || text != "done" {
		t.Errorf("the other server: failed %v, %q", failed, text)
	}
	for _, change := range []struct {
		message string
		form    any
	}{{"Refund 5000?", new(refund)}, {"Refund 50?", nil}} {
		message, form = change.message, change.form
		anew, question := questionOf(t, callRefund(t.Context(), url, v2026, forms, answered(id, accept)))
		if anew == id || !strings.Contains(question, fmt.Sprintf(`"message":%q,`, message)) {
			t.Errorf("%q with form %T: asked %s as %s, want an id that is not %s", message, form, question, anew, id)
		}
		if failed, text := sendCall(t, callRefund(t.Context(), url, v2026, forms, answered(anew, accept))); failed || text != "done" {
			t.Errorf("%q with form %T: failed %v, %q", message, form, failed, text)
		}
	}
}

// What a client sends beside an answer to the question leaves that open, a state it makes up included.
func TestNoAnswer(t *testing.T) {
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", nil) }))
	id, question := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	for name, answers := range map[string]string{
		"none":                      `{}`,
		"one to another id":         answered("refund", accept),
		"no action of the protocol": answered(id, `{"action":"approve"}`),
		"one to another request":    answered(id, `{"role":"user","model":"m","content":{"type":"text","text":"accept"}}`),
		"a state":                   `{},"requestState":` + fmt.Sprintf("%q", answered(id, accept)),
	} {
		if again, got := questionOf(t, callRefund(t.Context(), url, v2026, forms, answers)); again != id || got != question {
			t.Errorf("%s: asked %s as %s, want %s as %s", name, got, again, question, id)
		}
	}
}

// The SDK takes a message that more text follows, and Ask finds the answer in it.
func TestAnswerBeforeMoreText(t *testing.T) {
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", nil) }))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	call := callRefund(t.Context(), url, v2026, forms, answered(id, accept))
	call.Body, call.ContentLength = io.NopCloser(io.MultiReader(call.Body, strings.NewReader(" x"))), call.ContentLength+2
	if failed, text := sendCall(t, call); failed || text != "done" {
		t.Errorf("failed %v, %q", failed, text)
	}
}

// A client from before 2026-07-28 does not make the call again, and one without forms has no user to
// ask: with these the call fails, and asks nobody.
func TestClientsThatCannotAsk(t *testing.T) {
	var err error
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error {
		err = Ask(ctx, "Refund order 7?", new(refund))
		return err
	}))
	for _, version := range versions {
		for capabilities, offered := range map[string]bool{
			`{}`:                                   false,
			`{"sampling":{}}`:                      false,
			`{"elicitation":{"url":{}}}`:           false,
			`{"elicitation":{}}`:                   true,
			forms:                                  true,
			`{"elicitation":{"form":{},"url":{}}}`: true,
		} {
			call := callRefund(t.Context(), url, version, capabilities, "null")
			if offered && version == v2026 {
				questionOf(t, call)
				continue
			}
			if failed, text := sendCall(t, call); !failed || text != "this needs the user's answer, and their client cannot ask them" || !errors.Is(err, ErrCannotAsk) {
				t.Errorf("%s with %s: failed %v, %q after %v", version, capabilities, failed, text, err)
			}
		}
	}
	cs := dialUser(t, url, "2025-11-25", func(*sdk.ElicitParams) *sdk.ElicitResult {
		t.Error("a client of 2025-11-25 was asked")
		return &sdk.ElicitResult{Action: "decline"}
	})
	if failed, text := callTool(t, cs, "refund", nil); !failed || !errors.Is(err, ErrCannotAsk) {
		t.Errorf("a client of 2025-11-25: failed %v, %q after %v", failed, text, err)
	}
}

// okWriter answers 200 in place of any other status.
type okWriter struct{ http.ResponseWriter }

func (w okWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w okWriter) WriteHeader(int)             { w.ResponseWriter.WriteHeader(http.StatusOK) }

// How the call ends is up to what the logic does with the error of Ask and to the middlewares around
// it. The access line has it, and nothing else is logged.
func TestEndOfACallThatAsks(t *testing.T) {
	ask := func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", nil) }
	wrapped := func(ctx context.Context) error { return fmt.Errorf("order 7: %w", ask(ctx)) }
	ignored := func(ctx context.Context) error { _ = ask(ctx); return nil }
	optional := func(ctx context.Context) error {
		if err := ask(ctx); !errors.Is(err, ErrDeclined) {
			return err
		}
		return nil
	}
	masked, settled, hidden := asking(ask), asking(ask), asking(ask)
	masked.Middlewares = server.NewChain(func(next http.Handler) http.Handler { return masking(next.ServeHTTP) })
	settled.Middlewares = server.NewChain(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(okWriter{w}, r) })
	})
	hidden.Middlewares = server.NewChain(func(next http.Handler) http.Handler { return opaque(next.ServeHTTP) })
	queued := tool("refund", func(w http.ResponseWriter, r *http.Request) {
		_ = ask(r.Context())
		answering(http.StatusAccepted, "queued")(w, r)
	})
	url, _ := serve(t, server.New(nil), asking(ask))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	const decline, cancel = `{"action":"decline"}`, `{"action":"cancel"}`
	const declined, cannot = "the user declined", "this needs the user's answer, and their client cannot ask them"
	for name, tc := range map[string]struct {
		tool                 Tool
		capabilities, answer string
		asks, failed         bool
		text                 string
		status               int64
	}{
		"open":                          {asking(ask), forms, "", true, false, "", 202},
		"open, wrapped":                 {asking(wrapped), forms, "", true, false, "", 202},
		"open, ignored":                 {asking(ignored), forms, "", false, false, "done", 200},
		"open, ignored with a 202":      {queued, forms, "", false, false, "queued", 202},
		"open, behind an opaque writer": {hidden, forms, "", true, false, "", 202},
		"open, masked by a middleware":  {masked, forms, "", false, true, "not found", 404},
		"open, made a 200 by one":       {settled, forms, "", false, false, `{"message":"waiting for the user's answer"}`, 200},
		"accepted":                      {asking(ask), forms, accept, false, false, "done", 200},
		"declined":                      {asking(ask), forms, decline, false, true, declined, 409},
		"declined, wrapped":             {asking(wrapped), forms, decline, false, true, declined, 409},
		"declined, as the logic allows": {asking(optional), forms, decline, false, false, "done", 200},
		"cancelled":                     {asking(ask), forms, cancel, false, true, declined, 409},
		"cancelled, as it allows":       {asking(optional), forms, cancel, false, false, "done", 200},
		"nobody to ask":                 {asking(ask), "{}", "", false, true, cannot, 412},
		"nobody to ask, wrapped":        {asking(wrapped), "{}", "", false, true, cannot, 412},
	} {
		t.Run(name, func(t *testing.T) {
			answers := "{}"
			if tc.answer != "" {
				answers = answered(id, tc.answer)
			}
			body, lines := logged(t, callRefund(t.Context(), "http://x/mcp/desk", v2026, tc.capabilities, answers), tc.tool)
			if tc.asks {
				questionIn(t, body)
			} else if failed, text := resultIn(t, body); failed != tc.failed || text != tc.text {
				t.Errorf("failed %v, %q; want %v, %q", failed, text, tc.failed, tc.text)
			}
			if len(lines) != 1 || lines[0]["tool"] != "refund" || lines[0]["tool_status"] != tc.status {
				t.Errorf("logged %v, want the access line alone, with tool_status %d", lines, tc.status)
			}
		})
	}
}

// A middleware that gives up on the handler has the last word: a question the handler answers with
// after that asks nobody.
func TestQuestionOfAHandlerGivenUpOn(t *testing.T) {
	gaveUp, ended := make(chan struct{}), make(chan struct{})
	late := asking(func(ctx context.Context) error {
		err := Ask(ctx, "Refund order 7?", nil)
		<-gaveUp
		return err
	})
	late.Middlewares = server.NewChain(func(next http.Handler) http.Handler {
		impatient := http.TimeoutHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(ended)
			next.ServeHTTP(w, r)
		}), time.Millisecond, "too slow")
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			impatient.ServeHTTP(w, r)
			close(gaveUp)
		})
	})
	url, _ := serve(t, server.New(nil), late)
	if failed, text := sendCall(t, callRefund(t.Context(), url, v2026, forms, "null")); !failed || text != "too slow" {
		t.Errorf("failed %v, %q, want the middleware's answer", failed, text)
	}
	receive(t, ended, "the end of the handler")
}

// Logic that puts two questions in one run is told so: a client sends the answers of the last round
// alone, and would be asked the two in turns for ever. The same question has the same answer.
func TestSecondQuestionOfARun(t *testing.T) {
	const want = "mcp: Ask put two questions in one call of tool refund, and a client sends the answer to the last one alone"
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", new(refund)) }))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	for answer, wantErr := range map[string]error{accept: nil, `{"action":"decline"}`: ErrDeclined} {
		var form, same refund
		var first, again error
		body, lines := logged(t, callRefund(t.Context(), "http://x/mcp/desk", v2026, forms, answered(id, answer)), asking(func(ctx context.Context) error {
			first, again = Ask(ctx, "Refund order 7?", &form), Ask(ctx, "Refund order 7?", &same)
			return Ask(ctx, "Refund order 8?", nil)
		}))
		if first != wantErr || again != wantErr || same != form || (form.Amount == 50) != (wantErr == nil) {
			t.Errorf("%s: %v with %+v, then %v with %+v", answer, first, form, again, same)
		}
		if failed, text := resultIn(t, body); !failed || text != "internal server error" {
			t.Errorf("%s: failed %v, %q", answer, failed, text)
		}
		if len(lines) != 2 || lines[0]["error"] != want || lines[1]["tool_status"] != int64(500) {
			t.Errorf("%s: logged %v, want %q", answer, lines, want)
		}
	}
}

// A mistake of the logic's fails the call and is logged, whether or not its client can ask: nobody is
// asked for an answer that has no place to go.
func TestMistakesWithAsk(t *testing.T) {
	with := func(form any) Tool {
		return asking(func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", form) })
	}
	bare := with(new(refund))
	bare.FormSchema = ""
	apart := asking(func(context.Context) error { return Ask(context.Background(), "Refund order 7?", nil) })
	for name, tc := range map[string]struct {
		tool Tool
		want string
	}{
		"no context of a call":       {apart, "mcp: Ask was called without the context of a tool call"},
		"a form in a tool with none": {bare, "mcp: Ask was given a form in tool refund, which has no `ask`"},
		"a form of another type":     {with(new(struct{ Amount int })), "mcp: Ask was given a *struct { Amount int } in tool refund, not the form its `ask` names: "},
		"a form by its value":        {with(refund{}), "mcp: Ask was given a mcp.refund in tool refund, not the form its `ask` names: want a pointer to a struct, not nil"},
		"a pointer to nil":           {with((*refund)(nil)), "mcp: Ask was given a *mcp.refund in tool refund, not the form its `ask` names: want a pointer to a struct, not nil"},
		"a pointer to another":       {with(new(*refund)), "mcp: Ask was given a **mcp.refund in tool refund, not the form its `ask` names: want a pointer to a struct, not nil"},
		"a pointer to no struct":     {with(new(map[string]any)), "mcp: Ask was given a *map[string]interface {} in tool refund, not the form its `ask` names: want a pointer to a struct, not nil"},
	} {
		for _, capabilities := range []string{forms, `{}`} {
			body, lines := logged(t, callRefund(t.Context(), "http://x/mcp/desk", v2026, capabilities, "null"), tc.tool)
			if failed, text := resultIn(t, body); !failed || text != "internal server error" {
				t.Errorf("%s, %s: failed %v, %q", name, capabilities, failed, text)
			}
			if len(lines) != 2 || !strings.HasPrefix(fmt.Sprint(lines[0]["error"]), tc.want) || lines[1]["tool_status"] != int64(500) {
				t.Errorf("%s, %s: logged %v, want %q", name, capabilities, lines, tc.want)
			}
		}
	}
}

// A form written by hand may have no Validate.
func TestFormWithoutValidate(t *testing.T) {
	var form struct {
		Reason string
		Amount int64
		Notify bool
	}
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", &form) }))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	if failed, text := sendCall(t, callRefund(t.Context(), url, v2026, forms, answered(id, accept))); failed || form.Reason != "damaged" || form.Amount != 50 {
		t.Errorf("failed %v, %q; the form is %+v", failed, text, form)
	}
}

// loudCodec decodes as the codec it holds, and shouts a reason.
type loudCodec struct{ server.JSONCodec }

func (c loudCodec) Decode(r io.Reader, v any) error {
	err := c.JSONCodec.Decode(r, v)
	if form, ok := v.(*refund); ok {
		form.Reason = strings.ToUpper(form.Reason)
	}
	return err
}

// The codec of the app decodes a form too.
func TestFormWithTheCodecOfTheApp(t *testing.T) {
	if err := server.SetGlobalJSONCodec(loudCodec{server.JSON()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.SetGlobalJSONCodec(nil) })
	var form refund
	url, _ := serve(t, server.New(nil), asking(func(ctx context.Context) error { return Ask(ctx, "Refund order 7?", &form) }))
	id, _ := questionOf(t, callRefund(t.Context(), url, v2026, forms, "null"))
	if failed, text := sendCall(t, callRefund(t.Context(), url, v2026, forms, answered(id, accept))); failed || form.Reason != "DAMAGED" {
		t.Errorf("failed %v, %q; the form is %+v", failed, text, form)
	}
}

// Calls that ask at once each have their own question and their own answer.
func TestParallelQuestions(t *testing.T) {
	const n = 100
	var running atomic.Int32
	all := make(chan struct{})
	refunds := tool("refund", func(w http.ResponseWriter, r *http.Request) {
		if running.Add(1) == n {
			close(all)
		}
		select {
		case <-all:
		case <-r.Context().Done():
		}
		var args struct{ Order int64 }
		_ = json.NewDecoder(r.Body).Decode(&args)
		var form refund
		if err := Ask(r.Context(), fmt.Sprintf("Refund order %d?", args.Order), &form); err != nil {
			server.WriteError(w, r, err)
			return
		}
		server.WriteResponse(w, r, http.StatusOK, fmt.Sprintf("%d for order %d", form.Amount, args.Order))
	})
	refunds.FormSchema = refundSchema
	url, _ := serve(t, server.New(nil), refunds)
	cs := dialUser(t, url, v2026, func(q *sdk.ElicitParams) *sdk.ElicitResult {
		var order int64
		_, _ = fmt.Sscanf(q.Message, "Refund order %d?", &order)
		return &sdk.ElicitResult{Action: "accept", Content: map[string]any{"reason": "late", "amount": 1000 + order}}
	})
	ctx, cancel := context.WithTimeout(t.Context(), guard)
	defer cancel()
	var calls sync.WaitGroup
	for order := range n {
		calls.Go(func() {
			res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "refund", Arguments: map[string]int{"order": order}})
			if err != nil {
				t.Errorf("order %d: %v", order, err)
				return
			}
			if failed, text := resultOf(t, res); failed || text != fmt.Sprintf("%d for order %d", 1000+order, order) {
				t.Errorf("order %d: failed %v, %q", order, failed, text)
			}
		})
	}
	calls.Wait()
}

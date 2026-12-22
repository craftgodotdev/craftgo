package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// A name the schema does not hold is refused at any depth, in its exact case, by the names that lead
// to it, the first of several. What the schema leaves open passes, and so does a value of another type
// than it says, which is the decoder's to refuse; arguments that are no object do not.
func TestUnknownNames(t *testing.T) {
	const line = `{"type":"object","properties":{"sku":{"type":"string"},"range":{"type":["object","null"],"properties":{"min":{"type":"integer"}},"additionalProperties":false}},"additionalProperties":false}`
	var s schema
	if err := json.Unmarshal([]byte(`{"type":"object","additionalProperties":false,"required":["id"],"properties":{
		"id":{"type":"string","allOf":[{"maxLength":8}]},
		"line":`+line+`,
		"lines":{"type":"array","items":`+line+`},
		"grid":{"type":"array","items":{"type":"array","items":`+line+`}},
		"byName":{"type":"object","propertyNames":{"minLength":1},"additionalProperties":`+line+`},
		"byDay":{"type":"object","additionalProperties":{"type":"object","additionalProperties":{"type":"array","items":`+line+`}}},
		"labels":{"type":"object","additionalProperties":{"type":"string"}},
		"meta":{},
		"empty":{"type":"object","additionalProperties":false},
		"open":{"type":"object","properties":{"line":`+line+`},"additionalProperties":true}
	}}`), &s); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		`{}`:                     "",
		`{"id":"7","line":null}`: "",
		`{"line":{"sku":"a","range":{"min":1}},"lines":[{"sku":"a"}],"grid":[[{"sku":"a"}]],"byName":{"x":{"sku":"a"}},"labels":{"any":"a"}}`: "",
		`{"nope":1}`:                   "nope: unknown field",
		`{"":1}`:                       ": unknown field",
		`{"ID":"7"}`:                   "ID: unknown field",
		`{"id":"7","Id":"8"}`:          "Id: unknown field",
		`{"line":{"qty":1}}`:           "line.qty: unknown field",
		`{"line":{"SKU":"a"}}`:         "line.SKU: unknown field",
		`{"line":{"range":{"max":1}}}`: "line.range.max: unknown field",
		`{"lines":[{"sku":"a"},{"sku":"b","qty":1}]}`:           "lines.qty: unknown field",
		`{"grid":[[],[{"range":{"max":1}}]]}`:                   "grid.range.max: unknown field",
		`{"byName":{"x":{"sku":"a"},"y":{"qty":1}}}`:            "byName.y.qty: unknown field",
		`{"byDay":{"mon":{"am":[{"qty":1}]}}}`:                  "byDay.mon.am.qty: unknown field",
		`{"open":{"any":1,"line":{"qty":1}}}`:                   "open.line.qty: unknown field",
		`{"empty":{"any":1}}`:                                   "empty.any: unknown field",
		`{"line":{"z":1,"a":1},"a":1}`:                          "line.z: unknown field",
		`{"line":{"qty":1},"line":{"sku":"a"}}`:                 "line.qty: unknown field",
		`{"meta":{"any":{"thing":1}},"open":{"any":1}}`:         "",
		`{"line":[{"qty":1}],"lines":{"qty":1},"id":{"qty":1}}`: "",
		`{"line":1e999,"lines":[true,null,"a",{"sku":[1]}]}`:    "",
		`[{"id":"7"}]`: "arguments: expected object",
		`"id"`:         "arguments: expected object",
		`null`:         "arguments: expected object",
	} {
		got := ""
		if err := s.check([]byte(args)); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
	for _, args := range []string{`{"id":`, `{"line":`, `{"line":{7:"a"}}`, `{"lines":[{} {}]}`, `{"line":{"sku":"a"]}`} {
		if s.check([]byte(args)) == nil {
			t.Errorf("%s: no error, want the decoder's", args)
		}
	}
}

// Arguments are not held decoded, which takes many times the memory of their text.
func TestLongArgumentsStayText(t *testing.T) {
	var s schema
	if err := json.Unmarshal([]byte(`{"properties":{"lines":{"items":{"additionalProperties":false}},"counts":{"items":{}}}}`), &s); err != nil {
		t.Fatal(err)
	}
	for list, item := range map[string]string{"lines": "{}", "counts": "1"} {
		args := []byte(`{"` + list + `":[` + item + strings.Repeat(","+item, 1<<16) + `]}`)
		if n := testing.AllocsPerRun(1, func() {
			if err := s.check(args); err != nil {
				t.Error(err)
			}
		}); n > 100 {
			t.Errorf("%v allocations for a list of %d times %s", n, 1<<16, item)
		}
	}
}

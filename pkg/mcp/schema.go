package mcp

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/craftgodotdev/craftgo/pkg/server"
)

// schema is the part of a JSON Schema that says which names an object takes. A generated schema says
// it in these three words, without $ref or anyOf.
type schema struct {
	Properties map[string]*schema `json:"properties"`
	Additional *schema            `json:"additionalProperties"`
	Items      *schema            `json:"items"`
	none       bool               // the schema `false`, which takes no value
}

// UnmarshalJSON reads an object, `true` or `false`.
func (s *schema) UnmarshalJSON(b []byte) error {
	if s.none = string(b) == "false"; s.none || string(b) == "true" {
		return nil
	}
	type object schema
	return json.Unmarshal(b, (*object)(s))
}

// open reports whether s takes every name, at any depth.
func (s *schema) open() bool {
	return s == nil || !s.none && s.Properties == nil && s.Additional.open() && s.Items.open()
}

// checked hands next the calls whose arguments s takes, and refuses any other. A body that a
// middleware has left empty or nil is next's to refuse.
func (s *schema) checked(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		args, err := io.ReadAll(r.Body)
		if args = bytes.TrimLeft(args, " \t\r\n"); err == nil && len(args) > 0 {
			err = s.check(args)
		}
		if err != nil {
			server.WriteValidationError(w, r, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(args))
		next.ServeHTTP(w, r)
	})
}

// check returns the error of arguments that are no object, or that hold a name s does not take, at
// any depth: a codec that is not strict drops one without a word.
func (s *schema) check(args []byte) error {
	if !bytes.HasPrefix(args, []byte("{")) {
		return errors.New("arguments: expected object")
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber() // else Token refuses a number out of a float64's range
	return s.names(dec)
}

// names reads the next value of dec, which path leads to, and returns the error of its first name s
// does not take. It goes token by token: decoded whole, a value takes many times its text's memory.
func (s *schema) names(dec *json.Decoder, path ...string) error {
	if s.open() {
		return dec.Decode(new(json.RawMessage)) // the whole value, unread
	}
	start, err := dec.Token()
	switch start {
	case json.Delim('{'):
		for err == nil && dec.More() {
			err = s.member(dec, path)
		}
	case json.Delim('['):
		for err == nil && dec.More() {
			err = s.Items.names(dec, path...)
		}
	default:
		return err
	}
	if err == nil {
		_, err = dec.Token()
	}
	return err
}

// member reads the next member of an object s describes as names reads a value.
func (s *schema) member(dec *json.Decoder, path []string) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	name := token.(string)
	path = append(path, name)
	value := cmp.Or(s.Properties[name], s.Additional)
	if value != nil && value.none {
		return errors.New(strings.Join(path, ".") + ": unknown field")
	}
	return value.names(dec, path...)
}

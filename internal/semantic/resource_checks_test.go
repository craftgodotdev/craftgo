package semantic

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/parser"
	"github.com/craftgodotdev/craftgo/internal/route"
	"github.com/craftgodotdev/craftgo/internal/wire"
)

// refusals returns each of diags as its position, code and message, and fails
// for a warning.
func refusals(t *testing.T, diags []Diagnostic) []string {
	t.Helper()
	var out []string
	for _, d := range diags {
		if !d.IsError() {
			t.Errorf("unexpected warning %v", d)
		}
		out = append(out, fmt.Sprintf("%d:%d %s %s", d.Pos.Line, d.Pos.Column, d.Code, d.Msg))
	}
	return out
}

// A resource takes the variables of its path, whatever binds them, and answers
// with any JSON, beside the tools and prompts of its block. Its path stands
// alone: a service, another block or a health check may have the same.
func TestResourceAccepted(t *testing.T) {
	mustClean(t, `scalar Text string
scalar Sku string @maxLength(8)
enum Kind { Book  Film }
type Item { @doc("x") id string  tags string[]  kind Kind? }
type Key<T> { @doc("x") id T  seen string[] @sensitive }
type Shelf { Key<Sku>  kind Kind  shelf uint8 @path  number int64 @path("no") }
type Empty {}
@prefix("/stores/{store}/mcp")
mcp Desk {
	@doc("x") tool One { request Key<string>  response Item }
	@doc("x") prompt Two { request Given  response Text }
	@doc("x") resource Item /items/{id} { request Key<int>  response Item }
	@doc("x") resource Latest /items/latest { response Kind }
	@doc("x") resource Shelf /items/{id}/{kind}/{shelf}/{no} { request Shelf  response Key<Item> }
	@doc("x") resource Any /{id} { request Key<Kind>  response Text }
	@doc("x") resource Policy { response Text }
	@doc("x") resource Rules { request Empty  response Text }
	@doc("x") @summary("Health") @deprecated("Use Policy.") @hidden @timeout(5s) resource Healthz { response Text }
}
type Given { id string }
mcp Other { @doc("x") resource Item /items/{id} { request Given  response Item } }
service S { get Item /items/{id} { request Given  response Item } }`)
}

// The path of a resource is refused as a method's is, where it is written, and
// so is the root path, which a method may have.
func TestResourcePathRejected(t *testing.T) {
	const cleaned = " - net/http cleans `.` and `..` out of a request path before matching, so no request would match"
	for path, want := range map[string][]string{
		"/a/..":          {`2:4 route/pattern resource A.One: net/http's ServeMux refuses the segment ".."` + cleaned},
		"/./a":           {`2:2 route/pattern resource A.One: net/http's ServeMux refuses the segment "."` + cleaned},
		"/{id}/a/{id}":   {"2:9 route/duplicate-path-var A.One route repeats the path variable {id}: net/http's ServeMux panics on a duplicate wildcard at registration. Rename one segment."},
		"/":              {"2:1 resource/path resource A.One has the path /, but its URI would be a://, which names nothing - give it a path with a name in it, or leave the path out"},
		"/.well-known/a": nil,
	} {
		request := ""
		if strings.Contains(path, "{id}") {
			request = "request R "
		}
		_, diags := Analyze(parseFiles(t, "type R { id string } mcp A { @doc(\"x\") tool Two {} @doc(\"x\") resource One\n"+path+" { "+request+"response R } }"))
		if got := refusals(t, diags); !slices.Equal(got, want) {
			t.Errorf("%s: diagnostics = %q, want %q", path, got, want)
		}
	}
}

// A resource does not name a variable as the @prefix of its block does: what the
// block's middlewares check would not be what the resource reads. The basePath is
// no part of the block's route, so its variables are free.
func TestResourceVariableOfTheRoute(t *testing.T) {
	for path, want := range map[string][]string{
		"/orders/{shop}":       {"2:9 {shop}"},
		"/{tenant}/x/{shop}":   {"2:13 {shop}"},
		"/orders/{id}":         nil,
		"/shop/tenant":         nil,
		"/orders/{shopId}/pay": nil,
	} {
		request := ""
		if vars := route.Vars(path); len(vars) > 0 {
			request = "request R "
		}
		src := "scalar Text string type R { " + strings.Join(append(route.Vars(path), ""), " string ") + "} @prefix(\"/shops/{shop}/mcp\") mcp A { @doc(\"x\") resource One\n" + path + " { " + request + "response Text } }"
		_, diags := AnalyzeProject(parseFiles(t, src), Options{BasePath: "/{tenant}/api"})
		for i, w := range want {
			at, name, _ := strings.Cut(w, " ")
			want[i] = at + " resource/path resource A.One has " + name + " in its path, and so has the route /shops/{shop}/mcp of its block: the middlewares of the block would read the value in the route, and the resource the one in its URI - rename one"
		}
		if got := refusals(t, diags); !slices.Equal(got, want) {
			t.Errorf("%s: diagnostics = %q, want %q", path, got, want)
		}
	}
}

// Two resources of a block, wherever in it they are declared, are refused when a
// real ServeMux refuses their paths together: each later one once, at its path
// or, with that of its name, at itself.
func TestResourcePathsOfOneURI(t *testing.T) {
	for _, c := range []struct {
		paths []string // "" for the path of the name: /one, /two, /three
		want  []string
	}{
		{[]string{"/p/{id}", "/p/{sku}"}, []string{"5:1 A.Two has the path /p/{sku}, and A.One /p/{id}"}},
		{[]string{"/p", "/p"}, []string{"5:1 A.Two has the path /p, and A.One /p"}},
		{[]string{"/p/{id}", "/{kind}/new"}, []string{"5:1 A.Two has the path /{kind}/new, and A.One /p/{id}"}},
		{[]string{"/two", ""}, []string{"4:11 A.Two has the path /two, and A.One /two"}},
		{[]string{"", "/one"}, []string{"5:1 A.Two has the path /one, and A.One /one"}},
		{[]string{"/{id}", "/{sku}", "/{no}"}, []string{"5:1 A.Two has the path /{sku}, and A.One /{id}", "7:1 A.Three has the path /{no}, and A.One /{id}"}},
		{[]string{"/p/{id}", "/p/new", "/{kind}/{id}"}, nil},
		{[]string{"/p", "/p/{id}", ""}, nil},
	} {
		types, members, patterns := "", "", []string(nil)
		for i, name := range []string{"One", "Two", "Three"}[:len(c.paths)] {
			path, request := c.paths[i], ""
			patterns = append(patterns, "GET "+route.ResourcePath(&ast.Method{Name: name}))
			if path != "" {
				patterns[i] = "GET " + path
			}
			if vars := route.Vars(path); len(vars) > 0 {
				types += fmt.Sprintf(" type R%d { %s string }", i, strings.Join(vars, " string "))
				request = fmt.Sprintf("request R%d ", i)
			}
			members += "\n@doc(\"x\") resource " + name + "\n" + path + " { " + request + "response Text }"
		}
		first, rest, _ := strings.Cut(members[1:], "\n@doc")
		_, diags := Analyze(parseFiles(t, "scalar Text string"+types+" mcp A {\n"+first+" } extend mcp A {\n@doc"+rest+" }"))
		if refused := muxRefuses(patterns...); refused != (c.want != nil) {
			t.Fatalf("net/http refuses %q: %v, want %v", patterns, refused, c.want != nil)
		}
		var want []string
		for _, w := range c.want {
			at, msg, _ := strings.Cut(w, " ")
			want = append(want, at+" resource/path resource "+msg+": a URI can match both and neither is more specific, so a read could mean either - give one a literal segment of its own")
		}
		if got := refusals(t, diags); !slices.Equal(got, want) {
			t.Errorf("%q: diagnostics = %q, want %q", c.paths, got, want)
		}
		for _, d := range diags {
			if len(d.Related) != 1 || d.Related[0].Pos.Line >= d.Pos.Line {
				t.Errorf("%q: related = %+v, want the earlier path", c.paths, d.Related)
			}
		}
	}
}

// The one path two names give their resources is the names' fault, which the
// rules on those report.
func TestResourcePathsOfOneName(t *testing.T) {
	for names, code := range map[string]string{
		"GetURL GetURL": CodeServiceDuplicateMethod, "GetURL GetUrl": CodeMethodNameClash, "ListSKUs ListSkUs": CodeMethodNameClash,
	} {
		first, second, _ := strings.Cut(names, " ")
		src := fmt.Sprintf(`scalar Text string mcp A { @doc("x") resource %s { response Text } @doc("x") resource %s { response Text } }`, first, second)
		expectError(t, src, code)
		expectNoCode(t, src, CodeResourcePath)
	}
	const noWord = `scalar Text string mcp A { @doc("x") resource _ { response Text } }`
	expectMessage(t, expectError(t, noWord, CodeDeclNameCase), `resource name "_" must start with an uppercase letter`)
	expectNoCode(t, noWord, CodeResourcePath)
}

// Two resources whose files are in two directories are refused for the one path
// of their names, unless a client knows both by one name, and always for one that
// is written.
func TestResourcePathsOfTwoGroups(t *testing.T) {
	const (
		tail  = ": a URI can match both and neither is more specific, so a read could mean either - give one a literal segment of its own"
		clash = `3:11 tool/name-clash resources "GetURL" and "GetUrl" of mcp A are both get_url to an AI client - rename one`
	)
	for resources, want := range map[[2]string][]string{
		{"ListSKUs", "ListSkUs"}:      {"3:11 resource/path resource A.ListSkUs has the path /list-sk-us, and A.ListSKUs /list-sk-us" + tail},
		{"GetURL", "GetUrl"}:          {clash},
		{"GetURL", "GetUrl /get-url"}: {clash, "3:27 resource/path resource A.GetUrl has the path /get-url, and A.GetURL /get-url" + tail},
		{"GetURL /get-url", "GetUrl"}: {"3:11 resource/path resource A.GetUrl has the path /get-url, and A.GetURL /get-url" + tail, clash},
		{"GetURL /p", "GetUrl /p"}:    {clash, "3:27 resource/path resource A.GetUrl has the path /p, and A.GetURL /p" + tail},
	} {
		_, diags := Analyze(parseFiles(t, fmt.Sprintf(`scalar Text string mcp A { @doc("x") resource %s { response Text } }
@group("old") extend mcp A {
@doc("x") resource %s { response Text } }`, resources[0], resources[1])))
		if got := refusals(t, diags); !slices.Equal(got, want) {
			t.Errorf("%q: diagnostics = %q, want %q", resources, got, want)
		}
	}
}

// A resource the parser left without a name has no URI to judge, and two of the
// root path are told of that alone.
func TestResourcePathsReportedOnce(t *testing.T) {
	unnamed := parser.New("a.craftgo", "package a mcp File { resource /p/{id} {}\nresource /p/{id} {} }").Parse()
	if _, diags := Analyze([]*ast.File{unnamed}); slices.ContainsFunc(diags, func(d Diagnostic) bool { return strings.HasPrefix(d.Code, "resource/") }) {
		t.Errorf("resources without a name: diagnostics = %v, want none of their URIs", diags)
	}
	_, diags := Analyze(parseFiles(t, `scalar Text string mcp A { @doc("x") resource One / { response Text } @doc("x") resource Two / { response Text } }`))
	if len(diags) != 2 || !strings.Contains(diags[0].Msg, "A.One has the path /, but") || !strings.Contains(diags[1].Msg, "A.Two has the path /, but") {
		t.Errorf("root paths: diagnostics = %v, want one for each", diags)
	}
}

// The URI of a resource takes its scheme from the name of its block, so a block
// with resources, in an extend block too, is no `File`: it is refused once.
func TestResourceScheme(t *testing.T) {
	const (
		taken  = "a client takes such a URI for a page of the web or a file on a disk"
		letter = "a scheme starts with a letter"
	)
	for name, want := range map[string]struct{ scheme, why string }{
		"HTTP": {"http", taken}, "Https": {"https", taken}, "File": {"file", taken}, "file_": {"file", taken},
		"_1Desk": {"1desk", letter}, "_": {"", letter},
		"Files": {}, "FileDesk": {}, "Http2": {}, "_Desk": {}, "Git": {},
	} {
		tools := "mcp " + name + " { @doc(\"x\") tool One {} @doc(\"x\") prompt Two { response Text } }"
		extend := "\nextend mcp " + name + " { @doc(\"x\") resource Three { response Text } @doc(\"x\") resource Four { response Text } }"
		expectNoCode(t, "scalar Text string\n"+tools, CodeResourceScheme)
		_, diags := Analyze(parseFiles(t, "scalar Text string\n"+tools+extend))
		var got []string
		for _, d := range diags {
			if d.Code != CodeResourceScheme {
				continue
			}
			if !d.IsError() || d.Pos.Line != 2 || d.Pos.Column != 1 || len(d.Related) != 1 || d.Related[0].Pos.Line != 3 {
				t.Errorf("%s: got %+v, want an error at the block related to its first resource", name, d)
			}
			got = append(got, d.Msg)
		}
		var wants []string
		if want.why != "" {
			wants = []string{fmt.Sprintf("mcp %s has resources, and its name gives their URIs the scheme %q, but %s - rename the block", name, want.scheme, want.why)}
		}
		if !slices.Equal(got, wants) {
			t.Errorf("%s: diagnostics = %q, want %q", name, got, wants)
		}
	}
}

// A field of a resource's request that no variable of its path gives a value is
// refused at the request, whatever type, mixin or argument spells it, and the
// variable it takes the place of is not reported beside it.
func TestResourceRequestRejected(t *testing.T) {
	const (
		alone = ", but a resource is read by its URI alone - "
		noVar = " is no variable of its path /p/{id}" + alone + "have {%s} in the path, or give the resource a type without it"
		bound = " binds @%s" + alone + "drop the binding and have {%s} in the path, or give the resource a type without it"
	)
	for name, c := range map[string]struct {
		types, ref string
		want       []string
	}{
		"plain":           {"type R { id string  lang string? }", "R", []string{"R.lang" + fmt.Sprintf(noVar, "lang")}},
		"another name":    {"type R { sku string }", "R", []string{"R.sku" + fmt.Sprintf(noVar, "sku")}},
		"path":            {"type R { sku string @path }", "R", []string{"R.sku" + fmt.Sprintf(noVar, "sku")}},
		"named path":      {`type R { id string @path("sku") }`, "R", []string{"R.id" + fmt.Sprintf(noVar, "sku")}},
		"query":           {"type R { id string  lang string @query }", "R", []string{"R.lang" + fmt.Sprintf(bound, "query", "lang")}},
		"header":          {`type R { id string @header("X-Id") }`, "R", []string{"R.id" + fmt.Sprintf(bound, "header", "id")}},
		"cookie":          {`type R { id string  sid string @cookie("sid") }`, "R", []string{"R.sid" + fmt.Sprintf(bound, "cookie", "sid")}},
		"body":            {"type R { id string @body }", "R", []string{"R.id" + fmt.Sprintf(bound, "body", "id")}},
		"form":            {"type R { id string  part string @form }", "R", []string{"R.part" + fmt.Sprintf(bound, "form", "part")}},
		"struct and file": {"type N { v int } type R { id string  n N[]  up file }", "R", []string{"R.n" + fmt.Sprintf(noVar, "n"), "R.up" + fmt.Sprintf(noVar, "up")}},
		"mixin":           {"type In { lang string } type R { In  id string }", "R", []string{"R.lang" + fmt.Sprintf(noVar, "lang")}},
		"argument":        {"type Box<T> { id string  v T }", "Box<int[]>", []string{"Box<int[]>.v" + fmt.Sprintf(noVar, "v")}},
	} {
		t.Run(name, func(t *testing.T) {
			_, diags := Analyze(parseFiles(t, c.types+"\nscalar Text string mcp A { @doc(\"x\") tool Two {} @doc(\"x\") resource One /p/{id} {\nrequest "+c.ref+" response Text } }"))
			var want []string
			for _, w := range c.want {
				field, fault, _ := strings.Cut(w, " ")
				want = append(want, "3:9 resource/request field "+field+" of resource A.One "+fault)
			}
			if got := refusals(t, diags); !slices.Equal(got, want) {
				t.Errorf("diagnostics = %q, want %q", got, want)
			}
		})
	}
}

// One variable gives one field its value: a second is refused once, at the type
// when it binds both itself.
func TestResourceVariableHeldTwice(t *testing.T) {
	for types, want := range map[string]string{
		`type R { id string  same string @path("id") }`:             `2:9 resource/request fields R.id and R.same of resource A.One both hold {id} of its path - keep one`,
		`type In { same string @path("id") } type R { In  id int }`: `2:9 resource/request fields R.same and R.id of resource A.One both hold {id} of its path - keep one`,
		`type R { a string @path("id")  b string @path("id") }`:     `1:32 binding/duplicate-wire-name R.b: @path("id") reuses a wire name`,
	} {
		_, diags := Analyze(parseFiles(t, types+" scalar Text string mcp A { @doc(\"x\") resource One /p/{id} {\nrequest R response Text } }"))
		if got := refusals(t, diags); len(got) != 1 || !strings.HasPrefix(got[0], want) {
			t.Errorf("%s: diagnostics = %q, want one %s", types, got, want)
		}
	}
}

// Each variable of a resource's path needs a field, and a resource with one a
// request.
func TestResourceVariableWithoutField(t *testing.T) {
	for clause, want := range map[string]string{
		"":          "resource A.One: path declares {id}, {no} but no request struct - path values won't reach logic. Declare a request struct with a `<name> string @path` (or matching field name) to bind.",
		"request R": "resource A.One: path segment {no} has no matching field in request type",
	} {
		_, diags := Analyze(parseFiles(t, "type R { id string } scalar Text string mcp A { @doc(\"x\")\nresource One /p/{id}/{no} { "+clause+" response Text } }"))
		if got := refusals(t, diags); !slices.Equal(got, []string{"2:1 " + CodePathParamMissing + " " + want}) {
			t.Errorf("%q: diagnostics = %q, want one %s: %s", clause, got, CodePathParamMissing, want)
		}
	}
}

// What no segment of a path carries is refused in the field of a resource's
// variable as in a method's; an argument a mixin gives the field, once.
func TestResourceVariableTypes(t *testing.T) {
	const (
		auto = "1:%d binding/type field %s.id auto-binds to the path segment {id}, but @path requires a non-optional, non-array string/bool/int*/uint*/float* field (or a scalar/enum wrapping one) - got "
		own  = "binding/type field Key<%s>.id: @path requires a non-optional, non-array string/bool/int*/uint*/float* field (or a scalar/enum wrapping one) - got %[1]s"
	)
	for types, want := range map[string]string{
		"type R { id string? }":                                         "1:10 decorator/conflict field R.id auto-binds to the path segment {id}, which a matched route always supplies - drop the optional `?` (a path parameter is never absent).",
		"type R { id string @nullable }":                                "1:10 decorator/conflict field R.id auto-binds to the path segment {id}, but @nullable makes it a pointer while the path binder writes a plain string - drop @nullable (a path parameter has no null form).",
		"type R { id string[] }":                                        fmt.Sprintf(auto, 10, "R") + "string[]",
		"type R { id datetime }":                                        fmt.Sprintf(auto, 10, "R") + "datetime",
		"type R { id file }":                                            fmt.Sprintf(auto, 10, "R") + "file",
		"type Key<T> { id T } type R { Key<int[]> }":                    fmt.Sprintf(auto, 15, "R") + "int[]",
		"type Key<T> { id T @path } type R { Key<int[]> }":              "1:37 " + fmt.Sprintf(own, "int[]"),
		"type N { v int } type Key<T> { id T @path } type R { Key<N> }": "1:54 " + fmt.Sprintf(own, "N"),
	} {
		_, diags := Analyze(parseFiles(t, types+"\nscalar Text string mcp A { @doc(\"x\") resource One /p/{id} { request R response Text } }"))
		if got := refusals(t, diags); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: diagnostics = %q, want %q", types, got, want)
		}
	}
	_, diags := Analyze(parseFiles(t, `type Key<T> { id T @path } type R { Key<int[]> } scalar Text string
mcp A { @doc("x") resource One /p/{id} { request R response Text } @doc("x") resource Two /q/{id} { request R response Text } }
service S { get One /p/{id} { request R response Text } }`))
	if got := refusals(t, diags); len(got) != 1 {
		t.Errorf("a type two resources and a method take: diagnostics = %q, want one", got)
	}
	for _, arg := range []string{"int[]", "file"} {
		_, diags = Analyze(parseFiles(t, `type Key<T> { id T @path } scalar Text string mcp A { @doc("x") resource One /p/{id} {
request Key<`+arg+`> response Text } }`))
		if got := refusals(t, diags); !slices.Equal(got, []string{"2:9 " + fmt.Sprintf(own, arg)}) {
			t.Errorf("an argument %s of the request: diagnostics = %q, want one at it", arg, got)
		}
	}
}

// Only a `type` has fields to hold the variables of a path; the type that would
// hold the value of another is told, or a string for one no path carries.
func TestResourceRequestMustBeAType(t *testing.T) {
	const decls = "scalar Text string scalar Blob bytes enum Mood { Merry }\n"
	for ref, c := range map[string]struct{ kind, value string }{
		"int": {"built-in primitive", "int"}, "file": {"built-in primitive", "string"}, "datetime": {"built-in primitive", "string"},
		"Text": {"scalar", "Text"}, "Blob": {"scalar", "string"}, "Mood": {"enum", "Mood"},
	} {
		_, diags := Analyze(parseFiles(t, decls+"mcp A { @doc(\"x\") resource One /p/{id} { request "+ref+" response Text } }"))
		want := fmt.Sprintf("2:50 binding/type request type %q is a %s, which has no fields to hold the variables of a resource's path - wrap it in a type (`type Req { value %s }`)", ref, c.kind, c.value)
		if got := refusals(t, diags); !slices.Equal(got, []string{want}) {
			t.Errorf("request %s: diagnostics = %q, want %q", ref, got, want)
		}
	}
}

// A resource answers with one JSON message, as a tool does, and always answers.
func TestResourceResponseRejected(t *testing.T) {
	const (
		types   = `type Q { q string @query } type In { list Q[] } type F { f file } type C { sid cookie @cookie("sid") } type R { v int }`
		message = ", but a resource's response is one JSON message"
		noParam = " with no path, query, header, cookie or form part - drop the binding, or give the resource a type without it"
		builtin = "4:10 binding/type response type %q is a built-in primitive, which names no generated type to encode as a response body - wrap it in a type (`type Resp { value %s }`)"
	)
	for clause, want := range map[string]string{
		"":                 "3:11 resource/response resource A.One has no response, but a client reads a resource for what it holds - respond with a type, or with a scalar over string for a text",
		"response Q":       "4:10 resource/response response Q of resource A.One binds Q.q with @query" + message + noParam,
		"response In":      "4:10 resource/response response In of resource A.One binds In.list.q with @query" + message + noParam,
		"response C":       "4:10 resource/response response C of resource A.One binds C.sid with @cookie" + message + noParam,
		"response F":       "4:10 binding/file-position response F of resource A.One holds a `file` at F.f" + message + " - send the content as `bytes`",
		"response string":  fmt.Sprintf(builtin, "string", "string"),
		"response file":    fmt.Sprintf(builtin, "file", "bytes"),
		"response cookie":  fmt.Sprintf(builtin, "cookie", "string"),
		"response Missing": `4:10 ref/unknown-symbol unknown type "Missing"`,
	} {
		_, diags := Analyze(parseFiles(t, types+"\nmcp A { @doc(\"x\") tool Two { response R }\n@doc(\"x\") resource One {\n"+clause+" } }"))
		if got := refusals(t, diags); len(got) != 1 || !strings.HasPrefix(got[0], want) {
			t.Errorf("%q: diagnostics = %q, want one %q", clause, got, want)
		}
	}
}

// The key and the content of a resource are resolved where they are declared,
// and what is wrong with them is told where the resource names them.
func TestResourceAcrossPackages(t *testing.T) {
	got := projectReport(t, map[string]string{
		"shared/s.craftgo": `package shared
scalar Text string
scalar Sku string
enum Kind { Book }
type Key<T> { id Sku  kind Kind  extra T @path }
type Lang { lang Text }
type Page<T> { items T[] }
type Tagged { tag Text @header }`,
		"a.craftgo": `package a
type Local { shared.Key<shared.Text>  no int }
type Text { v int }
type Loose { shared.Lang  id shared.Sku }
mcp A {
	@doc("x") resource One /p/{id}/{kind}/{extra}/{no} { request Local response shared.Page<Text> }
	@doc("x") resource Two /q/{id}/{kind}/{extra} { request shared.Key<shared.Kind> response shared.Text }
	@doc("x") resource Three /r/{id} { request Loose response shared.Text }
	@doc("x") resource Four /s/{id}/{kind}/{extra} { request shared.Key<Text> response shared.Page<shared.Tagged> }
}`,
	})
	want := []string{
		"a.craftgo:8 resource/request field Loose.lang of resource A.Three is no variable of its path /r/{id}",
		"a.craftgo:9 binding/type field shared.Key<Text>.extra: @path requires a non-optional",
		"a.craftgo:9 resource/response response shared.Page<shared.Tagged> of resource A.Four binds shared.Page<shared.Tagged>.items.tag with @header",
	}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %q, want %q", got, want)
	}
}

// The fields of a resource's request ride its own path alone: one named like a
// variable of the block's route holds none.
func TestResourceVariablesBindThePath(t *testing.T) {
	pkg := mustClean(t, `scalar Text string
type R { sku string  number int @path("no")  seen int @sensitive }
@prefix("/stores/{store}/{other}") mcp A { @doc("x") resource One /p/{sku}/{no} { request R response Text } }`)
	want := map[string]struct {
		binding wire.Binding
		auto    bool
	}{"sku": {wire.BindPath, true}, "number": {wire.BindPath, false}, "seen": {wire.BindSensitive, false}}
	fields := RequestFields(pkg.Services["A"].Methods[0], pkg, PackageResolver(pkg), nil)
	if len(fields) != len(want) {
		t.Fatalf("resource One has %d fields, want %d", len(fields), len(want))
	}
	for _, rf := range fields {
		if w := want[rf.Field.Name]; rf.Binding != w.binding || rf.AutoBound != w.auto {
			t.Errorf("%s binds %s (auto %v), want %s (auto %v)", rf.Field.Name, rf.Binding, rf.AutoBound, w.binding, w.auto)
		}
	}
	if _, diags := Analyze(parseFiles(t, `scalar Text string type R { other string }
@prefix("/stores/{store}/{other}") mcp A { @doc("x") resource One /p { request R response Text } }`)); len(diags) != 1 || diags[0].Code != CodeResourceRequest {
		t.Errorf("a field named like a variable of the block's route: diagnostics = %v, want one %s", diags, CodeResourceRequest)
	}
}

// The texts a client reads of a listed resource are searched for the tools they
// name, as a prompt's are. It gets none of a variable of the path.
func TestResourceTextsRead(t *testing.T) {
	const resource = " mcp A { @doc(\"x\") resource One /p/{id} { request R response Text } }"
	for name, c := range map[string]struct {
		src  string
		read bool
	}{
		"resource":        {"mcp A {\n@doc(TEXT)\nresource One { response Text } }", true},
		"variable":        {"type R {\n@doc(TEXT)\nid string }" + resource, false},
		"request":         {"\n@doc(TEXT)\ntype R { id string }" + resource, false},
		"variable's type": {"\n@doc(TEXT)\nscalar Id string type R { id Id }" + resource, false},
		"hidden resource": {"mcp A {\n@doc(TEXT)\n@hidden resource One { response Text } }", false},
		"response":        {"\n@doc(TEXT)\nscalar Note string mcp A { @doc(\"x\") resource One { response Note } }", false},
	} {
		src := strings.Replace(c.src, "TEXT", `"Call open_ticket."`, 1) + ` scalar Text string mcp Desk { @doc("x") tool OpenTicket {} }`
		_, diags := Analyze(parseFiles(t, src))
		var want []string
		if c.read {
			want = []string{"2 @doc names open_ticket, but mcp A lists no tool of that name - an AI that reads it would try to call it"}
		}
		if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) || len(diags) != len(want) {
			t.Errorf("%s: diagnostics = %v, want %q", name, diags, want)
		}
	}
}

// A listed resource and a variable of its path are names a text may use, near
// the name of a tool elsewhere or not; a @hidden resource is none, and no
// resource is a tool another block's text could name.
func TestResourceNamesInTexts(t *testing.T) {
	const design = `scalar Text string
type R { itemNo string @path("item_no") }
@doc(TEXT)
mcp A {
	@doc("x") tool ListItems {}
	@doc("x") resource ItemPage /items/{item_no} { request R response Text }
	@doc("x") @hidden resource PriceList { response Text }
}
mcp B { @doc("x") tool ItemPages {} @doc("x") tool ItemNow {} @doc("x") tool PriceLists {} @doc("x") resource ReturnRules { response Text } }`
	for text, want := range map[string][]string{
		"Read item_page, or ItemPage, after list_items.": nil,
		"The item_no is on the label.":                   nil,
		"Read return_rules.":                             nil,
		"Read price_list.":                               {"3 @doc names price_list, but mcp A lists no tool of that name - an AI that reads it would try to call it"},
	} {
		_, diags := Analyze(parseFiles(t, strings.Replace(design, "TEXT", fmt.Sprintf("%q", text), 1)))
		if got := warned(diags, CodeToolUnknownName); !slices.Equal(got, want) || len(diags) != len(want) {
			t.Errorf("%s: diagnostics = %v, want %q", text, diags, want)
		}
	}
}

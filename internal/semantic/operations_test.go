package semantic

import (
	"strings"
	"testing"
)

func TestOperationIDDuplicateExplicitRejected(t *testing.T) {
	_, diags := Analyze(parseFiles(t, `service S {
	@operationId("doThing")
	get A /a {}
	@operationId("doThing")
	get B /b {}
}`))
	d := findCode(diags, CodeDuplicateOperation)
	if d == nil {
		t.Fatalf("got %v", codes(diags))
	}
	if !strings.Contains(d.Msg, "doThing") {
		t.Errorf("msg = %q", d.Msg)
	}
}

func TestOperationIDOverrideEqualsAutoRejected(t *testing.T) {
	_, diags := Analyze(parseFiles(t, `service S {
	get ListUsers /u {}
	@operationId("ListUsers")
	get Other /o {}
}`))
	if findCode(diags, CodeDuplicateOperation) == nil {
		t.Fatalf("got %v", codes(diags))
	}
}

func TestOperationIDUniqueClean(t *testing.T) {
	mustClean(t, `service S {
	get A /a {}
	@operationId("custom")
	get B /b {}
}`)
}

// A method name shared by two services gets a service-prefixed operation base (`AList`).
func TestOperationBaseNameServicePrefixesShared(t *testing.T) {
	pkg, diags := Analyze(parseFiles(t, `service A { get List /a {} }
service B { get List /b {} }`))
	if d := findCode(diags, CodeDuplicateOperation); d != nil {
		t.Fatalf("auto-prefixing should avoid a collision, got %q", d.Msg)
	}
	counts := MethodNameCounts(pkg)
	if got := OperationBaseName("A", pkg.Services["A"].Methods[0], counts); got != "AList" {
		t.Errorf("shared method name should be service-prefixed, got %q", got)
	}
}

// An explicit @operationId repeated across packages is rejected.
func TestProjectOperationIDCrossPkgExplicitDup(t *testing.T) {
	root, files := projectFixture(t, map[string]string{
		"alpha/a.craftgo": `package alpha
type AResp { ok bool }
service AlphaService {
	@operationId("getThing")
	get Foo /foo { response AResp }
}`,
		"beta/b.craftgo": `package beta
type BResp { ok bool }
service BetaService {
	@operationId("getThing")
	get Bar /bar { response BResp }
}`,
	})
	_, diags := AnalyzeProject(files, Options{DesignRoot: root})
	if findCode(diags, CodeDuplicateOperation) == nil {
		t.Errorf("cross-package explicit operationId dup should be flagged; got %v", codes(diags))
	}
}

// Auto operation ids that share a method name across packages do not collide.
func TestProjectOperationIDCrossPkgAutoNoFalsePositive(t *testing.T) {
	root, files := projectFixture(t, map[string]string{
		"alpha/a.craftgo": `package alpha
type AResp { ok bool }
service AlphaService { get GetUser /a/u { response AResp } }`,
		"beta/b.craftgo": `package beta
type BResp { ok bool }
service BetaService { get GetUser /b/u { response BResp } }`,
	})
	_, diags := AnalyzeProject(files, Options{DesignRoot: root})
	if d := findCode(diags, CodeDuplicateOperation); d != nil {
		t.Errorf("auto ids are service-prefixed in the merged doc; must not collide: %s", d.Msg)
	}
}

// A hidden method has no operation in the document, so it may share an
// operationId with a documented one or another hidden one.
func TestOperationIDSharedWithHiddenClean(t *testing.T) {
	mustClean(t, `service S {
	@hidden
	@operationId("getUser")
	get GetUserV1 /v1/u {}
	@operationId("getUser")
	get GetUser /v2/u {}
}
@hidden
extend service S {
	@operationId("getUser")
	get GetUserV0 /v0/u {}
}`)
}

// A tool is no operation: its name neither gives a method of that name a
// service prefix nor takes an operationId.
func TestToolIsNoOperation(t *testing.T) {
	pkg := mustClean(t, `service S {
	get List /l {}
	@operationId("SList")
	get Other /o {}
	@operationId("Find")
	get Search /s {}
}
mcp A {
	@doc("x")
	tool List {}
	@doc("x")
	tool Find {}
}`)
	counts := MethodNameCounts(pkg)
	if got := OperationBaseName("S", pkg.Services["S"].Methods[0], counts); got != "List" || counts["Find"] != 0 {
		t.Errorf("operation base = %q with counts %v, want List and no tool counted", got, counts)
	}
}

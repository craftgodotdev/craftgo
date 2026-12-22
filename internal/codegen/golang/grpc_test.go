package golang

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/designopts"
	"github.com/craftgodotdev/craftgo/internal/protodesign"
)

// The server layer and each RPC's method and logic scaffold match their goldens.
func TestGRPCLayersArePinned(t *testing.T) {
	cfg := scaffoldConfig(t)
	svc := greeter(t, loadProtos(t, cfg))
	imps := grpcImportsFor(cfg, svc)
	server, err := renderGo(tmpl("grpc_server.tmpl"), buildGRPCServerData(svc, imps))
	if err != nil {
		t.Fatal(err)
	}
	expectGolden(t, "grpc-server.go", string(server))
	for _, m := range svc.Methods {
		method, err := renderGo(tmpl("grpc_method.tmpl"), buildGRPCMethodData(svc, m, imps))
		if err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
		expectGolden(t, "grpc-"+m.File+".go", string(method))
		logic, err := renderScaffold(tmpl("service.tmpl"), buildGRPCServiceData(svc, m, imps))
		if err != nil {
			t.Fatalf("%s logic: %v", m.Name, err)
		}
		expectGolden(t, "grpc-service-"+m.File+".go", string(logic))
	}
}

// The server package is regenerated; the logic scaffolds are the user's
// once written.
func TestGRPCLogicIsWrittenOnceAndServersAlways(t *testing.T) {
	cfg := scaffoldConfig(t)
	set := loadProtos(t, cfg)
	svc := greeter(t, set)
	root := t.TempDir()
	for _, gen := range []func(*protodesign.Set, *config.Config, string) error{generateGRPCServers, generateGRPCServices} {
		if err := gen(set, cfg, root); err != nil {
			t.Fatal(err)
		}
	}
	out := outputsOf(cfg)
	logic := out.service.sub(svc.Dir).at(root, "say_hello.go")
	server := out.grpc.sub(svc.Dir).at(root, "say_hello.go")
	for _, p := range []string{logic, server} {
		if err := os.WriteFile(p, []byte("package greet // edited\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, gen := range []func(*protodesign.Set, *config.Config, string) error{generateGRPCServers, generateGRPCServices} {
		if err := gen(set, cfg, root); err != nil {
			t.Fatal(err)
		}
	}
	if body, _ := os.ReadFile(logic); !strings.Contains(string(body), "// edited") {
		t.Error("the logic scaffold was overwritten")
	}
	if body, _ := os.ReadFile(server); strings.Contains(string(body), "// edited") {
		t.Error("the server layer was not regenerated")
	}
	if _, err := os.Stat(out.grpc.sub(svc.Dir).at(root, "server.go")); err != nil {
		t.Error("server.go missing")
	}
}

// protoSet compiles a throwaway design holding one proto.
func protoSet(t *testing.T, cfg *config.Config, proto string) *protodesign.Set {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "x", "x.proto"), []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := protodesign.Load(context.Background(), root, designopts.ProtoOptions(cfg, root))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// An RPC whose file or logic type collides with another generated name is rejected.
func TestValidateProtoOutputsRejectsCollidingRPCNames(t *testing.T) {
	cfg := scaffoldConfig(t)
	for proto, want := range map[string]string{
		"syntax = \"proto3\";\npackage x;\nservice S { rpc Server(R) returns (R); }\nmessage R {}\n":                         "rpc Server would generate file server.go",
		"syntax = \"proto3\";\npackage x;\nservice S { rpc Get(R) returns (R); rpc NewGet(R) returns (R); }\nmessage R {}\n": "generate a logic constructor and a logic type of one name, NewGetService",
		"syntax = \"proto3\";\npackage x;\nservice S { rpc Logger(R) returns (R); }\nmessage R {}\n":                         "rpc Logger is named like the log.Logger",
		"syntax = \"proto3\";\npackage x;\nservice S { rpc RunTest(R) returns (R); }\nmessage R {}\n":                        "rpc RunTest would generate file run_test.go, but the go command builds a `_test.go` file only for tests",
	} {
		err := ValidateProtoOutputs(nil, protoSet(t, cfg, proto), cfg)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	ok := protoSet(t, cfg, "syntax = \"proto3\";\npackage x;\nservice S { rpc Get(R) returns (R); rpc NewServer(R) returns (R); }\nmessage R {}\n")
	if err := ValidateProtoOutputs(nil, ok, cfg); err != nil {
		t.Errorf("distinct names rejected: %v", err)
	}
}

// A proto service and a DSL service or mcp block that would share one logic
// directory are rejected before anything is written.
func TestValidateProtoOutputsRejectsASharedServiceDirectory(t *testing.T) {
	cfg := scaffoldConfig(t)
	set := loadProtos(t, cfg)
	clash := analyzeProject(t, "package hello\ntype Hi { id string }\nservice Greeter {\n\tget Hi /hi { response Hi }\n}")
	err := ValidateProtoOutputs(clash, set, cfg)
	if err == nil || !strings.Contains(err.Error(), "greet.Greeter and service Greeter both generate into ./internal/service/greeter") {
		t.Fatalf("err = %v", err)
	}
	other := analyzeProject(t, "package hello\ntype Hi { id string }\nservice Hello {\n\tget Hi /hi { response Hi }\n}")
	if err := ValidateProtoOutputs(other, set, cfg); err != nil {
		t.Fatalf("distinct names rejected: %v", err)
	}
	if err := ValidateProtoOutputs(other, nil, cfg); err != nil {
		t.Fatalf("no protos rejected: %v", err)
	}
	block := analyzeProject(t, "package hello\nmcp Greeter {\n\t@doc(\"Say hi.\")\n\ttool Hi {}\n}")
	err = ValidateProtoOutputs(block, set, cfg)
	if err == nil || !strings.Contains(err.Error(), "greet.Greeter and mcp Greeter both generate into ./internal/service/greeter") {
		t.Fatalf("err = %v", err)
	}
	grouped := analyzeProject(t, "package hello\nmcp Greeter {}\n@group(\"tools\")\nextend mcp Greeter {\n\t@doc(\"Say hi.\")\n\ttool Hi {}\n}")
	if err := ValidateProtoOutputs(grouped, set, cfg); err != nil {
		t.Fatalf("a block without a tool in its own directory rejected: %v", err)
	}

	// Under fileCase camel, directories that differ only in case are one on a case-insensitive
	// file system.
	camel := scaffoldConfig(t)
	camel.Output.FileCase = "camel"
	protos := protoSet(t, camel, "syntax = \"proto3\";\npackage x;\nservice Userapi { rpc Do(R) returns (R); }\nmessage R {}\n")
	dsl := analyzeProject(t, "package hello\ntype Hi { id string }\nservice UserApi {\n\tget Hi /hi { response Hi }\n}")
	err = ValidateProtoOutputs(dsl, protos, camel)
	if err == nil || !strings.Contains(err.Error(), "x.Userapi and service UserApi generate into ./internal/service/userapi and ./internal/service/userApi, one directory on a case-insensitive file system") {
		t.Fatalf("err = %v", err)
	}
	block = analyzeProject(t, "package hello\nmcp UserApi {\n\t@doc(\"Say hi.\")\n\ttool Hi {}\n}")
	err = ValidateProtoOutputs(block, protos, camel)
	if err == nil || !strings.Contains(err.Error(), "x.Userapi and mcp UserApi generate into") {
		t.Fatalf("err = %v", err)
	}
}

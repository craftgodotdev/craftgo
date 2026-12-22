package golang

import (
	"fmt"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/config"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/protodesign"
	"github.com/craftgodotdev/craftgo/internal/semantic"
)

// grpcImports bundles the import paths one proto service's files use, and the project's module.
type grpcImports struct {
	PB         string
	Service    string
	Svccontext string
	Module     string
}

// pbAlias is the import alias of a proto service's own pb package.
const pbAlias = "pb"

// grpcServerFile is the base name of the file holding the server struct.
const grpcServerFile = "server"

// grpcServerData is the template input for grpc_server.tmpl.
type grpcServerData struct {
	Package    string
	Service    string
	FullName   string
	ImportDecl string
}

// grpcMethodData is the template input for grpc_method.tmpl.
type grpcMethodData struct {
	Package     string
	Method      string
	FullMethod  string
	ServiceName string
	// Doc heads the method's doc comment ([docHead]) with the RPC's proto comment.
	Doc        []string
	Sig        grpcSignature
	ImportDecl string
}

func grpcImportsFor(cfg *config.Config, svc *protodesign.Service) grpcImports {
	out := outputsOf(cfg)
	return grpcImports{
		PB:         svc.PBImport,
		Service:    out.service.sub(svc.Dir).pkg,
		Svccontext: out.svccontext.pkg,
		Module:     cfg.Package,
	}
}

// generateGRPCServers writes each proto service's server package under output.grpc: server.go
// and one file per RPC.
func generateGRPCServers(protos *protodesign.Set, cfg *config.Config, projectRoot string) error {
	for _, svc := range protos.Services {
		dir := outputsOf(cfg).grpc.sub(svc.Dir)
		imps := grpcImportsFor(cfg, svc)
		if err := writeGo(dir.at(projectRoot, grpcServerFile+".go"), tmpl("grpc_server.tmpl"), buildGRPCServerData(svc, imps)); err != nil {
			return err
		}
		for _, m := range svc.Methods {
			if err := writeGo(dir.at(projectRoot, m.File+".go"), tmpl("grpc_method.tmpl"), buildGRPCMethodData(svc, m, imps)); err != nil {
				return err
			}
		}
	}
	return nil
}

func buildGRPCServerData(svc *protodesign.Service, imps grpcImports) grpcServerData {
	set := newImportSet(imps.Module, nil, goImport{}, nil)
	set.fixed(pbAlias, imps.PB)
	set.use(imps.Svccontext)
	return grpcServerData{
		Package:    svc.Package,
		Service:    svc.Name,
		FullName:   svc.FullName,
		ImportDecl: set.decl(),
	}
}

func buildGRPCMethodData(svc *protodesign.Service, m *protodesign.Method, imps grpcImports) grpcMethodData {
	set := grpcImportSet(imps.Module, svc, grpcMethodNames)
	sig := buildGRPCSignature(m, set.protoType(m.In), set.protoType(m.Out))
	if sig.IsUnary {
		set.use("context")
	} else {
		set.use(grpcImport)
	}
	set.use(rpcImport)
	set.fixed("service", imps.Service)
	return grpcMethodData{
		Package:     svc.Package,
		Method:      m.Name,
		FullMethod:  m.FullMethod,
		ServiceName: idents.LogicTypeName(m.Name),
		Doc:         docHead(m.Doc),
		Sig:         sig,
		ImportDecl:  set.decl(),
	}
}

// generateGRPCServices writes each RPC's gen-once logic scaffold under output.service, rendered
// from service.tmpl.
func generateGRPCServices(protos *protodesign.Set, cfg *config.Config, projectRoot string) error {
	for _, svc := range protos.Services {
		dir := outputsOf(cfg).service.sub(svc.Dir)
		imps := grpcImportsFor(cfg, svc)
		for _, m := range svc.Methods {
			if err := writeGoOnce(dir.at(projectRoot, m.File+".go"), tmpl("service.tmpl"), buildGRPCServiceData(svc, m, imps)); err != nil {
				return err
			}
		}
	}
	return nil
}

// grpcNotImplemented is what a new gRPC stub returns: the Unimplemented status.
const grpcNotImplemented = `status.Error(codes.Unimplemented, "not implemented")`

// buildGRPCServiceData renders the logic stub of an RPC from the template the HTTP stubs use.
func buildGRPCServiceData(svc *protodesign.Service, m *protodesign.Method, imps grpcImports) serviceData {
	set := grpcImportSet(imps.Module, svc, serviceNames)
	sig := buildGRPCSignature(m, set.protoType(m.In), set.protoType(m.Out))
	set.use(grpcCodesImport)
	set.use(grpcStatusImport)
	return serviceData{
		Package:        svc.Package,
		Service:        svc.Name,
		Method:         m.Name,
		ServiceName:    idents.LogicTypeName(m.Name),
		Doc:            docHead(m.Doc),
		Entry:          []string{grpcEntry(svc.Name, m)},
		Sig:            sig.Logic,
		NotImplemented: grpcNotImplemented,
		ImportDecl:     stubImportDecl(set, sig.Logic, imps.Svccontext),
	}
}

// grpcImportSet returns the set of a file of svc, in module, whose template binds names: svc's own
// messages under [pbAlias].
func grpcImportSet(module string, svc *protodesign.Service, names []string) *importSet {
	return newImportSet(module, nil, goImport{Alias: pbAlias, Path: svc.PBImport}, names)
}

// protoType spells a message as `<alias>.<Name>`, importing its package: the set's own messages
// under their fixed alias, another package's under its Go package name.
func (s *importSet) protoType(ref protodesign.TypeRef) string {
	alias := ref.Package
	if ref.ImportPath == s.home.Path {
		alias = s.home.Alias
	}
	return s.add(alias, ref.ImportPath) + "." + ref.Name
}

// ValidateProtoOutputs rejects gRPC output that would collide: an RPC file named like the server
// struct's or one the go command treats apart, a logic type named like another RPC's constructor
// (`X` beside `NewX`), an RPC named like the log.Logger its logic type embeds, or a proto service
// writing into the output.service directory of a DSL service or mcp block.
func ValidateProtoOutputs(proj *semantic.Project, protos *protodesign.Set, cfg *config.Config) error {
	if protos == nil {
		return nil
	}
	for _, svc := range protos.Services {
		rpcs := map[string]bool{}
		for _, m := range svc.Methods {
			if m.File == grpcServerFile {
				return fmt.Errorf("%s: rpc %s would generate file %s.go, which holds the server struct - rename it", svc.FullName, m.Name, grpcServerFile)
			}
			if m.Name == idents.LogicEmbed {
				return fmt.Errorf("%s: rpc %s is named like the log.Logger its logic type embeds - rename it", svc.FullName, m.Name)
			}
			if why := idents.GoFileProblem(m.File); why != "" {
				return fmt.Errorf("%s: rpc %s would generate file %s.go, but %s - rename it", svc.FullName, m.Name, m.File, why)
			}
			rpcs[m.Name] = true
		}
		for _, m := range svc.Methods {
			if rival := idents.LogicRival(m.Name); rpcs[rival] {
				return fmt.Errorf("%s: rpcs %s and %s generate a logic constructor and a logic type of one name, %s - rename one", svc.FullName, m.Name, rival, idents.LogicConstructorName(m.Name))
			}
		}
	}
	// A case-insensitive file system holds two directories that differ only in case as one.
	owners := map[string]segment{}
	for s := range projectSegments(proj, cfg.Output.FileCase) {
		owners[strings.ToLower(s.dir)] = s
	}
	for _, svc := range protos.Services {
		if owner, ok := owners[strings.ToLower(svc.Dir)]; ok {
			if owner.dir != svc.Dir {
				return fmt.Errorf("proto service %s and %s %s generate into %s/%s and %s/%s, one directory on a case-insensitive file system - rename one", svc.FullName, owner.svc.Primary.Keyword(), owner.name, cfg.Output.Service, svc.Dir, cfg.Output.Service, owner.dir)
			}
			return fmt.Errorf("proto service %s and %s %s both generate into %s/%s - rename one", svc.FullName, owner.svc.Primary.Keyword(), owner.name, cfg.Output.Service, svc.Dir)
		}
	}
	return nil
}

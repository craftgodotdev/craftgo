package semantic

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/craftgodotdev/craftgo/internal/ast"
	"github.com/craftgodotdev/craftgo/internal/idents"
	"github.com/craftgodotdev/craftgo/internal/lexer"
	"github.com/craftgodotdev/craftgo/internal/route"
)

// declSite is one declaration of a name and the package holding it.
type declSite struct {
	pkg string
	pos lexer.Position
}

// checkProjectMiddlewareUniqueness rejects a middleware name declared in
// more than one package, as a bare reference resolves project-wide, and
// middlewares of distinct names whose scaffolds write one file.
func (c *projectChecks) checkProjectMiddlewareUniqueness() {
	sites := map[string][]declSite{}
	for pkgName, pkg := range c.proj.Packages {
		for name, m := range pkg.Middlewares {
			if m == nil {
				continue
			}
			sites[name] = append(sites[name], declSite{pkg: pkgName, pos: m.Pos})
		}
	}
	c.reportCrossPackageDuplicates(sites, CodeMiddlewareCollision,
		"middleware %q is declared in multiple packages - names are global; rename or qualify references")
	byFile := map[string][]string{}
	for name := range sites {
		file := idents.MiddlewareFileName(name, c.fileCase) + ".go"
		byFile[file] = append(byFile[file], name)
	}
	for _, file := range slices.Sorted(maps.Keys(byFile)) {
		names := byFile[file]
		if len(names) < 2 {
			continue
		}
		slices.Sort(names)
		var reports []siteReport
		for _, name := range names {
			for _, s := range sites[name] {
				reports = append(reports, siteReport{
					pos:  s.pos,
					msg:  fmt.Sprintf("middlewares %s all write the scaffold %s - rename all but one", quotedNames(names), file),
					note: fmt.Sprintf("middleware %q in package %q", name, s.pkg),
				})
			}
		}
		c.reportEverySite(CodeMiddlewareCollision, reports)
	}
}

// quotedNames renders names quoted and comma-separated.
func quotedNames(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}
	return strings.Join(quoted, ", ")
}

// reportCrossPackageDuplicates reports every site of a name declared in more
// than one package, relating the others, in an order stable across runs.
func (c *projectChecks) reportCrossPackageDuplicates(sites map[string][]declSite, code, msg string) {
	for _, name := range slices.Sorted(maps.Keys(sites)) {
		occs := sites[name]
		if len(occs) < 2 {
			continue
		}
		sort.Slice(occs, func(i, j int) bool {
			if occs[i].pkg != occs[j].pkg {
				return occs[i].pkg < occs[j].pkg
			}
			if occs[i].pos.Filename != occs[j].pos.Filename {
				return occs[i].pos.Filename < occs[j].pos.Filename
			}
			return occs[i].pos.Offset < occs[j].pos.Offset
		})
		reports := make([]siteReport, len(occs))
		for i, o := range occs {
			reports[i] = siteReport{pos: o.pos, msg: fmt.Sprintf(msg, name), note: "also declared in package " + o.pkg}
		}
		c.reportEverySite(code, reports)
	}
}

// segClaim is what one service or mcp block, by its primary declaration svc,
// puts into one output directory, where each member scaffolds `<name>.go`;
// group is "" for its own directory.
type segClaim struct {
	pkg     string
	svc     *ast.ServiceDecl
	group   string
	pos     lexer.Position
	members []*ast.Method
}

// segOwner is a member and the claim that puts it into a directory.
type segOwner struct {
	claim  segClaim
	member *ast.Method
}

// String names o in a diagnostic, such as `method "List" of service "Orders"`.
func (o segOwner) String() string {
	return fmt.Sprintf("%s %q of %s %q", o.member.Noun(), o.member.Name, o.claim.svc.Keyword(), o.claim.svc.Name)
}

// blockNoun returns what a diagnostic calls any one of the blocks that share a
// directory: a service, or a block when an mcp block is among them.
func blockNoun(claims []segClaim) string {
	if slices.ContainsFunc(claims, func(c segClaim) bool { return c.svc.MCP }) {
		return "block"
	}
	return "service"
}

// memberNoun returns what a diagnostic calls any one of owners' members; see
// [commonNoun].
func memberNoun(owners []segOwner) string {
	members := make([]*ast.Method, len(owners))
	for i, o := range owners {
		members[i] = o.member
	}
	return commonNoun(members...)
}

// blockMemberNoun returns what a diagnostic calls any one of sd's members; see
// [commonNoun]. Those an empty block would hold are methods or tools.
func blockMemberNoun(sd *ast.ServiceDecl) string {
	members := sd.Methods()
	switch {
	case len(members) > 0:
		return commonNoun(members...)
	case sd.MCP:
		return "tool"
	}
	return "method"
}

// commonNoun returns what a diagnostic calls any one of members: what each is
// called, or a member when they are of several kinds.
func commonNoun(members ...*ast.Method) string {
	noun := members[0].Noun()
	if slices.ContainsFunc(members, func(m *ast.Method) bool { return m.Noun() != noun }) {
		return "member"
	}
	return noun
}

// checkProjectGroupChecks rejects an output directory shared by services or
// mcp blocks of different DSL packages, or by two declaring one member name. An
// `extend` with no primary in its package claims none: it is reported as an
// orphan.
func (c *projectChecks) checkProjectGroupChecks() {
	claims := map[string][]segClaim{}
	for pkgName, pkg := range c.proj.Packages {
		if pkg == nil {
			continue
		}
		for svcName, si := range pkg.Services {
			if si == nil || si.Primary == nil {
				continue
			}
			for seg, claim := range serviceSegmentClaims(pkgName, svcName, si, c.fileCase) {
				claims[seg] = append(claims[seg], claim)
			}
		}
	}
	for _, seg := range slices.Sorted(maps.Keys(claims)) {
		occs := claims[seg]
		// occs comes from map iteration; sort it for stable output.
		sort.Slice(occs, func(i, j int) bool {
			if occs[i].pkg != occs[j].pkg {
				return occs[i].pkg < occs[j].pkg
			}
			return occs[i].svc.Name < occs[j].svc.Name
		})
		c.reportMethodNameClashes(seg, occs)
		if len(occs) < 2 {
			continue
		}
		c.reportGroupPackageStraddle(seg, occs)
		c.reportGroupMemberCollisions(seg, occs)
	}
}

// reportGroupPackageStraddle reports every service and mcp block sharing seg,
// relating the others, when they come from more than one DSL package.
func (c *projectChecks) reportGroupPackageStraddle(seg string, occs []segClaim) {
	first := occs[0].pkg
	straddles := false
	for _, o := range occs {
		if o.pkg != first {
			straddles = true
			break
		}
	}
	if !straddles {
		return
	}
	reports := make([]siteReport, len(occs))
	for i, o := range occs {
		reports[i] = siteReport{
			pos: o.pos,
			msg: fmt.Sprintf(
				"%s %q (package %q) shares output directory %q with a %s from another package - generated files take their Go package from the DSL package, so the directory would hold two different `package` declarations and fail to compile; sharing a @group is fine within one DSL package, otherwise give them separate groups",
				o.svc.Keyword(), o.svc.Name, o.pkg, seg, blockNoun(occs)),
			note: fmt.Sprintf("%s %q in package %q also emits here (%s)", o.svc.Keyword(), o.svc.Name, o.pkg, claimSource(o)),
			peer: o.pkg,
		}
	}
	c.reportEverySite(CodeGroupPackageStraddle, reports)
}

// reportGroupMemberCollisions reports each member whose name is declared by
// more than one service or mcp block sharing seg.
func (c *projectChecks) reportGroupMemberCollisions(seg string, occs []segClaim) {
	byName := map[string][]segOwner{}
	for _, o := range occs {
		for _, m := range o.members {
			byName[m.Name] = append(byName[m.Name], segOwner{claim: o, member: m})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		owners := byName[name]
		if len(owners) < 2 {
			continue
		}
		reports := make([]siteReport, len(owners))
		for i, o := range owners {
			reports[i] = siteReport{
				pos: o.member.Pos,
				msg: fmt.Sprintf(
					"%s collides with another %s's %s of the same name in shared output directory %q - stubs are one file per member and the generated function is named after it, so both would claim %s.go and declare the same function; rename one or split the group",
					o, blockNoun(occs), memberNoun(owners), seg, idents.FileName(name, c.fileCase)),
				note: fmt.Sprintf("also declared by %s %q, which emits here (%s)", o.claim.svc.Keyword(), o.claim.svc.Name, claimSource(o.claim)),
			}
		}
		c.reportEverySite(CodeGroupMethodCollision, reports)
	}
}

// reportMethodNameClashes reports, among the members scaffolded into seg, one Go
// package, one named like the log.Logger each logic type embeds or writing a
// file the go command treats apart and, at every site, those of distinct names
// that write one file, and each pair whose logic constructor and logic type
// share a name. A name declared twice is left to the duplicate-name and group
// rules.
func (c *projectChecks) reportMethodNameClashes(seg string, occs []segClaim) {
	byName := map[string]segOwner{}
	byFile := map[string][]segOwner{}
	var firsts []segOwner
	for _, o := range occs {
		for _, m := range o.members {
			if _, dup := byName[m.Name]; dup {
				continue
			}
			ow := segOwner{claim: o, member: m}
			byName[m.Name] = ow
			firsts = append(firsts, ow)
			base := idents.FileName(m.Name, c.fileCase)
			if why := idents.GoFileProblem(base); why != "" {
				c.diag(m.Pos, lexer.SeverityError, CodeMethodFileName,
					"%s writes %s.go in output directory %q, but %s - rename the %s", ow, base, seg, why, m.Noun())
			}
			byFile[base+".go"] = append(byFile[base+".go"], ow)
		}
	}
	report := func(owners []segOwner, msg string) {
		reports := make([]siteReport, len(owners))
		for i, o := range owners {
			reports[i] = siteReport{pos: o.member.Pos, msg: msg, note: o.String()}
		}
		c.reportEverySite(CodeMethodNameClash, reports)
	}
	for _, file := range slices.Sorted(maps.Keys(byFile)) {
		if owners := byFile[file]; len(owners) > 1 {
			names := make([]string, len(owners))
			for i, o := range owners {
				names[i] = o.member.Name
			}
			report(owners, fmt.Sprintf("%ss %s all write %s in output directory %q - rename all but one",
				memberNoun(owners), quotedNames(names), file, seg))
		}
	}
	for _, o := range firsts {
		name := o.member.Name
		if name == idents.LogicEmbed {
			c.diag(o.member.Pos, lexer.SeverityError, CodeMethodNameClash,
				"%s is named like the log.Logger its logic type %s embeds - rename it", o, idents.LogicTypeName(name))
		}
		if rival, ok := byName[idents.LogicRival(name)]; ok {
			pair := []segOwner{o, rival}
			report(pair, fmt.Sprintf("%ss %q and %q both generate %s in output directory %q: the constructor of %s and the logic type of %s - rename one",
				memberNoun(pair), name, rival.member.Name, idents.LogicConstructorName(name), seg, idents.LogicTypeName(name), rival.member.Name))
		}
	}
}

// claimSource says, for diagnostics, how the service or mcp block of c came to
// emit into its directory: its `@group`, or its own name.
func claimSource(c segClaim) string {
	if c.group == "" {
		return "its own " + c.svc.Keyword() + " directory, no @group"
	}
	return fmt.Sprintf("@group(%q)", c.group)
}

// serviceSegmentClaims returns, by segment, each output directory si's blocks
// put members into; blocks sharing one merge into a claim.
func serviceSegmentClaims(pkgName, svcName string, si *ServiceInfo, fileCase string) map[string]segClaim {
	out := map[string]segClaim{}
	if si == nil {
		return out
	}
	add := func(block *ast.ServiceDecl, group string) {
		members := block.Methods()
		if len(members) == 0 {
			return
		}
		seg := route.OutputSegment(svcName, group, fileCase)
		claim, seen := out[seg]
		if !seen {
			claim = segClaim{pkg: pkgName, svc: si.Primary, group: group, pos: groupAnchor(block)}
		}
		claim.members = append(claim.members, members...)
		out[seg] = claim
	}
	for _, b := range si.blocks() {
		add(b, si.blockGroup(b))
	}
	return out
}

// groupAnchor returns the position a shared-directory diagnostic points at:
// the block's own `@group` decorator when it has one, else the block itself.
func groupAnchor(block *ast.ServiceDecl) lexer.Position {
	if block == nil {
		return lexer.Position{}
	}
	for _, d := range block.Decorators {
		if d != nil && d.Name == "group" {
			return d.Pos
		}
	}
	return block.Pos
}

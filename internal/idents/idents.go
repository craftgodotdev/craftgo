// Package idents converts DSL names into Go identifiers, generated file
// names and symbol prefixes, and tells how far two names are apart.
package idents

import (
	"fmt"
	"strconv"
	"strings"
)

// commonInitialisms lists the words GoFieldName writes fully upper-cased: `id` → `ID`.
var commonInitialisms = map[string]bool{
	"id": true, "url": true, "uri": true, "api": true, "http": true,
	"https": true, "json": true, "xml": true, "tcp": true, "udp": true,
	"dns": true, "db": true, "sql": true, "csv": true, "tls": true,
	"ssl": true, "sha": true, "md5": true, "cdn": true, "dom": true,
	"pdf": true, "gif": true, "jpeg": true, "png": true, "xss": true,
	"csrf": true, "cpu": true, "gpu": true, "ram": true, "os": true,
	"io": true, "eof": true, "ip": true, "mac": true, "utf8": true,
	"ascii": true,
}

// GoFieldName converts a lower, snake or camel case DSL field name into an
// exported Go identifier with common initialisms upper-cased: `user_id` → `UserID`.
func GoFieldName(name string) string {
	parts := SplitFieldName(name)
	var sb strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		if commonInitialisms[strings.ToLower(p)] {
			sb.WriteString(strings.ToUpper(p))
			continue
		}
		sb.WriteString(strings.ToUpper(p[:1]))
		sb.WriteString(strings.ToLower(p[1:]))
	}
	return sb.String()
}

// SplitFieldName splits s into words on `_`, `-` and camelCase boundaries.
// A run of capitals stays one word until the capital that starts a lowercase
// word: `HTTPRequest` → `HTTP`, `Request`.
func SplitFieldName(s string) []string { return splitWords(s, false) }

// splitWords is [SplitFieldName]; plurals keeps a plural acronym one word:
// `ListSKUs` → `List`, `SKUs`, not `List`, `SK`, `Us`.
func splitWords(s string, plurals bool) []string {
	if s == "" {
		return nil
	}
	runes := []rune(s)
	var parts []string
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			parts = append(parts, current.String())
			current.Reset()
		}
	}
	isUpper := func(r rune) bool { return r >= 'A' && r <= 'Z' }
	isLower := func(r rune) bool { return r >= 'a' && r <= 'z' }
	for i, r := range runes {
		if r == '_' || r == '-' {
			flush()
			continue
		}
		if i > 0 {
			prev := runes[i-1]
			switch {
			case isUpper(r) && isLower(prev):
				flush()
			case isUpper(r) && isUpper(prev) && i+1 < len(runes) && isLower(runes[i+1]):
				if !plurals || !endsPlural(current.String(), runes[i:]) {
					flush()
				}
			}
		}
		current.WriteRune(r)
	}
	flush()
	return parts
}

// endsPlural reports whether rest, what follows the capitals caps in a name,
// opens with the end of a plural acronym: the `Us` of `SKUs`. An `As` or `Is`
// before another word is a word itself behind three capitals or a common
// initialism, `PDFAsImage`, and ends an acronym behind fewer, `APIsByOwner`.
func endsPlural(caps string, rest []rune) bool {
	switch {
	case rest[1] != 's' || len(rest) > 2 && rest[2] >= 'a' && rest[2] <= 'z':
		return false
	case len(rest) > 2 && (rest[0] == 'A' || rest[0] == 'I'):
		return len(caps) < 3 && !commonInitialisms[strings.ToLower(caps)]
	}
	return true
}

// KebabCase lowercases the words of [SplitFieldName] and joins them with `-`:
// `GetUser` → `get-user`. A digit→letter boundary is not a word break:
// `ListV2Items` → `list-v2items`.
func KebabCase(s string) string { return FileName(s, FileCaseKebab) }

// Values of `output.fileCase`, the case of generated file and directory names.
const (
	FileCaseKebab = "kebab"
	FileCaseSnake = "snake"
	FileCaseCamel = "camel"
	// DefaultFileCase applies when output.fileCase is unset.
	DefaultFileCase = FileCaseSnake
)

// FileName renders a DSL identifier as a file or directory name in the given
// `output.fileCase`: "snake" → `create_user`, "camel" → `createUser`, "kebab"
// → `create-user`; "" is [DefaultFileCase].
func FileName(name, style string) string {
	return FileNameWords(style, SplitFieldName(name))
}

// ToolName returns the name AI clients know a member of an mcp block by, in
// snake_case whatever `output.fileCase` says: `TrackParcel` → `track_parcel`. It
// keeps the plural acronym a file name tears: `ListSKUs` → `list_skus`, in
// `list_sk_us.go`.
func ToolName(name string) string {
	return FileNameWords(FileCaseSnake, splitWords(name, true))
}

// ToolTitle returns the words of a member's [ToolName], or of the name of a field
// or an enum value a form asks for, as a title, an acronym as it is written:
// `TrackParcel` → `Track parcel`, `ListSKUs` → `List SKUs`, `giftWrap` → `Gift wrap`.
func ToolTitle(name string) string {
	words := splitWords(name, true)
	for i, w := range words {
		switch lower := strings.ToLower(w); {
		case i == 0:
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		case w[1:] == lower[1:]:
			words[i] = lower
		}
	}
	return strings.Join(words, " ")
}

// FileNameWords is [FileName] for pre-split words, so a caller can append a
// literal word: kebab `auth-middleware`, snake `auth_middleware`, camel `authMiddleware`.
func FileNameWords(style string, words []string) string {
	lowered := make([]string, len(words))
	for i, w := range words {
		lowered[i] = strings.ToLower(w)
	}
	if style == "" {
		style = DefaultFileCase
	}
	switch style {
	case FileCaseSnake:
		return strings.Join(lowered, "_")
	case FileCaseCamel:
		var b strings.Builder
		for i, w := range lowered {
			if i > 0 && w != "" {
				w = strings.ToUpper(w[:1]) + w[1:]
			}
			b.WriteString(w)
		}
		return b.String()
	default:
		return strings.Join(lowered, "-")
	}
}

// Collision is a group of DSL field names in one struct that map to the same
// Go identifier under [GoFieldName].
type Collision struct {
	// DSLNames are the colliding DSL spellings, in source order.
	DSLNames []string
	// CanonicalGoName is the shared Go identifier, kept bare by the first name.
	CanonicalGoName string
	// ResolvedGoNames holds the emitted Go name of each DSLNames entry.
	ResolvedGoNames []string
}

// DedupGoFieldNames returns the Go names for a struct's DSL field names, in
// source order, and one [Collision] per group mapping to the same name. The
// first name of a group keeps the bare Go name; later ones get `_2`, `_3`, ...
func DedupGoFieldNames(dslNames []string) (resolved []string, collisions []Collision) {
	resolved = make([]string, len(dslNames))
	groups := map[string][]int{}
	canonicalOrder := []string{}
	for i, n := range dslNames {
		go_ := GoFieldName(n)
		if _, seen := groups[go_]; !seen {
			canonicalOrder = append(canonicalOrder, go_)
		}
		groups[go_] = append(groups[go_], i)
	}
	for _, canonical := range canonicalOrder {
		indices := groups[canonical]
		switch len(indices) {
		case 1:
			resolved[indices[0]] = canonical
		default:
			c := Collision{CanonicalGoName: canonical}
			for rank, idx := range indices {
				c.DSLNames = append(c.DSLNames, dslNames[idx])
				if rank == 0 {
					resolved[idx] = canonical
				} else {
					resolved[idx] = canonical + "_" + strconv.Itoa(rank+1)
				}
				c.ResolvedGoNames = append(c.ResolvedGoNames, resolved[idx])
			}
			collisions = append(collisions, c)
		}
	}
	return resolved, collisions
}

// PascalCase upper-cases the first letter of each `-`, `_` or `/`
// separated word and drops the separators: `user_profile` → `UserProfile`.
func PascalCase(s string) string {
	var b []byte
	upNext := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' || c == '_' || c == '/' {
			upNext = true
			continue
		}
		if upNext {
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			upNext = false
		}
		b = append(b, c)
	}
	return string(b)
}

// ErrorTypeName returns the Go and OpenAPI name of an error's type: the DSL
// name plus `Err`, unless it already ends in `Err` or `Error`.
func ErrorTypeName(name string) string {
	if strings.HasSuffix(name, "Err") || strings.HasSuffix(name, "Error") {
		return name
	}
	return name + "Err"
}

// ErrorBodyName returns the Go name of the struct an error with fields embeds:
// the DSL name plus `Body`.
func ErrorBodyName(name string) string { return name + "Body" }

// ErrorCodeName returns the Go name of the constant holding an error's code:
// `ErrCode` plus the DSL name.
func ErrorCodeName(name string) string { return "ErrCode" + name }

// ErrorConstructorName returns the Go name of an error's constructor: `New`
// plus its [ErrorTypeName].
func ErrorConstructorName(name string) string { return "New" + ErrorTypeName(name) }

// CookieConstructorName returns the Go name of the function that builds the
// cookie a `cookie` field declares: `New`, the Go name of the field's type or
// error, the field's and `Cookie`.
func CookieConstructorName(owner, field string) string { return "New" + owner + field + "Cookie" }

// LogicTypeName returns the Go name of a method's or an RPC's logic struct:
// the name plus `Service`.
func LogicTypeName(method string) string { return method + "Service" }

// LogicConstructorName returns the Go name of the constructor of a method's
// or an RPC's logic struct: `New` plus its [LogicTypeName].
func LogicConstructorName(method string) string { return "New" + LogicTypeName(method) }

// LogicRival returns the method whose [LogicTypeName] is method's
// [LogicConstructorName], `NewX` for `X`; the two cannot share a Go package.
func LogicRival(method string) string { return "New" + method }

// LogicEmbed is the field every logic struct embeds, its `log.Logger`; a
// method of that name cannot be declared on the struct.
const LogicEmbed = "Logger"

// MiddlewareFileName returns the name, without `.go`, of the scaffold file a
// middleware's name writes in the given `output.fileCase`: `auth_middleware`.
func MiddlewareFileName(name, style string) string {
	return FileNameWords(style, append(SplitFieldName(name), "middleware"))
}

// SecurityFileName returns the name, without `.go`, of the scaffold file a
// security scheme's name writes in the given `output.fileCase`:
// `partner_key_security`.
func SecurityFileName(name, style string) string {
	return FileNameWords(style, append(SplitFieldName(name), "security"))
}

// GoFileProblem says why the go command treats a Go file named base, without
// `.go`, apart from the rest of its package, or returns "": it ignores a
// name opening with `_` or `.`, and builds one ending in `_test` only for
// tests and one ending in a GOOS or GOARCH word only for that system.
func GoFileProblem(base string) string {
	switch {
	case strings.HasPrefix(base, "_") || strings.HasPrefix(base, "."):
		return "the go command ignores a file whose name opens with `_` or `.`"
	case strings.HasSuffix(base, "_test"):
		return "the go command builds a `_test.go` file only for tests"
	}
	i := strings.Index(base, "_")
	if i < 0 {
		return ""
	}
	words := strings.Split(base[i+1:], "_")
	last := words[len(words)-1]
	if knownOS[last] || knownArch[last] {
		return fmt.Sprintf("the go command builds a file whose name ends in `_%s` only for that system", last)
	}
	return ""
}

// knownOS and knownArch are the GOOS and GOARCH words a Go file name may end
// in to build only for that system.
var (
	knownOS = map[string]bool{
		"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true, "hurd": true,
		"illumos": true, "ios": true, "js": true, "linux": true, "nacl": true, "netbsd": true,
		"openbsd": true, "plan9": true, "solaris": true, "wasip1": true, "windows": true, "zos": true,
	}
	knownArch = map[string]bool{
		"386": true, "amd64": true, "amd64p32": true, "arm": true, "armbe": true, "arm64": true,
		"arm64be": true, "loong64": true, "mips": true, "mipsle": true, "mips64": true, "mips64le": true,
		"mips64p32": true, "mips64p32le": true, "ppc": true, "ppc64": true, "ppc64le": true,
		"riscv": true, "riscv64": true, "s390": true, "s390x": true, "sparc": true, "sparc64": true,
		"wasm": true,
	}
)

// ServiceContextFields are the fields a generated ServiceContext declares
// itself; each hides a middleware field of the same name that its embedded
// Middlewares promotes.
var ServiceContextFields = []string{"Config", "Middlewares"}

// EventContractName returns the Go name of the constant holding an event's
// wire identity: the event name plus `Contract`.
func EventContractName(event string) string { return event + "Contract" }

// EnumConstNames returns the Go names of an enum's value constants, in the
// order of values: the enum name plus each value's name from [DedupGoFieldNames].
func EnumConstNames(enum string, values []string) []string {
	names, _ := DedupGoFieldNames(values)
	for i, n := range names {
		names[i] = enum + n
	}
	return names
}

// EditDistance returns the Levenshtein distance between a and b.
func EditDistance(a, b string) int {
	prev, cur := make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

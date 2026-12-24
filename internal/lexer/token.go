package lexer

import "fmt"

// Kind is a token category. The reserved words (KwPackage through VerbOptions,
// the verbs last), the members of an `mcp` block (KwTool through KwResource) and
// the punctuation (LBrace through Dash) are contiguous runs.
type Kind int

const (
	// EOF marks the end of input.
	EOF Kind = iota
	// Error is a malformed token; Text holds the diagnostic message.
	Error

	// Ident is an identifier that is not a reserved word.
	Ident
	// Int is an unsigned decimal integer without a suffix.
	Int
	// Float is `digits.digits`.
	Float
	// String is a double-quoted literal; Text keeps the quotes and escapes.
	String
	// RawString is a backtick literal; Text keeps the backticks.
	RawString
	// Duration is a number with a [DurationUnits] suffix.
	Duration
	// Size is a number with a [SizeUnits] suffix.
	Size
	// PathWord is the literal segment right after a route's `/`: letters,
	// digits, `-`, `.`, `_` and `~`.
	PathWord

	// Keywords.

	KwPackage
	KwType
	KwEnum
	KwError
	KwScalar
	KwService
	KwExtend
	KwMiddleware
	KwRequest
	KwResponse
	KwMap
	KwTrue
	KwFalse
	KwNull
	KwEvent
	KwPayload

	// HTTP verbs, also reserved words.

	VerbGet
	VerbPost
	VerbPut
	VerbPatch
	VerbDelete
	VerbHead
	VerbOptions

	// Words of an `mcp` block. They are not reserved: they lex as [Ident], and
	// the parser gives them their kind where a block takes them.

	KwMCP
	KwTool
	KwPrompt
	KwResource
	KwAsk

	// Punctuation.

	LBrace   // {
	RBrace   // }
	LParen   // (
	RParen   // )
	LBracket // [
	RBracket // ]
	LAngle   // <
	RAngle   // >
	Comma    // ,
	Colon    // :
	Equal    // =
	Question // ?
	Dot      // .
	Slash    // /
	At       // @
	Dash     // -
)

var kindNames = map[Kind]string{
	EOF: "EOF", Error: "Error",
	Ident: "Ident", Int: "Int", Float: "Float",
	String: "String", RawString: "RawString",
	Duration: "Duration", Size: "Size", PathWord: "PathWord",

	KwPackage: "package", KwType: "type",
	KwEnum: "enum", KwError: "error", KwScalar: "scalar",
	KwService: "service", KwExtend: "extend", KwMiddleware: "middleware",
	KwRequest: "request", KwResponse: "response",
	KwMap: "map", KwTrue: "true", KwFalse: "false", KwNull: "null",
	KwEvent: "event", KwPayload: "payload",

	VerbGet: "get", VerbPost: "post", VerbPut: "put", VerbPatch: "patch",
	VerbDelete: "delete", VerbHead: "head", VerbOptions: "options",

	KwMCP: "mcp", KwTool: "tool", KwPrompt: "prompt", KwResource: "resource", KwAsk: "ask",

	LBrace: "{", RBrace: "}", LParen: "(", RParen: ")",
	LBracket: "[", RBracket: "]", LAngle: "<", RAngle: ">",
	Comma: ",", Colon: ":", Equal: "=", Question: "?",
	Dot: ".", Slash: "/", At: "@", Dash: "-",
}

// String returns the kind's spelling, or `Kind(N)` for an unknown kind.
func (k Kind) String() string {
	if s, ok := kindNames[k]; ok {
		return s
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// IsKeyword reports whether k is a reserved word, the HTTP verbs included.
func (k Kind) IsKeyword() bool { return k >= KwPackage && k <= VerbOptions }

// IsVerb reports whether k is an HTTP verb; its spelling is the token's Text.
func (k Kind) IsVerb() bool { return k >= VerbGet && k <= VerbOptions }

// IsMCPMember reports whether k is a word a member of an `mcp` block starts with.
func (k Kind) IsMCPMember() bool { return k >= KwTool && k <= KwResource }

// keywords maps each reserved word to its Kind.
var keywords = spellings(KwPackage, VerbOptions)

// mcpMembers maps each word a member of an `mcp` block starts with to its Kind.
var mcpMembers = spellings(KwTool, KwResource)

// punctuation maps each punctuation rune to its Kind.
var punctuation = spellings(LBrace, Dash)

// spellings maps the spelling of each kind from first to last to the kind.
func spellings(first, last Kind) map[string]Kind {
	m := make(map[string]Kind, last-first+1)
	for k := first; k <= last; k++ {
		m[kindNames[k]] = k
	}
	return m
}

// LookupKeyword returns the Kind of the reserved word s.
func LookupKeyword(s string) (Kind, bool) {
	k, ok := keywords[s]
	return k, ok
}

// LookupMCPMember returns the Kind of s, a word a member of an `mcp` block starts
// with.
func LookupMCPMember(s string) (Kind, bool) {
	k, ok := mcpMembers[s]
	return k, ok
}

// IsIdent reports whether s lexes as a single [Ident]: a letter or `_`, then
// letters, digits and `_`, and not a reserved word.
func IsIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !isIdentStart(r) && (i == 0 || !isDigit(r)) {
			return false
		}
	}
	_, reserved := keywords[s]
	return !reserved
}

// CommentKind says whether a comment follows code on its line.
type CommentKind uint8

const (
	// CommentLeading is a comment with no token before it on its line.
	CommentLeading CommentKind = iota
	// CommentTrailing is a comment after a token on the same line, as in
	// `@maxBodySize(5242880) // 5 MiB`.
	CommentTrailing
)

// String returns "leading" or "trailing".
func (k CommentKind) String() string {
	if k == CommentTrailing {
		return "trailing"
	}
	return "leading"
}

// Comment is one `//` comment.
type Comment struct {
	Pos  Position    // the first '/'
	Text string      // without the `//` and one following space
	Kind CommentKind // leading or trailing
}

// Token is one lexed token. Text is its source spelling, or the message for an
// [Error] token.
type Token struct {
	Kind Kind
	Text string
	Pos  Position
	// Doc holds the comment lines directly above the token.
	Doc []string
}

// String renders the token as `Kind "text" at pos`.
func (t Token) String() string {
	return fmt.Sprintf("%s %q at %s", t.Kind, t.Text, t.Pos)
}

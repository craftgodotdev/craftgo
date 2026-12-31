# LSP / IDE

craftgo ships its own language server, `craftgo-lsp`. It powers completion, hover, diagnostics, go-to-definition, find references, rename, document and workspace symbols, document highlight, signature help and formatting for `.craftgo` files (the shorter `.cg` extension is also recognised). The server watches and resolves both extensions; to have your editor launch the server for `.cg` files, associate that extension with the craftgo language on the client side.

The only first-party editor integration is the **VS Code extension**. Other editors that speak LSP can spawn the binary directly, but they are not officially supported and may need extra setup for syntax highlighting (no shipped grammar package outside the VS Code extension).

## Install the LSP

```bash
go install github.com/craftgodotdev/craftgo/cmd/craftgo-lsp@latest
```

The binary lands in `$GOBIN` (or `$GOPATH/bin`). Make sure the directory is on your `PATH`.

## VS Code

Install the [craftgo extension](https://marketplace.visualstudio.com/items?itemName=craftgo.craftgo) from the marketplace. The extension auto-spawns `craftgo-lsp` for any file with the `.craftgo` extension. Syntax highlighting, snippets, and the language server all activate together.

Verify it works:

1. Open a `.craftgo` file
2. Type `@` inside a field
3. The completion popup should list valid decorators

If completion stops working after you upgrade craftgo, restart the language server:

```
Cmd+Shift+P -> craftgo: Restart Language Server
```

The LSP runs as a separate binary; rebuilding craftgo's source does not refresh the running server until you reinstall the binary and restart it.

## Features

### Completion

Type `@` inside a field to see decorators valid for the field's type:

```craftgo
type User {
    age int @|
    //      ^ shows: gt, gte, lt, lte, range, positive, negative, multipleOf, default, ...
}
```

The list is filtered by the field's type: `@length` appears on string and bytes fields, `@minItems` on arrays and maps. On a line of its own, `@` offers the decorators of the field below it, the one it will decorate.

### Smart argument completion

Inside `@default(...)` on an enum field, only the enum's values are suggested:

```craftgo
enum Status { Active  Inactive  Pending }

type User {
    status Status @default(|)
    //               ^ shows: Active, Inactive, Pending
}
```

Inside `@timeout(...)` or `@maxBodySize(...)`, common values appear as presets. Once you type a number, the matching unit suffixes get offered:

```craftgo
@timeout(10|)
//        ^ shows: 10ns, 10us, 10µs, 10ms, 10s, 10m, 10h
```

Inside `@roles(...)`, the members of the enum `security.roles` names in the manifest are suggested, but those the list has already.

Inside an `mcp` block, `tool`, `prompt` and `resource` are offered where a member starts, after the `response` of a prompt only scalars over `string`, and in the path of a resource, after `/{`, the fields of its request. Inside a tool, `request`, `ask` and `response` are offered where a clause starts, and after `ask` only the types a [form](/guide/mcp#what-a-form-can-hold) can be.

### Hover

Hover over an identifier to see its declaration and doc comment. Works on:

- Decorators (`@length`, `@format`, `@default`, ...) - shows purpose, allowed sites, argument shape
- Type references inside fields - shows the declaration's header line (`type Contact`, `enum Status`) and its `//` doc comment
- Members of an `mcp` block - shows what an AI client is told: the name it asks for, or the URI of a resource, and the `@doc`
- HTTP verbs, built-in primitives, error categories, field names, middleware and error names inside `@middlewares(...)` / `@errors(...)`, and role names inside `@roles(...)`

### Diagnostics

Errors appear inline as you type:

- `syntax/token` - a character or token no design holds: an unterminated string, a bad escape, a NUL byte
- `syntax/parse` - tokens the grammar does not take where they stand: a misspelt keyword, a bracket left open (reported at its opener)
- `decorator/unknown` - `@nope` is not registered
- `decorator/placement` - decorator appears at the wrong site (`@prefix` on a field)
- `decorator/conflict` - incompatible decorator pair (`@sensitive` with `@length`)
- `decorator/default-needs-optional` - `@default` on a non-optional field (warning; format auto-fixes)
- `decorator/typemismatch` - validator on the wrong primitive (`@length` on `int`)
- `field/duplicate` - same field name twice
- `service/duplicate-route` - two methods of one service on the same verb + route
- `path/collision` - two routes, of methods in any services or of `mcp` blocks, that net/http's ServeMux cannot both register: the same route up to its variable names, or two that match a common path with neither more specific (`{name...}` is less specific than any other segment, a literal more specific than `{name}`, and `{name}` shares no path with `{$}`)
- `enum/value-collision` - two values produce the same Go constant (warning)
- `tool/doc-missing` - a member of an `mcp` block has no `@doc` to pick it by
- `tool/argument-doc-missing` - an argument of a tool has no `@doc` (warning)
- `tool/unknown-name` - a text an AI client reads names a tool the block does not list (warning)
- `tool/binding` - a tool's request or response holds a field bound with `@path`, `@query`, `@header`, `@cookie` or `@form`
- `tool/form` - the `ask` of a tool names no `type`, or one with a field a user cannot fill in, such as a list or a `@sensitive` field
- `prompt/argument` - an argument of a prompt is no single value, or takes `null`, or is bound with anything but `@query`
- `prompt/response` - a prompt has no `response`, or one that is no scalar over `string`
- `resource/path` - a resource has the path `/`, one that answers a URI another resource of the block answers too, or a variable the block's route has as well
- `resource/request` - a field of a resource's request is no variable of its path
- `resource/response` - a resource has no `response`, or one with a bound field
- `resource/scheme` - the name of a block with resources gives their URIs the scheme `file`, `http` or `https`, which a client takes for a file or a web page, or one that does not start with a letter

A key of `craftgo.design.yaml` that craftgo does not read shows as a warning at the top of the manifest, naming the key, and an edit that stops the manifest from loading shows the error there. So does a `security.roles` that names no enum of the design.

### Go-to-definition

`Cmd+click` (or `gd` in vim-mode) on a type reference jumps to its declaration. Works across files in the same package and across packages (a `shared.Type` reference jumps to the `shared` package's declaration). On a value inside `@default(...)` or `@example(...)` of an enum-typed field it jumps to that enum value; on a name inside `@middlewares(...)`, `@errors(...)` or `@roles(...)`, to that middleware, error or member of the roles enum.

### Rename

Rename a type, enum, scalar, error, middleware, event, service or `mcp` block from its name or any reference to it; every reference in the project follows. A new name the declaration cannot hold is refused: a reserved word, a built-in type such as `string`, a name another declaration already has, or one starting in lower case for anything but a service or an `mcp` block. So is `File`, `Http` or `Https` for an `mcp` block with resources.

A member of the enum `security.roles` names is renamed from the enum or from any `@roles`: each `@roles` that lists it follows, and so does each `@default` and `@example` that is that member. A name another member has is refused. Finding the references of the member lists the same places.

### Format

The `craftgo fmt` CLI rewrites a file in canonical form: aligned field columns, consistent decorator spacing, tab indentation. The VS Code extension wires this to the editor's "Format Document" command. A buffer with an error, parse or semantic, is left untouched: fix the diagnostic first, then format. So is a buffer whose formatted text would not parse, or would lose or move a comment.

## Other editors

Any editor that speaks LSP can spawn `craftgo-lsp`. There is no first-party plugin for Neovim, Helix, Zed, or others. If you set one up:

- The binary lives at `$(which craftgo-lsp)` after `go install`
- It speaks plain LSP over stdin/stdout
- File extensions are `.craftgo` and `.cg`; the grammar scope is `source.craftgo`

Without the VS Code extension you will not have syntax highlighting; the language server still provides completion, hover, and diagnostics. Contributions for other editor integrations are welcome.

## Troubleshooting

### Completion stopped working

Reinstall and restart:

```bash
go install github.com/craftgodotdev/craftgo/cmd/craftgo-lsp@latest
# in VS Code: Cmd+Shift+P -> craftgo: Restart Language Server
```

### Cross-file references show as unresolved

The LSP analyses every design file under the design root - the folder holding `craftgo.design.yaml` - with open buffers in place of their saved copies. A file with no loadable manifest above it is analysed on its own, so everything declared in other files shows as unresolved: check that `craftgo.design.yaml` sits above the file and loads (`craftgo gen` reports why it does not). Inside the project a bare name resolves within the file's package - every file declaring the same `package` name, in any folder - and a declaration of another package needs its qualifier (`shared.Contact`).

### Errors on a syntactically valid file

The LSP and the `craftgo` CLI use the same semantic analyzer. Run `craftgo fmt -l <design-dir>` to reproduce: it lists every file with errors under `<file>: not formatted, fix these first:` and writes nothing. `craftgo gen` stops on the same errors; it prints warnings such as `decorator/default-needs-optional` on stderr and goes on. If the message is unclear, file a bug.

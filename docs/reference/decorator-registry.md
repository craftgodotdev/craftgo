# Decorator Registry

Every decorator craftgo understands, where it may appear, and what arguments it takes. This is the complete, closed set - there is no plugin mechanism, and an unknown decorator is a compile error (`decorator/unknown`). The CLI and LSP validate against exactly this table.

A decorator's **level** is where it may be written. Applying one at the wrong level raises `decorator/placement`.

| Level | Site |
|---|---|
| file | top of a `.craftgo` file |
| type | `type` declaration |
| field | a field inside a `type` body |
| service | `service` declaration |
| method | a method inside a `service` |
| enum / enum-value | `enum` declaration / one value |
| error / error-field | `error` declaration / a field in its body |
| scalar | `scalar` declaration |
| middleware | `middleware` declaration |
| event | an `event` declaration (file level) |
| mcp | an `mcp` block (file level) |
| tool | a tool inside an `mcp` block |
| prompt | a prompt inside an `mcp` block |
| resource | a resource inside an `mcp` block |

## Documentation & lifecycle

| Decorator | Levels | Args | Effect |
|---|---|---|---|
| `@doc("...")` | everywhere | `(string)` | Free-form docs: the Go doc comment of the generated declaration, and the OpenAPI `description` of a file, type, field, error field, scalar, enum, method or a service's tag. The editor hover shows a declaration's `//` comment, not `@doc`, except on a member of an `mcp` block. The model behind an AI client reads the `@doc`, never the comment, of an `mcp` block, its tools, their arguments and the errors they name, and the user that of a prompt, its arguments, a resource and the fields of a form a tool asks with; see [MCP level](#mcp-level). |
| `@deprecated` / `@deprecated("why")` | file, type, field, service, method, enum-value, middleware, event, error-field, tool, prompt, resource | `(string?)` | Marks the construct deprecated: OpenAPI's `deprecated` flag on a type, field or operation (a service's marks each of its operations), and a Go `// Deprecated:` paragraph on a type or field. An enum value's reason joins its description in the schema's `x-enum-descriptions`, and that of an `mcp` member ends its description. No generated effect on a file, middleware or event. |
| `@example(v)` | field, error-field | `(literal \| [literals])` | Example value rendered in the field's OpenAPI schema and in a tool's argument schema; an object literal is refused. |
| `@version("1.2.3")` | file | `(string)` | OpenAPI document version (overrides `openapi.version` in the manifest); the first file in path order that carries one wins. |

## Field validation - string

All apply at field, scalar, and error-field level. They target `string`-typed values; the three length decorators also bound the length of a `bytes` value.

| Decorator | Args | Effect |
|---|---|---|
| `@length(n)` / `@length(min, max)` | `(int)` or `(int, int)` | Exact length, or inclusive `[min, max]`. |
| `@minLength(n)` | `(int)` | Length `>= n`. |
| `@maxLength(n)` | `(int)` | Length `<= n`. |
| `@pattern("re")` | `(string)` | RE2 regex the value must match. |
| `@format(name)` | `(ident \| string)` | Named format - `email`, `uuid`, `url`, `datetime`, … On a `bytes` field only, `raw`: the bytes already ARE the value in the message's own encoding, so the codec embeds them untouched (Go `wire.Raw`). `raw` checks nothing and is refused on every other type; no other validator applies to a field carrying it. |

## Field validation - number

Field, scalar, error-field level. Target numeric (`int*`, `uint*`, `float*`) values.

| Decorator | Args | Effect |
|---|---|---|
| `@gt(n)` | `(number)` | `x > n` (strictly greater). |
| `@gte(n)` | `(number)` | `x >= n` (inclusive). |
| `@lt(n)` | `(number)` | `x < n` (strictly less). |
| `@lte(n)` | `(number)` | `x <= n` (inclusive). |
| `@range(min, max)` | `(number, number)` | Inclusive `[min, max]`. |
| `@positive` | - | `x > 0` (flag form, sugar for `@gt(0)`). |
| `@negative` | - | `x < 0` (flag form, sugar for `@lt(0)`). |
| `@multipleOf(n)` | `(number)` | `x % n == 0`, on integers only; `n` is a whole number. |

::: tip Coming from JSON Schema, Zod, or class-validator?
craftgo spells numeric bounds `@gte` / `@lte` (inclusive) and `@gt` / `@lt` (strict) - there is no `@min` / `@max`. The split mirrors the strict-vs-inclusive distinction and reads consistently with `@range(min, max)`.
:::

## Field validation - array / map

Field and error-field level. Target arrays (and, for the `Items` pair, map length).

| Decorator | Args | Effect |
|---|---|---|
| `@minItems(n)` | `(int)` | At least `n` elements. |
| `@maxItems(n)` | `(int)` | At most `n` elements. |
| `@uniqueItems` | - | All elements must be distinct (flag form). |

## Field validation - file (multipart)

Field level only. Target `file`-typed fields on a multipart request.

| Decorator | Args | Effect |
|---|---|---|
| `@maxSize(n)` | `(size)` | Upload size cap - `2MB`, `500KB`, `1GB`, or bare bytes. |
| `@mimeTypes("a", "b")` | variadic strings / array | Media types or `type/*` ranges the upload's `Content-Type` must match, its parameters and case aside. |

## Cross-field - type level

Written on the `type` declaration; reference its field names.

| Decorator | Args | Effect |
|---|---|---|
| `@requiresOneOf(a, b, c)` | variadic idents/strings or one array | At least one of the listed fields must be present. Emits `anyOf` in OpenAPI. |
| `@mutuallyExclusive(a, b)` | variadic idents/strings or one array | At most one may be present. Emits `not: { required: [a, b] }` in OpenAPI, and for more fields a `not` of an `anyOf` over every pair. |

## Field shaping & binding

Field level (a few also apply at error-field level for response writing).

| Decorator | Args | Effect |
|---|---|---|
| `@default(v)` | `(literal \| enum value \| array)` | Value a field takes when the request leaves it out, or a JSON body sends it as `null`. On a field without `?` it still fills, with a `decorator/default-needs-optional` warning (`craftgo fmt` adds the `?`). Refused beside `@path` and `@nullable`. |
| `@nullable` | - | The field accepts an explicit JSON `null` (flag form). |
| `@json("key")` | `(string)` | The JSON key of a body field when it is not the field name - a contract another system owns, or a key such as `OrderItem` that the parser would read as a mixin. Used by the Go tag, the documents and validation messages. Not combinable with an off-body binding. |
| `@sensitive` | - | Server-only field - tagged `json:"-"`, skipped from OpenAPI. Cannot combine with any validator, binding, `@json`, `@default`, or `@nullable`. Refused in a form a tool asks the user with (`tool/form`). |
| `@path` / `@path("name")` | `(string?)` | Bind from a URL path parameter. |
| `@query` / `@query("name")` | `(string?)` | Bind from the URL query string. |
| `@header` / `@header("Name")` | `(string?)` | Bind from a request header (request fields) or write a response header (response and error fields). |
| `@cookie` / `@cookie("name")` | `(string?)`, then named `path`, `domain`, `maxAge`, `httpOnly`, `secure`, `sameSite` | Bind from a cookie (request) or set one (response and error fields), with the named attributes: `Path=/`, `HttpOnly`, `Secure` and `SameSite=Lax` for those left out. |
| `@body` | - | Bind from the request body (the default for body verbs). A name argument is accepted and has no effect; `@json` sets the key. |
| `@form` / `@form("name")` | `(string?)` | Bind from a multipart form field; the request needs a `file`. |

See [Types & Scalars](/guide/types-and-scalars) for how binding interacts with field types.

## Service level

| Decorator | Args | Effect |
|---|---|---|
| `@prefix("/v1")` | `(string)` | Path prefix prepended to every method route. |
| `@group("admin/ops")` | `(string)` | **Replaces** the service-name segment on disk, so handlers, service stubs and `routes.go` land under `<output>/<group>/` instead of `<output>/<service>/`, and adds its value as an OpenAPI tag. Does not affect the route or OpenAPI path. Services may share a group: they merge into one folder with a single `routes.go`. Contributors from different DSL packages raise `group/package-straddle`; two contributors declaring the same method name raise `group/method-collision`. On an `extend service` block it groups only that block's methods. |
| `@middlewares(A, B)` | variadic idents / array | Apply named middlewares (also valid at method level - see below). |
| `@tags(a, b)` | variadic idents/strings / array | OpenAPI tags (also method level). |
| `@security(scheme)` | variadic idents / array | Security-scheme requirements (also method level). Within one decorator schemes AND-combine; multiple `@security(...)` at one place OR-combine. With [`security.enforce: true`](/guide/security) the server checks them, and a request must pass every place that has one; without it they only document. |
| `@roles(Admin, Seller)` | variadic idents / array | Members of the enum `security.roles` names, which a function of the project checks the caller against (also method level). One per place; those of the service, the `extend` block and the method make one list, which the function is asked about once. Needs `security.enforce: true` and an `@security` that applies to the method. |
| `@hidden` | - | Leave the methods out of the OpenAPI document, with each schema and security scheme only hidden methods use; the routes are still served. Also method level; on an `extend service` block, for each of its methods. |

## Method level

Method-level `@middlewares` / `@tags` / `@security` / `@roles` **add** to those of the service. The `@ignore*` decorators below clear the inherited chain so the method starts fresh; one may stand on an `extend service` block and on a method of it too, where the method's clears what the block adds as well.

| Decorator | Args | Effect |
|---|---|---|
| `@summary("...")` | `(string)` | One-line OpenAPI operation summary. |
| `@operationId("...")` | `(string)` | Override the OpenAPI `operationId`. |
| `@errors(UserNotFound, EmailTaken)` | variadic error idents / array | Declared error responses, by error name (drives OpenAPI `responses`). |
| `@status(201)` | `(int)` | Override the default success status code. |
| `@timeout(3s)` | `(duration)` | Cap handler execution; overrides the global `server.handlerTimeout` (used as-is). Cancels the request context on the deadline; nothing is written then, and a handler that returns the context's error (or one wrapping it) gets 504 `{"message":"gateway timeout"}`. |
| `@maxBodySize(1MB)` | `(size)` | Cap the request body (replaces the global `server.maxBodySize`): 413 `{"message":"request entity too large"}` on a declared Content-Length over the cap and on a read past it, a multipart body cut mid-part included. |
| `@rawResponse` | - | Logic writes the response to `http.ResponseWriter`; the request is still bound + validated. A `response` block is a docs-only contract. Stub: `(w, r, req *types.Req) error` (flag form). |
| `@rawRequest` | - | Logic reads the raw `*http.Request`; the response is still JSON-encoded. A `request` block is a docs-only contract. Stub: `(r *http.Request) (*types.Resp, error)` (flag form). |
| `@passthrough` | - | Both sides raw - exactly `@rawRequest @rawResponse`. Stub: `(w, r) error`. Optional blocks document the contract (flag form). |
| `@ignoreMiddleware` | - | Clear the inherited `@middlewares` chain on this method - the method's own decorator then starts from empty instead of appending to the service-level chain. On an `extend service` block, each of its methods drops the primary's chain. |
| `@ignoreSecurity` | - | Clear the inherited `@security` and `@roles` (e.g. a public endpoint in an authed service); on an `extend service` block, for each of its methods. |
| `@ignoreTags` | - | Clear the inherited `@tags` list; on an `extend service` block, for each of its methods. |

## Event level

See the [Events guide](/guide/events) for the full picture.

| Decorator | Args | Effect |
|---|---|---|
| `@contract("order.placed.v2")` | `(string)` | Override the event's wire identity. Defaults to `<package>.<Event>`; set it to interoperate with a contract another system already publishes. Two events resolving to one name raise `event/contract-collision`. |

`@doc` and `@deprecated` also apply at event level; nothing else does.

`@key`, `@consumerGroup` and `@consumeMiddlewares` are not decorators: the deployable decides all three, not the shared design - the ordering key is an argument to the publish call (`orders.Placed.Publish(ctx, bus, payload, craftevents.WithKey(id))`), the group an argument to `orders.Placed.Subscribe(bus, group, fn)`, and the chain `bus.Use(...)` where the bus is built. Writing one draws `decorator/removed` with that note, also on LSP hover. See [Groups](/guide/events#groups) and [Middleware](/guide/events#middleware).

## MCP level

See the [MCP guide](/guide/mcp) for the full picture. On an `mcp` block:

| Decorator | Args | Effect |
|---|---|---|
| `@doc("...")` | `(string)` | The instructions a client gives the model beside the tools. |
| `@prefix("/mcp/desk")` | `(string)` | The block's whole route, without the basePath; `/mcp/` and its name in kebab-case when it has none. |
| `@middlewares(A, B)` | variadic idents / array | Run on the route, before the member is known, so a client that one refuses does not get the lists either. |
| `@group("desk/v2")` | `(string)` | Directory of the handlers and stubs of the block's members, in place of its own. The route stays. |
| `@closedWorld` | - | Every tool of the block reaches nothing outside the application. |

On a tool:

| Decorator | Args | Effect |
|---|---|---|
| `@doc("...")` | `(string)` | What the model picks the tool by; a tool without one is `tool/doc-missing`. |
| `@summary("...")` | `(string)` | The title a client shows, in place of the tool's name in words. |
| `@readOnly` | - | Hint: it changes nothing. `decorator/conflict` beside `@additive` or `@idempotent`. |
| `@additive` | - | Hint: it only adds, and overwrites or deletes nothing. |
| `@idempotent` | - | Hint: the same call again changes nothing more. |
| `@closedWorld` | - | Hint: it reaches nothing outside the application. |
| `@errors(SlotTaken)` | variadic error idents / array | Errors whose `@doc` the model reads when a call fails with them; one without a `@doc` warns `tool/error-doc-missing`. |
| `@timeout(10s)` | `(duration)` | Deadline of a call, in place of the global `server.handlerTimeout`; the model reads `gateway timeout`. |
| `@middlewares(A)` | variadic idents / array | Run around the tool, inside those of the block. A refusal is a failed call. |
| `@deprecated` / `@deprecated("why")` | `(string?)` | Ends the description with `Deprecated: why`. |
| `@hidden` | - | Out of the list a client gets; a call to it is still answered. |

On a prompt or a resource:

| Decorator | Args | Effect |
|---|---|---|
| `@doc("...")` | `(string)` | What the user picks a prompt by, or what a resource holds; a member without one is `tool/doc-missing`. |
| `@summary("...")` | `(string)` | The title a client shows, in place of the member's name in words. |
| `@timeout(10s)` | `(duration)` | Deadline of a run, in place of the global `server.handlerTimeout`; the client reads `gateway timeout`. |
| `@middlewares(A)` | variadic idents / array | Run around the member, inside those of the block. A refusal gives the client an error in place of the text. |
| `@deprecated` / `@deprecated("why")` | `(string?)` | Ends the description with `Deprecated: why`. |
| `@hidden` | - | Out of the lists a client gets; one that asks for the prompt by name, or reads the URI, still gets it. |

An `extend mcp` block takes `@group` and, for each of its members, what a member in it takes but `@doc` and `@summary`; each member gets those its kind takes. Nothing else applies to a member: it is no OpenAPI operation, its answer has no status, and its message is held to the global `server.maxBodySize`.

## Not supported

`@consumes`, `@produces`, `@accepts` are intentionally **absent**. craftgo's transport hardcodes `application/json` for request decode and response encode (plus `multipart/form-data` when a `file` field is present), so a content-negotiation decorator would parse but have no effect. To emit or accept another format, hand that side to logic with `@rawResponse` / `@rawRequest`; the block on that side stays the documented contract.

## Argument forms

- **Flag** (`@positive`, `@uniqueItems`, `@nullable`, `@sensitive`, `@hidden`, `@passthrough`, `@rawRequest`, `@rawResponse`, `@ignore*`, `@readOnly`, `@additive`, `@idempotent`, `@closedWorld`) take no parentheses. Writing empty `()` raises `decorator/flag-empty-parens`.
- **Variadic** decorators (`@middlewares`, `@tags`, `@security`, `@roles`, `@errors`, `@mimeTypes`, `@requiresOneOf`, `@mutuallyExclusive`) accept either a comma list `(A, B, C)` or a single array literal. The array's elements follow each decorator's kind: `@middlewares`, `@security` and `@errors` take identifiers (`([A, B, C])`), `@tags`, `@requiresOneOf` and `@mutuallyExclusive` identifiers or strings, and `@mimeTypes` strings.
- **Durations** (`@timeout`) take one number with one unit - `ns`, `us`/`µs` (the micro sign or the Greek mu), `ms`, `s`, `m` or `h`, a fraction allowed (`1.5h`), up to `2562047h` - or a bare integer read as seconds. `1h30m` is a parse error; write `90m`. So is a duration past `2562047h` (`duration ... is out of range`).
- **Strings** are `"..."`, with the escapes `\n`, `\t`, `\r`, `\"`, `\\` and `\u{HEX}`, or raw `` `...` `` literals, whose line ends, `\r\n` or a lone `\r` included, read as `\n`. No string holds a control character other than tab, line feed and carriage return, a byte order mark or a noncharacter (`U+FFFE`, `U+FFFF`, ...), escaped or written as is: either is a parse error at the string.
- **Sizes** (`@maxSize`, `@maxBodySize`) take `B` / `KB` / `MB` / `GB` suffixes, a fraction allowed (`1.5MB`), or bare bytes.

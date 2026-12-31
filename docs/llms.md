# AI Reference

A single-page consolidated reference for AI agents and search indexes. Covers the entire DSL syntax, every decorator, every CLI command, the configuration files, and the generated layout. Treat this as the source of truth when generating craftgo code.

This page lives at `/llms` so AI tooling can fetch one URL and ingest the full surface.

## Quick mental model

1. Write `.craftgo` files describing your API (types, services, methods, validators). The shorter `.cg` extension is also accepted, and a project may mix both.
2. Run `craftgo gen <design-dir>` to generate Go types, validators, HTTP handlers, an OpenAPI 3.1 spec, and stubs for business logic + middleware.
3. Fill in business logic at `internal/service/<service>/<method>.go` (gen-once - your edits stick). Generated file/dir names are snake_case by default (e.g. `internal/service/user_service/get_user.go`); see `output.fileCase`.
4. Run with `go run .`. The framework wraps `net/http` directly.

DSL is the contract. Generated code is plain Go; the one reflective piece is the `validateValue` helper a generic type's `Validate()` falls back to for a type-parameter value without a `Validate()` of its own.

## File grammar

```
package <ident>

[<decl>]*

<decl> is one of:
  [@decorator]* type Name { fields... }
  [@decorator]* type Name<T> { fields... }              // generic; also Name<T, U, ...>
  [@decorator]* enum Name { values... }
  [@decorator]* error Category Name [{ fields... }]
  [@decorator]* scalar Name <Primitive> [@validators...]
  [@decorator]* service Name { members... }
  [@decorator]* extend service Name { members... }
  [@decorator]* middleware Name
  [@decorator]* event Name { payload Type }      // or `payload Type[]`
  [@decorator]* mcp Name { mcp members... }
  [@decorator]* extend mcp Name { mcp members... }

<service member> is one of:
  [@decorator]* <verb> Name [path] { [request Type] [response Type] }

<mcp member> is one of:
  [@decorator]* tool Name { [request Type] [ask Type] [response Type] }
  [@decorator]* prompt Name { [request Type] response Type }
  [@decorator]* resource Name [/path] { [request Type] response Type }
```

Every file that declares anything starts with its `package` line; a file without one is rejected (`package/missing`), and a comment-only file needs none. File-level decorators (`@version`, `@doc`, `@deprecated`) go above the `package` line; below it they attach to the first declaration (`decorator/placement`). The name is also the generated Go package's: a Go keyword, a predeclared Go identifier (`int`, `len`, `nil`, ...), `main`, `init` or `_` is rejected (`package/name`). Files that declare the same `package` form one package wherever they sit under the design root (a folder per package is the convention) and see each other's declarations; another package's declaration is referenced as `pkg.Type`. There is no import statement: a file-level line starting with `import` is a parse error telling you to delete it. Type, enum, scalar, error, middleware, event, method, tool, prompt and resource names start with an uppercase letter (`decl/name-case`: the generated Go identifiers must be exported); a lower-case service or `mcp` name is a warning. Packages whose type or error declarations reference each other in a cycle are rejected (`ref/package-cycle`); event payloads do not count.

## Keywords (16)

`package`, `type`, `enum`, `error`, `scalar`, `service`, `extend`, `middleware`, `request`, `response`, `event`, `payload`, `map`, `true`, `false`, `null`. Plus HTTP verbs (`get`, `post`, `put`, `patch`, `delete`, `head`, `options`). `mcp`, `tool`, `prompt`, `resource` and `ask` are not reserved: each is a keyword only where an `mcp` block, a member of one or the `ask` clause of a tool starts, and a name anywhere else.

A reserved word is still legal where the grammar leaves no ambiguity: as a field name in a type body, as an enum value name, as a decorator argument naming a field, and as a path segment or path-parameter name.

## Types

Field syntax: `name TypeRef [@decorator(...) ...]`.

A decorator on a line of its own decorates the member or declaration below it, across blank lines and comments (`@format(email)` on the line above `email string` validates `email`); one on a field's, enum value's or scalar's line after its type or value decorates that member. Decorators on lines of their own with no member below them in a body are a parse error. A mixin takes no decorators, above it or on its line.

| DSL form         | Go output               | Notes                                      |
| ---------------- | ----------------------- | ------------------------------------------ |
| `string`         | `string`                |                                            |
| `bytes`          | `[]byte`                | base64-decoded from JSON                   |
| `int`            | `int`                   | platform-sized                             |
| `int8/16/32/64`  | matching Go             |                                            |
| `uint`           | `uint`                  |                                            |
| `uint8/16/32/64` | matching Go             |                                            |
| `float32/64`     | matching Go             |                                            |
| `bool`           | `bool`                  |                                            |
| `datetime`       | `time.Time`             | RFC 3339 in JSON, decoded by `time.Time` (which also takes a one-digit hour, `,5` and `+01:60`, and refuses `t`/`z` and leap seconds); an offset of a day or more fails `Validate()`; body fields only, no validators |
| `any`            | `any`                   | arbitrary JSON value, decoded and re-encoded (`object` is rejected as a field type) |
| `bytes @format(raw)` | `wire.Raw`          | the bytes ARE the value in the message's own encoding; the codec embeds them untouched, so an explicit `null`, an integer past 2^53 and `1.50` all survive (`any` loses all three). Body fields only, no other validator, no `@default`; `?` / `@nullable` stay `wire.Raw` (nil is absence, an explicit `null` is the four bytes `null`, which a `@requiresOneOf` / `@mutuallyExclusive` group counts as unset), from `github.com/craftgodotdev/craftgo/pkg/wire` (its own stdlib-only module) |
| `file`           | `*multipart.FileHeader` | a multipart part: a request's top-level field only, never in a response, an error body, an event payload or a tool's request (`binding/file-position`), nor in the form of a tool (`tool/form`) |
| `cookie`         | `*http.Cookie`          | a cookie the logic sets in full: a `@cookie` field of a response or an error body only, never in a request, an array, a map or a generic argument (`binding/cookie-position`); `New<Type><Field>Cookie(value)` builds it with the declared attributes |
| `T?`             | `*T` or nilable as-is   | optional                                   |
| `T[]`            | `[]T`                   | array                                      |
| `map<K, V>`      | `map[K]V`               | K must be string / int* / uint* (or a scalar/enum over one); no `?`, bool, float, struct, slice, map, bytes or type-parameter keys. V takes no `?` when it is an array or a map (`type/map-value`) |
| `Custom`         | `Custom`                | references a declared type / scalar / enum |

### Mixins

A bare PascalCase type name on its own embeds that type's fields into the enclosing type. No special prefix - the parser disambiguates by context.

```craftgo
type Auditable { createdAt string  updatedAt string }
type Identified { id string }

type User {
    Auditable
    Identified
    name string
}
```

Compact form (multiple members on one line) is also valid:

```craftgo
type User { Auditable  Identified  name string }
```

Generic mixins:

```craftgo
type Page<T> { items T[]  total int }

type UserList { Page<User>  requestId string }
```

Cross-package mixins use the qualified form:

```craftgo
type User { shared.Auditable  name string }
```

Disambiguation rules (parser, in priority order):

1. Next token is `.` or `<` -> mixin (qualified or generic name)
2. Next token is a builtin (`string`, `int`, ...) or `map` on the same line -> field
3. First identifier starts with lowercase -> field
4. Otherwise -> mixin (PascalCase ident alone, or followed by another non-builtin ident)

Mixin targets must be `type` declarations. Referencing an `enum`, `error`, `scalar`, or `middleware` as a mixin fires `mixin/non-type`; an unknown name fires `ref/unknown-symbol` (or `ref/unknown-package` for a `pkg.Type` whose package does not exist), like any other type reference; embedding a type parameter of the enclosing generic (`type Box<T> { T }`) is also rejected. Becomes Go struct embedding.

### Generics

```craftgo
type Page<T> {
    items T[]
    total int
}
```

Type parameters are bare idents starting with an uppercase letter (no constraints or variance); inside the type's body a parameter hides a declaration of the same name. Go output uses standard Go 1.18+ generics with implicit `any`. A generic argument cannot itself be optional (`Page<User?>` is rejected - put the `?` on a field inside the generic). A generic may name itself with its parameters passed on unchanged (`kids Tree<T>[]`); passing a parameter back inside a larger type, directly or through another generic (`Tree<Tree<T>>`, `Tree<T[]>`), is `generic/instantiation-cycle`. OpenAPI emits each concrete instantiation as a flat component with FastAPI-style naming: `<Type>Of<Arg>` for one arg (`PageOfUser`), `<Type>Of<A>And<B>` for several args, and `Array` and `OrNull` suffixes for `[]` and `?` (`Page<User[]>` -> `PageOfUserArray`, `Page<map<string, User[]>>` -> `PageOfMapOfStringAndUserArray`, `Page<map<string, User?>>` -> `PageOfMapOfStringAndUserOrNull`). On a map or a generic instance, or an array of one, `[]` and `?` lead as the prefixes `ArrayOf` and `NullOr` instead (`Page<map<string, User>[]>` -> `PageOfArrayOfMapOfStringAndUser`, `Page<Box<User>[]>` -> `PageOfArrayOfBoxOfUser`). (`extend` only applies to `service` and `mcp`.) A field typed by a type parameter takes no constraint decorator (`v T @maxSize(10)` is `decorator/typemismatch`); `items T[] @maxItems(50)` constrains the collection. A wire-bound field (`@header`, `@cookie`, `@query`, `@path`, `@form`) typed by a type parameter is checked with the argument of each request, response or error mixin that instantiates the type: `response Paged<User>` over a struct is `binding/type` at the response clause, and an argument a type's own mixin writes (`type UserPage { Paged<User> }`) once, at that mixin.

## Enums

Three forms - all values share one form per enum.

```craftgo
enum Status {
    Active                          // bare: wire = "Active"
    Inactive
}

enum Priority {
    Low      = 1                    // integer (negative values allowed)
    High     = 2
    Deferred = -1
}

enum Color {
    Red   = "red"                   // string with custom payload
    Green = "green"
}
```

Generated Go: `type <Enum> <base>` (`type Status string`) plus one constant per value named `<Enum><Value>` (e.g. `StatusActive`), and a `Validate() error` method that rejects any value outside the declared set.

## Scalars

```craftgo
scalar Email     string  @format(email) @maxLength(254)
scalar OrderID   string  @length(8, 64) @pattern("^ord_[A-Z0-9]+$")
scalar Cents     int     @gte(0) @multipleOf(2)
```

Wraps a primitive: `string`, `bytes`, an integer, a float or `bool` - never `datetime`, `file`, `cookie` or `any` (`scalar/bad-primitive`). Validators inherit to every field of the scalar's type. Generated as a Go **defined type** (`type Email string`, not an alias) so it can carry a `Validate()` method; callers convert raw primitives (`Email("a@b.com")`). A `bytes @format(raw)` scalar is the exception: it generates the alias `type Raw = wire.Raw`.

## Errors

```craftgo
error NotFound UserNotFound                       // empty body, 404

error Conflict EmailTaken {                       // body fields, 409
    email      string
    existingId string?
}
```

Categories (drives HTTP status):

| Category             | Status | Category              | Status |
| -------------------- | ------ | --------------------- | ------ |
| `BadRequest`         | 400    | `PayloadTooLarge`     | 413    |
| `Unauthorized`       | 401    | `UnprocessableEntity` | 422    |
| `PaymentRequired`    | 402    | `Locked`              | 423    |
| `Forbidden`          | 403    | `TooManyRequests`     | 429    |
| `NotFound`           | 404    | `Internal`            | 500    |
| `MethodNotAllowed`   | 405    | `NotImplemented`      | 501    |
| `NotAcceptable`      | 406    | `BadGateway`          | 502    |
| `Conflict`           | 409    | `ServiceUnavailable`  | 503    |
| `Gone`               | 410    | `GatewayTimeout`      | 504    |
| `LengthRequired`     | 411    | `UnsupportedMediaType` | 415    |
| `PreconditionFailed` | 412    |                       |        |

Constructed via `New<TypeName>()` (no body) or `New<TypeName>(<Name>Body{...})`, where `<TypeName>` is the DSL name with `Err` appended unless it already ends in `Err`/`Error` (DSL `EmailTaken` -> `NewEmailTakenErr()`; DSL `RateLimitedErr` -> `NewRateLimitedErr()`) and `<Name>Body` is the DSL name with `Body` appended. Implements `Error() string` (the category's default message), `HTTPStatus() int`, `ErrCode() string` (the machine-readable code) and `MarshalJSON` (the body's fields, or `{"code","message"}` for an error with no field on its JSON body: none, or only `@header`, `@cookie` and `@sensitive` ones). Each error type also exports a package-level `const ErrCode<Name>` holding that code string (e.g. `const ErrCodeEmailTaken = "EMAIL_TAKEN"`). No other type, scalar, enum or error of the package may take one of these names or an enum value's `<Enum><Value>` constant, and no event may take another event's `<Event>Contract` name: `decl/go-name-collision`. An error with a `@header` field also has `WriteResponseHeaders(w)`, and one with a `@cookie` field `ResponseCookies() []*http.Cookie`, whose cookies `server.WriteError` sets with the attributes each `@cookie` declares (`Path=/`, `HttpOnly`, `Secure`, `SameSite=Lax` for those left out); a `cookie` field also gains `New<Name>Err<Field>Cookie(value)`, and a `cookie` field of a type `New<Type><Field>Cookie(value)`, the names `decl/go-name-collision` weighs too. A body field, a mixin's included, whose Go name is one of these methods, `WriteResponseHeaders`, `ResponseCookies` or `<Name>Body` is `field/invalid-go-name`, as is a field of any type or error body whose Go name is `Validate`, or a mixin of a type named `Validate`.

## Services and methods

```craftgo
@prefix("/v1")
@tags(users)
@middlewares(RequestID, AuthRequired)
@security(bearer)
service UserService {
    @doc("Fetch a user.")
    @summary("Get user")
    get GetUser /users/{id} {
        request  GetUserReq
        response User
    }

    @doc("Create a user.")
    @status(201)
    @errors(EmailTaken, ValidationFailed)
    post CreateUser /users {
        request  CreateUserReq
        response User
    }
}
```

Method form: `<verb> <Name> [<path>] { request <Type>  response <Type> }`. `request` and `response` are optional, and so is the path: without one, the route is the kebab-cased method name (`get Ping { ... }` -> `GET /ping`). Verbs: `get`, `post`, `put`, `patch`, `delete`, `head`, `options`. Path syntax: `/segments/{paramName}/more`; a literal segment holds letters, digits, `-`, `.`, `_` and `~` (`/.well-known/v1.0/2fa`), but not `.` or `..` alone (`route/pattern`).

### `extend service`

Add methods to an existing service from a different file. The extend block takes `@group` and every method decorator except `@operationId` (`@middlewares`, `@security`, `@roles`, `@tags`, `@errors`, `@deprecated`, `@doc`, `@summary`, `@status`, `@timeout`, `@maxBodySize`, the raw modes, the `@ignore*` flags); each method of the block inherits all of them but `@group`. `@middlewares`, `@security`, `@roles`, `@tags` and `@errors` add to the method's own, and a method may write an `@ignore*` its block has; a method that repeats any other one is `decorator/duplicate`:

```craftgo
service Users {
    get  Healthz /healthz { response HealthResp }              // public, no decorators
    post Signup  /signup  { request SignupReq response User }
}

@middlewares(AuthRequired)
@security(bearer)
extend service Users {
    get    List /users      { response UserList }              // inherits AuthRequired + Bearer
    delete Del  /users/{id} { request GetUserReq response OkResp }
}
```

`@prefix` belongs on the **primary** `service` block and `@operationId` on each method - putting either on extend raises `service/extend-decorator-not-method`. `@group` is allowed on an extend block, where it moves only that block's methods into the group's directory (per-block grouping) and adds the group value as an OpenAPI tag on those methods. `@group` REPLACES the service-name segment rather than nesting under it, so several services may deliberately share one output directory; their methods merge into that directory's single `routes.go` and the umbrella calls it once. A shared directory must not straddle DSL packages (`group/package-straddle`, since generated files take their Go package from the DSL package) and its contributors must not repeat a method name (`group/method-collision`, since handlers are one file per method). In any one directory, methods writing one file (`GetURL` beside `GetUrl`) or one Go name (`Order` beside `NewOrder`, both `NewOrderService`), and a method named `Logger`, are `service/method-name-clash`. Multiple `extend` blocks for the same service are allowed (one per file is the typical pattern). The extended service's primary must be in the same package or `service/extend-orphan` fires. `extend mcp Name { ... }` adds members to an `mcp` block by the same rules (see [MCP blocks](#mcp-blocks)).

### Inheritance and opt-outs

Service-level decorators (and decorators on an `extend service` block) apply to every method inside. Method-level decorators of the same kind **append** to the inherited chain. Use `@ignoreMiddleware` / `@ignoreSecurity` / `@ignoreTags` at method level to drop the inherited chain entirely (then any method-level `@X(...)` decorators start from empty - the "clear-then-append" reset pattern). `@ignoreSecurity` drops the inherited `@security` and `@roles`. On an `extend service` block they apply to each method of the block: the primary service's chain is dropped and the block's own `@X(...)` start afresh; a method of the block may write its own, which drops the block's too. Two of one kind at one place are `decorator/duplicate`.

## Middleware

```craftgo
middleware AuthRequired
middleware RateLimit
```

Declared at file (package) level. Codegen produces two artefacts:

- `svccontext/middlewares.go` (regenerated every run) - a `Middlewares` struct with one field per declaration (field type `<Name>Middleware`), meant to be embedded in your `ServiceContext`.
- `internal/middleware/<name>_middleware.go` (gen-once - you fill it) - a `New<Name>Middleware() server.Middleware` stub. The filename follows `output.fileCase` (default `snake`; `<name>-middleware.go` with `kebab`).

Wire each field once at startup in `main.go`, then attach via `@middlewares(Name, ...)` on services, methods, `mcp` blocks or their members:

```go
svc.AuthRequired = middleware.NewAuthRequiredMiddleware()
```

## Security

`security.enforce: true` in the manifest makes the generated server check each `@security` and `@roles` before the handler, through `pkg/auth`. Without it `@security` only documents, and `@roles` is an error. `security.roles: account.Role` names the enum whose members an `@roles` lists; a name the design has no enum of is an error.

```craftgo
@security(bearer)
service Orders {
    get Mine /orders/mine { response OrderList }             // any signed-in caller

    @roles(Admin, Seller)
    post Refund /orders/{id}/refund { request OrderRef  response Order }

    @security(bearer, opsToken)                              // both credentials
    delete Purge /orders/{id} { request OrderRef }

    @ignoreSecurity                                          // drops the service's @security and @roles
    @security(bearer)                                        // several at one place: either one
    @security(partnerKey)
    post Create /orders { request CreateOrderReq  response Order }

    @ignoreSecurity                                          // public
    get Track /orders/{id}/track { request OrderRef  response Order }
}
```

- The service, the `extend` block and the method are three places, and a request must pass each that has an `@security`. Their `@roles` make one list, each name once, which the role function is asked about once: a method's `@roles` adds roles to its service's and cannot narrow them. To replace what a method inherits, write `@ignoreSecurity` and the whole rule again. Two schemes that both read `Authorization` cannot both be required, so gen refuses a method that no alternative lets a request call; under `@security(user)` and `@security(staff)`, both `bearer`, a method's `@security(staff)` passes, for a staff token.
- `openapi.securitySchemes` says where the credential rides: `http` `bearer`, `oauth2` and `openIdConnect` are `Authorization: Bearer`, `http` `basic` is `Authorization: Basic`, `apiKey` a header, query parameter or cookie. An `http` `bearer` scheme of `bearerFormat: JWT` has `pkg/auth` verify the token with the key of the `auth:` block in `config.yaml`, and an `openIdConnect` one with the keys of its provider, by the scheme's block under `security:` there. The verifier of another scheme gets the credential as it is.
- Order: `srv.Use` middlewares, `@security`, the caller on the context, `@roles`, `@middlewares`, handler. No or bad credential: 401 `{"message":"unauthorized"}` with `WWW-Authenticate`. Refused role: 403 `{"message":"forbidden"}`. `auth.SetHandleFailure(fn)` replaces the answer.
- Regenerated: `auth.Require(...)` in `routes.go`, the `Security` struct in `svccontext/middlewares.go`, the boot check in `wiring.go`. Gen-once, in `internal/security/`: `<scheme>_security.go` with `New<Scheme>Security()`, `principal.go` with `Principal` and `From(ctx)`, `roles.go` with `NewRoles()`. A new `main.go` assigns `svc.Security.<Scheme>` and `svc.Security.Roles`; in an existing one add the lines, as the boot fails naming each that is missing.
- **Before it serves anyone:** with a `bearerFormat: JWT` scheme, set `auth.secret` (32 bytes or more), a PEM key or the URL of an issuer's keys, without which the server does not start, and write the scaffolds, which let no request in until then (a scheme 501, the role function 403).
- **Tokens another issuer signs:** `auth.jwksUrl` (its key set) or `auth.openIdConnectUrl` (its discovery document) in place of the secret; the scaffolded `issuer`, the project's name, gives way to that issuer for the former and is taken out for the latter. Or an `openIdConnect` scheme, which has its own `auth.NewJWT(cfg.Security.<Scheme>)` in `main.go` and `New<Scheme>Security(jwt *auth.JWT)`. Such a JWT cannot sign. Set `audience`: without it every token of the issuer passes, also one for another API. The issuer the document names is required of a token. The keys are read at boot, which fails without them, and again for an unknown `kid` (at most once a minute) and after an hour; redirects are not followed.

```go
// internal/security/bearer_security.go - the claims of a verified token become the caller
func NewBearerSecurity(jwt *auth.JWT) auth.Verifier {
	return auth.JWTVerifier(jwt, func(r *http.Request, c *auth.Claims) (*Principal, error) {
		role, _ := c.Extra["role"].(string)
		return &Principal{ID: c.Subject, Role: account.Role(role)}, nil
	})
}

// internal/security/roles.go - what a list of roles means is the project's
func NewRoles() auth.Roles[account.Role] {
	return auth.RoleCheck(func(r *http.Request, p *Principal, roles []account.Role) error {
		if slices.Contains(roles, p.Role) {
			return nil
		}
		return auth.ErrForbidden
	})
}

// a sign-in method signs the token; any logic reads the caller
token, expiresAt, err := l.svcCtx.JWT.Sign(auth.Claims{Subject: user.ID, Extra: map[string]any{"role": user.Role}})
p, ok := security.From(l.ctx)
```

An API key is looked up by `auth.HashKey(key)`; `auth.StaticKey(token)` and `auth.StaticBasic(username, password)` accept one fixed credential and name no caller, so an `@roles` behind one alone always answers 403. A verifier returns `auth.ErrInvalid` for a wrong credential; any error without a status is a logged 500. `@security` and `@roles` are refused on an `mcp` block and its members; use a middleware there.

## Events

The design is a **contract catalogue** - what is on the wire, and nothing else. Which events a
deployable listens to, on which group, behind which middleware, is that deployable's own Go: the
design never names a listener, a broker, a group or a codec.

```craftgo
package orders

type OrderPlaced  { orderId string @minLength(1)  total int64 @gte(0) }
type OrderShipped { orderId string  carrier string }

@doc("Emitted once an order is accepted.")
event Placed { payload OrderPlaced }              // file level - a service body is HTTP only

@contract("order.shipped.v2")
event Shipped { payload OrderShipped }
```

- `event Name { payload Type }` at **file level**. `Type` must name a `type` declaration
  (`event/payload-kind` for a built-in, enum or scalar, `ref/unknown-symbol` for an error or an
  unknown name); a missing `payload` is `event/payload-missing`, a duplicate
  event name `event/duplicate-name`. An `event` inside a `service` body is a syntax error naming
  the move.
- A payload is one JSON message: a field it reaches may not carry `@path`, `@query`, `@header`,
  `@cookie` or `@form` (`event/payload-binding`), nor hold a `file` (`binding/file-position`).
- `payload Type[]` is a contract whose body is a JSON array of that type: the descriptor is
  typed on the slice (`NewEvent[[]types.Type]`) and the generated validator runs each element's
  own `Validate`. One dimension only - a nested array, a `?`, a map or a primitive payload is
  refused.
- Wire identity is `<package>.<Event>`, overridden by `@contract("orders.placed.v2")`
  (`event/contract-format` on a malformed one). Two events resolving to one identity:
  `event/contract-collision`.
- Events have their own namespace (`type OrderPlaced` and `event OrderPlaced` coexist) and take
  `@contract`, `@doc` and `@deprecated` - nothing else. `@group` is HTTP-only.
- `@key`, `@consumerGroup` and `@consumeMiddlewares` are `decorator/removed`, each with a note naming
  where the choice is made (the publish call's `WithKey`, the group passed to `Subscribe`, `bus.Use` /
  `Subscription.Chain`). A `consume` line in a service body is a syntax error saying listeners are Go
  code written where the bus is built; a top-level `consume middleware Name` is a syntax error.

Generated per DSL package that declares an event, under an `events.targets[].out`: one `events.go`
with a contract constant and a descriptor per event, and nothing else:

```go
// <out>/orders/events.go - GEN every run, the only event file
// PlacedContract is the wire identity of Placed.
const PlacedContract = "orders.Placed"

// Emitted once an order is accepted.       <- @doc, above the generated line
//
// Placed is the orders.Placed event contract.
var Placed = craftevents.NewEvent[types.OrderPlaced](PlacedContract, (*types.OrderPlaced).Validate)
```

A descriptor holds no bus - it is a parameter at every call, so one contract package serves every
deployable, and `wiring.Register` / `svccontext` / `main.go` hold nothing for events. The
listener half is hand-written Go, one line per event:

```go
// internal/handler/orders/handler.go - groups as values beside the registrations
var (
	Group        = craftevents.Group("order-worker")
	ReceiptGroup = craftevents.Group("order-receipts")
)

func Register(bus *craftevents.Bus, svcCtx *svccontext.ServiceContext) error {
	l := logic.New(svcCtx)
	return errors.Join(                                     // every line offered, every refusal reported
		orders.Placed.Subscribe(bus, Group, l.OrderPlaced), // fn: (ctx, *types.OrderPlaced) error
		orders.Shipped.Subscribe(bus, Group, l.OrderShipped),
		payments.Captured.Subscribe(bus, ReceiptGroup, l.PaymentCaptured),
	)
}

// main.go
bus := craftevents.New(
	craftevents.WithTransport(memory.New()),      // or a broker adapter
	craftevents.WithCodec(codecjson.Codec{}),     // or protobuf / msgpack / ...
)
bus.Use(logging.AccessLog(logger), retry, timeout)  // bus-wide chain; panics after Start
err := handler.Register(bus, svcCtx)
err = bus.Start(ctx)                                // the whole batch, in one call

err = ordersevents.Placed.Publish(ctx, bus, payload, craftevents.WithKey(payload.OrderID))
err = bus.Publish(ctx, ordersevents.PlacedContract, payload)  // the untyped path

func (e Event[T]) Subscribe(bus *Bus, group Group,
	fn func(ctx context.Context, payload *T) error) error         // the listener's line: build + register
func (e Event[T]) Subscription(bus *Bus, group Group,
	fn func(ctx context.Context, payload *T) error) Subscription  // no consumer, no chain param
func (b *Bus) Use(mws ...Middleware)             // append to the bus chain; panics after Start
func (b *Bus) Register(sub Subscription) error   // the value path; refused once started
func (b *Bus) Start(ctx context.Context) error
func (b *Bus) Plan() Plan                        // groups -> consumers, stable order
func (b *Bus) Publish(ctx context.Context, event string, payload any, opts ...PublishOption) error
func (b *Bus) PublishAll(ctx context.Context, envs []Envelope) error

type Subscription struct{ Event, Consumer string; Group Group; Chain Chain; Handle Handler }
type Subscriber interface{ Subscribe(ctx context.Context, subs []Subscription) error } // batch only
```

`Group` is a named type with no fallback - declare the groups as values beside the registrations.
`Consumer` defaults to the contract and names the handler in `Plan`, a `*PanicError`, a `*RegisterError` and the `logging.AccessLog` lines;
when two subscriptions of one contract need telling apart, take the value from `Subscription`, set
the field and hand it to `bus.Register` - the exception `Subscribe` leaves room for.
`Subscription.Chain` is the same kind of exception, for one registration that needs a wrap the rest
of the deployable does not; it is applied inside the bus chain.

`Register` refuses a started bus, a nil `Handle`, an empty `Group` (`ErrNoGroup`), a contract with
no codec, a disposition the transport cannot honour, and a duplicate `(Event, Group)`; whether the
BROKER accepts the set is `Start`'s answer. A second `Start` or a later `Register` is `ErrStarted`,
even after one that failed. `Plan()` works either side of `Start` and marshals in stable order -
pin it in a golden file (`memory.New()` + the module's `Register` in a test): it is the listener map, which no
generated file states.

The ordering key is a publish option, not a design decision; without one a publish is keyless.
`WithDedupID`, `WithHeader(k, v)` and `WithAdapterOption(adapter, k, v)` are the rest;
`WithPublishDefaults(opts...)` sets bus-wide defaults a call's own options win over. `pkg/events`
knows no broker and no encoding: `pkg/events/memory` is an in-process transport, `codecjson` a JSON
codec, `logging` the shipped consumer middleware, `kafka` and `nats` broker adapters (own modules).
`PublishAll` refuses a batch holding an envelope it cannot encode - no contract, no codec, an unread
adapter option, a payload the codec refuses - before sending any of it, with an `*events.EnvelopeError`
whose `Index` names that envelope; a partial send is a `*PartialPublishError`. The key, dedup ID and
metadata arrive as written on every transport; the NATS adapters refuse with `nats.ErrNotCarried`
(an `*EnvelopeError` in a batch) what their headers would alter: a metadata key that is no NATS
header name (printable ASCII without spaces or any of `"(),/:;<=>?@[\]{}`), or a value padded with
spaces or tabs or holding a line break.

Metadata is the publisher's to set: `WithHeader(k, v)` on any publish, or `Envelope.Metadata` with
`Bus.PublishAll`. `events.IsReservedMeta` names the keys
that are not a caller's - `MetaCodec` (`content-codec`) and anything under `MetaPrefix` (`craftgo-`);
an entry under one is dropped silently. A handler is given the decoded payload, so metadata is read
in a middleware or a hand-written `Subscription`.

Consumer middleware is ordinary Go, never declared in the DSL: `func(sub Subscription, next Handler)
Handler`, folded outermost-first. `WithMiddleware(mws...)` installs it at construction, `bus.Use`
appends to the same chain afterwards (for a chain built out of a service context); `Use` after
`Start` panics. Order: recover outermost, then the bus chain, then `Subscription.Chain`, then the
handler.

A codec must pass a `wire.Raw` through as the bytes of that value in its own encoding; the conformance
suite `pkg/wire/codectest` (`codectest.Run(t, c)` for a JSON codec, `RunWith` and `RunNull` for another
format) is how one proves it.

`Bus.Start` wraps every handler in a recover, so a panicking consumer reaches the transport's error
handler as a `*events.PanicError` and delivery continues. A panicking handler leaves the disposition
unset and the chain above it decides; a panic in a middleware unwinds past the chain, so the bus asks
for `Redeliver` where the transport can honour one rather than letting an unset disposition ack it. A payload that would not decode or failed
`Validate()` is a `*events.PayloadError` naming the contract; another codec's stamp is
`events.ErrCodecMismatch`. Beyond that the runtime classifies nothing: what to do is a middleware's.

A subscription consumes in batches with `Placed.SubscribeBatch(bus, group, craftevents.BatchSize{Max: 100,
Wait: time.Second}, fn)`, `fn` taking `(ctx, []craftevents.Item[T]) error`: at most `Max` messages, none
waiting longer than `Wait`, each decoded and validated first and left out when it fails. Each item answers
alone through `it.Msg.Redeliver()` / `Reject()`, `it.Fail(err)` gives it its own error, and `fn`'s error goes
to the rest - an `ItemErrors` from `fn`, keyed by index into the items it was handed, fails only those it
names; the failures come back as `craftevents.ItemErrors` (index into the batch -> error), reported
once by the transport. A batch subscription holds its group alone (`ErrBatchGroupShared`). Its chain is the
batch chain - `WithBatchMiddleware`, `bus.UseBatch`, `Batch.Chain`, `logging.BatchAccessLog` - and the
per-message chain does not run for it. JetStream waits for a batch's first message, then fills it in pulls of
`FetchSize` messages (`nats.WithFetchSize`, default 500) on the group's durable; a classic
Kafka group gathers over several fetches and commits after the handler, a share group hands over one
fetch's records without waiting to fill; core NATS and memory gather from their subscription.

On JetStream a group is the durable name, carrying one filter subject per contract it consumes, so
a group keeps its position under its name. An existing durable is adopted and verified: an equal
filter set is adopted, a strict subset is widened to the plan, anything else - a narrower plan, a
partial overlap, a durable with no filter - is refused naming both sets unless the group carries
`AllowNarrow()`. Per-group settings come from `nats.WithGroupConfig(group, MaxInFlight(n),
FetchSize(n), AckWait(d), DeliverPolicy(p), ConsumerConfig(fn), AllowNarrow())`. `AckWait`, `DeliverPolicy` and
`ConsumerConfig` apply only when the durable is created; `MaxInFlight` is the prefetch, default 1 -
raise it only where n x the slowest handler stays under `AckWait`.

A group with no position starts: on JetStream at the stream's first message (`DeliverAll`; change it
with `nats.WithGroupConfig(group, nats.DeliverPolicy(...))` or a durable created beforehand); on a
classic Kafka group at the earliest record, replaying the topic (`kafka.WithClientOptions(
kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()))` for new records only); on a Kafka share group at
the end of the topic (broker group config `share.auto.offset.reset`); on core NATS and memory at the
next message published.

Shutdown is cancelling the context given to `Start`, then closing the transport. Once it has ended
no message reaches a handler, and a handler that fails after it ended, with the chain asking for
nothing or for redelivery, was cut short: JetStream naks that message, a share group releases it, a
classic group leaves it and everything after it in its partition uncommitted, so it is delivered
again; what was fetched and not handed over goes back the same way. Core NATS and memory deliver at
most once: a batch still filling is handed over on a context that keeps the subscription's values
and ends 30s later. While a subscription runs, an error redelivers nothing by itself. JetStream's
`Close` waits for running handlers (`WithDrainTimeout`); Kafka's closes its clients at once, so a
record still in a handler, or handled but not yet committed, comes back. The memory transport runs a
handler on its subscription's context, as a broker does, and copies the message, payload included,
for each group.

Guide: [model](/guide/events#the-model) - [declaring](/guide/events#declaring-events) -
[generated](/guide/events#what-is-generated) - [publishing](/guide/events#publishing) -
[consuming](/guide/events#consuming) - [groups](/guide/events#groups) -
[middleware](/guide/events#middleware) - [dispositions](/guide/events#dispositions) -
[plan](/guide/events#the-plan) - [batches](/guide/events#consuming-in-batches) -
[JetStream](/guide/events#nats-jetstream) - [transports](/guide/events#kafka-core-nats-and-memory) -
[shutdown](/guide/events#shutting-down)

## Decorator registry

Argument types: `string`, `int`, `number` (int or float), `bool`, `ident`, `duration` (`5s` / `100ms`: one number with one unit, at most `2562047h`; or a bare int in seconds), `size` (`1MB` / `8KB`, or a bare int in bytes), `array literal`. A string is `"..."` (escapes `\n \t \r \" \\ \u{HEX}`) or a raw `` `...` `` whose line ends read as `\n`; a control character other than tab, LF and CR, a byte-order mark or a noncharacter is a parse error in a string, or anywhere in a file. Arguments are positional; only `@cookie` takes named ones after its name (`@cookie("sid", maxAge: 24h)`), and a named argument on any other decorator is refused. A decorator is never an argument: `@doc(@minLength(1))` is a parse error (`a decorator cannot be an argument of @doc`).

### File-level

| Decorator                            | Args               | Effect                   |
| ------------------------------------ | ------------------ | ------------------------ |
| `@version("...")`                    | `(string)`         | OpenAPI document version |
| `@deprecated` / `@deprecated("...")` | `()` or `(string)` | Accepted; no generated effect |
| `@doc("...")`                        | `(string)`         | OpenAPI `info.description` |

### Type / error / enum / scalar / middleware level

| Decorator                    | Sites                                                        | Args                      |
| ---------------------------- | ------------------------------------------------------------ | ------------------------- |
| `@doc("...")`                | any level (file, type, field, service, method, enum, error, scalar, middleware, event, enumValue, errorField, mcp, tool, prompt, resource) | `(string)` |
| `@deprecated`                | file, type, field, service, method, enumValue, middleware, event, errorField, tool, prompt, resource | `()` or `(string)`  |
| `@example(value)`            | field, errorField                                            | literal (string/int/float/bool; `null` only on an `any`, struct or map field) or array - **not** an object |
| `@requiresOneOf(a, b, ...)`  | type                                                         | idents or strings (or array literal) |
| `@mutuallyExclusive(a, ...)` | type                                                         | idents or strings (or array literal) |

### Field validators

`AppliesTo` column means the field's primitive (after resolving scalars) must be in that category, or the validator is rejected.

> **Required-by-default**: every field is required unless the type carries `?`. There is no `@required` decorator - append `?` to the type to opt out (`name string?`). A JSON body that leaves a required member out, or sends it `null` without `@nullable`, is answered 400 `<json path>: required` (`items.sku: required`: no index or map key) before `Validate()`; `""`, `0`, `false`, `[]` and `{}` pass. A `@default` fills a member left out or sent as `null`, at any depth. A codec installed with `SetGlobalJSONCodec` must call a type's `json.Unmarshaler` (`server.Nullable[T]` tells an absent `@nullable` member from a `null` one).

| Decorator           | AppliesTo | Args               | Effect                        |
| ------------------- | --------- | ------------------ | ----------------------------- |
| `@length(n)` / `@length(min, max)` | string, bytes | `(int)` or `(int, int)` | Exact length (1 arg) or inclusive [min, max] (2 args); bytes count bytes |
| `@minLength(n)`     | string, bytes | `(int)`        | Length `>= n`                 |
| `@maxLength(n)`     | string, bytes | `(int)`        | Length `<= n`                 |
| `@pattern("regex")` | string    | `(string)`         | RE2 regex match; RE2 syntax ECMA-262 (the OpenAPI `pattern` dialect) lacks or reads otherwise, such as `(?i)`, `\z`, `(?P<n>`, `[[:alpha:]]`, `\pL`, `{,3}`, warns `pattern/not-ecma` |
| `@format(name)`     | string    | ident or string    | Named format (see list below) |
| `@gte(n)`           | number    | `(number)`         | Value `>= n` (inclusive)      |
| `@lte(n)`           | number    | `(number)`         | Value `<= n` (inclusive)      |
| `@gt(n)`            | number    | `(number)`         | Value `> n` (strict)          |
| `@lt(n)`            | number    | `(number)`         | Value `< n` (strict)          |
| `@range(min, max)`  | number    | `(number, number)` | Both bounds, inclusive        |
| `@positive`         | number    | `()`               | Value `> 0` (= `@gt(0)`)      |
| `@negative`         | number    | `()`               | Value `< 0` (= `@lt(0)`)      |
| `@multipleOf(n)`    | integer   | `(number)`         | Divisible by `n`              |
| `@minItems(n)`      | array, map | `(int)`           | At least `n` elements         |
| `@maxItems(n)`      | array, map | `(int)`           | At most `n` elements          |
| `@uniqueItems`      | array     | `()`               | All elements distinct         |
| `@maxSize(N)`       | file      | `(size)`           | Multipart upload size cap, held while the part is read (400 `<name>: file size exceeds N bytes`) |
| `@mimeTypes([...])` | file      | strings or string array | Multipart media types or `type/*` ranges; parameters and case of the part's Content-Type are ignored |

**`@format` values**: `email`, `url`, `uri`, `uuid`, `datetime`, `date`, `time`, `phone`, `ipv4`, `ipv6`, `cidr`, `mac`, `creditcard`, `base64`, `base64url`, `hexcolor`, `json` - all on string-shaped fields - plus `raw`, which is not a check and is valid ONLY on `bytes` (see the type table). Each follows its RFC, as the OpenAPI `format` of the same name does (`datetime` publishes as `date-time`): `email` is a bare addr-spec (no display name, comment or angle brackets); `url` an `http`/`https` URI with a host; `uri` an RFC 3986 URI, RFC 3986 characters only; `datetime` an RFC 3339 date-time (`t`/`z` in either case, offset within ±23:59, a leap second at 23:59:60 UTC); `time` an RFC 3339 full-time, offset required (`15:04:05Z`); `ipv4` excludes IPv4-mapped IPv6 addresses, which `ipv6` takes, zones refused; `base64url` takes padding or none; `phone` needs a digit. A `@default` must pass the same check.

Validators on `errorField` are emitted as OpenAPI schema constraints and a `<Name>Body.Validate()` that nothing calls (no runtime check on server-emitted error bodies). Every string/number validator above may also sit directly on a `scalar` declaration to bake the constraint into the scalar type (`scalar Email string @format(email) @maxLength(254)`).

### Field bindings (mutually exclusive)

| Decorator | Sites             | Args               | Reads from / writes to                     |
| --------- | ----------------- | ------------------ | ------------------------------------------ |
| `@body`   | field             | `()`               | Request body (a name argument is accepted and ignored; `@json` sets the key) |
| `@path`   | field             | `()` or `(string)` | URL path parameter `{name}`                |
| `@query`  | field             | `()` or `(string)` | URL query string                           |
| `@header` | field, errorField | `()` or `(string)` | Request header / response header on responses and errors |
| `@cookie` | field, errorField | `()` or `(string)`, then `path: "/"`, `domain: "..."`, `maxAge: 24h`, `httpOnly: bool`, `secure: bool`, `sameSite: lax`/`strict`/`none` | Request cookie / response cookie on responses and errors; a cookie the server sets takes the named attributes, `Path=/`, `HttpOnly`, `Secure` and `SameSite=Lax` for those left out; `sameSite: none` needs `secure` |
| `@form`   | field             | `()` or `(string)` | Multipart form field                       |

The optional string is the explicit wire name. Without it, the wire name is the DSL field name verbatim.

A field with no binding decorator whose name matches a `{name}` in the route (or in `openapi.basePath`) binds to the path on every verb; any other falls back to `body` for body verbs (POST/PUT/PATCH) and `query` for non-body verbs (GET/DELETE/HEAD/OPTIONS).

### Field metadata

| Decorator         | Sites             | Effect                                                                                           |
| ----------------- | ----------------- | ------------------------------------------------------------------------------------------------ |
| `@nullable`       | field, errorField | Accept JSON `null` as a legal value (Go: pointer wrap if base is not already nilable)            |
| `@default(value)` | field, errorField | Fill an absent request member, at any depth (on an error field: `New<Name>Err` gives an optional field the body leaves nil its default). Works on string, bool and number primitives, scalars over them, enums, and single-level arrays of those; `bytes`, `datetime`, `file`, `any` and nested arrays are `decorator/conflict`. |
| `@sensitive`      | field, errorField | Server-only. `json:"-"`, omitted from OpenAPI. No validators, bindings, `@json`, `@nullable`, `@default`. |
| `@json("key")`    | field, errorField | JSON key when it is not the field name (a foreign contract, or a PascalCase key the parser reads as a mixin). Not with an off-body binding. |

`@default` belongs on an optional field (`?`): on a non-optional one it still fills a member left out or sent as `null`, and `decorator/default-needs-optional` warns until you add `?` (the formatter adds it on save), so `types.go`, `validate.go` and the OpenAPI agree the field is optional. `craftgo gen` prints the warning on stderr, and the editor shows it. For enum fields, the value is the bare ident (`@default(Active)`), checked as its wire value. The default must pass the field's validators and its scalar's (an array default: `@minItems` / `@maxItems` / `@uniqueItems`, and each element its scalar's); one that breaks them is `decorator/conflict`.

### Service / method

| Decorator                   | Sites           | Args                                   |
| --------------------------- | --------------- | -------------------------------------- |
| `@prefix("/path")`          | service, mcp    | `(string)`                             |
| `@group("name")`            | service, mcp    | `(string)`                             |
| `@middlewares(A, B, ...)`   | service, method, mcp, tool, prompt, resource | idents (or array literal) |
| `@tags(a, b, ...)`          | service, method | idents/strings (or array literal)      |
| `@security(A, B, ...)`      | service, method | variadic scheme idents (AND within one decorator, OR across multiple at one place); checked with `security.enforce`, see [Security](#security) |
| `@roles(A, B, ...)`         | service, method | variadic members of the `security.roles` enum; one per place, needs `security.enforce` and an `@security` |
| `@ignoreMiddleware`         | method          | `()` - clear inherited middleware chain |
| `@ignoreSecurity`           | method          | `()` - clear inherited `@security` and `@roles` |
| `@ignoreTags`               | method          | `()` - clear inherited tags             |
| `@hidden`                   | service, method, tool, prompt, resource | none (flag) - leave out of OpenAPI, or out of the lists of an `mcp` block; the route or member is still served |
| `@summary("...")`           | method, tool, prompt, resource | `(string)`              |
| `@operationId("name")`      | method          | `(string)`                             |
| `@status(code)`             | method          | `(int)`                                |
| `@errors(E1, E2, ...)`      | method, tool    | error idents (or array literal)        |
| `@passthrough`              | method          | none (flag) - both sides raw           |
| `@rawRequest`               | method          | none (flag) - logic reads `*http.Request` |
| `@rawResponse`              | method          | none (flag) - logic writes `http.ResponseWriter` |
| `@timeout(d)`               | method, tool, prompt, resource | `(duration)`            |
| `@maxBodySize(n)`           | method          | `(size)`                               |

`@hidden` on a method, a service or an `extend service` block leaves those methods out of the OpenAPI document, with each schema and security scheme only hidden methods use; their routes are still generated and served.

Raw sides: `@rawResponse` keeps request bind + validate and hands `w` to logic (stub `(w, r, req) error`); `@rawRequest` hands `r` over unread and JSON-encodes the returned response (stub `(r) (*Resp, error)`); `@passthrough` is both (stub `(w, r) error`). A `request` / `response` block on a raw side is a docs-only contract: OpenAPI and the generated types describe it, the transport never touches it. `@status` and response `@header` / `@cookie` fields on a raw response side are docs-only too. `@timeout` applies to raw routes (context cancel only). Runtime helpers: `server.WriteBytes`, `server.WritePrecompressed` (negotiates `Accept-Encoding` for a body stored compressed), `server.AcceptsEncoding`.

`@timeout(d)` and `@maxBodySize(n)` **override** (not stack on) the server-wide `handlerTimeout` / `maxBodySize` from `config.yaml` for that route - the decorator value is used as-is (it may be larger or smaller than the global default). The global applies only to routes without the decorator. Either way the route's limits wrap its own `@middlewares` too, so a middleware reading the body meets the cap and sees the deadline.

### Conflicts

- `@sensitive` + any of: validators, bindings (`@body`/`@path`/`@query`/`@header`/`@cookie`/`@form`), `@nullable`, `@default`
- `@nullable` + `@default`: a member sent as `null` takes the default, so it never reads as null
- `@passthrough` + `@rawRequest` / `@rawResponse`, or both flags together: `decorator/redundant` (warning, identical output)
- `@readOnly` + `@additive` / `@idempotent`: the last two say how a tool changes things

Wrong-site placement (`@prefix` on a field, `@length` on a number) fires `decorator/placement` or `decorator/typemismatch`. `@default` on a non-optional field fires `decorator/default-needs-optional` (warning; formatter auto-fixes on save).

### Event level

| Decorator          | Sites    | Args                  | Effect                                                                                     |
| ------------------ | -------- | --------------------- | ------------------------------------------------------------------------------------------ |
| `@contract("...")` | event    | `(string)`            | Override the wire identity. Default `<package>.<Event>`.                                     |
| `@doc` / `@deprecated` | event | see above         | `@doc` (else the comment above the event) heads the descriptor's comment, an empty `//` above the generated line; `@deprecated` changes no output. Nothing else applies at event level. |

### MCP level

All four are flags, and only tell an AI client what a tool does. Without them it is told that the tool may change and destroy things, does more when repeated and reaches outside the application.

| Decorator      | Sites     | The client is told                        |
| -------------- | --------- | ----------------------------------------- |
| `@readOnly`    | tool      | It changes nothing.                       |
| `@additive`    | tool      | It only adds, and overwrites or deletes nothing. |
| `@idempotent`  | tool      | The same call again changes nothing more. |
| `@closedWorld` | mcp, tool | It reaches nothing outside the application. |

A block also takes `@doc`, `@prefix`, `@group` and `@middlewares`; a tool `@doc`, `@summary`, `@deprecated`, `@errors`, `@timeout`, `@middlewares` and `@hidden`; a prompt and a resource the same as a tool but for `@errors` and the four flags; an `extend mcp` block `@group` and what a member in it takes but `@doc` and `@summary`, each member getting those its kind takes.

## CLI

| Command                          | Description                                                                         |
| -------------------------------- | ----------------------------------------------------------------------------------- |
| `craftgo init [path]`            | Scaffold a design folder with starter `craftgo.design.yaml`. Default path `design`. |
| `craftgo gen [path]`             | Walk up from `path` (or cwd) looking for `craftgo.design.yaml`, checking the direct subdirectories at each level (links to directories included; not hidden ones, `vendor` or `node_modules`; two matches at one level ask for `-f`) and stopping at the directory that holds `go.mod` or is a repository root, then generate. Each run first prints `craftgo: design <dir>, project root <dir>`. |
| `craftgo gen -f <design-folder>` | Skip walk-up; use the manifest at that folder.                                      |
| `craftgo gen -c <project-root>`  | Resolve `output.*` paths against this root, which must be an existing directory.     |
| `craftgo gen --target <go\|docs>` | Generate only the named target (repeatable; default all); the other targets' output is left untouched. An unknown or empty name exits 1. |
| `craftgo fmt [path]`             | Canonical-format `.craftgo` files, walking a directory as gen reads a design folder (links followed; hidden directories, `vendor`, `node_modules` and `.`/`_` files skipped; an unreadable directory warned of and skipped). Defaults to writing in place, through a rename that keeps the file's mode; a file it cannot write is reported and the rest still formatted, exit 1. |
| `craftgo fmt -l`                 | List files that would change (no write); exit 1 when any differs.                   |
| `craftgo fmt -w`                 | Write the formatted result back (default); `-w=false` prints it to stdout instead.  |
| `craftgo version`                | Print CLI version.                                                                  |
| `craftgo help [command]`         | Show top-level help, or one command's usage.                                        |

Exit codes: 0 (success), 1 (any error during gen/fmt/init, including semantic errors, a file `fmt -l` lists, and a bad flag or argument, printed with the command's usage), 2 (a missing or unknown command). A semantic warning is printed on stderr as `<file>:<line>:<col>: warning: <message>` and does not fail `gen`. The Go module path is read from `go.mod` walking up from the project root - run `go mod init <module>` before `craftgo gen` if `go.mod` is missing.

`craftgo-lsp` is a separate binary. Install with `go install github.com/craftgodotdev/craftgo/cmd/craftgo-lsp@latest`. Officially supported editor integration: VS Code only.

## `craftgo.design.yaml` (codegen config)

Lives **inside** the design folder. The folder is the design root; its parent is the project root.

```yaml
output:
  kind: application # application (default) | contracts
  types: ./internal/types # directory
  transport: ./internal/transport # directory
  routes: ./internal/routes # directory
  service: ./internal/service # directory
  middleware: ./internal/middleware # directory
  security: ./internal/security # directory; written with security.enforce
  wiring: ./internal/wiring # directory; Register (HTTP) and, with protos, RegisterGRPC
  svccontext: ./svccontext/svccontext.go # FILE PATH (single file)
  openapi: ./docs/openapi.yaml # FILE PATH (single file)
  config: ./config # directory
  main: ./main.go # FILE PATH (single file)
  pb: ./internal/pb # directory; protoc plugins' output; "-" runs no plugin
  grpc: ./internal/grpc # directory; one package per proto service
  fileCase: snake # snake (default) | kebab | camel - generated file/dir names only; URL routes and Go identifiers unaffected

events: # optional; a design with no event generates nothing either way
  targets: # one row per language; omitted, a design with events gets this Go row; [] generates none
    - lang: go
      out: ./internal/events # "-" skips the target

proto: # read only when the design folder holds .proto files
  includes: [] # extra import roots for protos you import but do not own; only read, so they may lie outside the project
  plugins:
    go: "" # empty: `go tool protoc-gen-go`
    goGrpc: "" # empty: `go tool protoc-gen-go-grpc`

openapi:
  title: My API
  version: 1.0.0
  description: My API description # optional
  basePath: /api
  securitySchemes:
    bearer:
      type: http
      scheme: bearer
      bearerFormat: JWT

security: # optional; without it @security only documents
  enforce: true # the server checks each @security and @roles
  roles: account.Role # the enum whose members an @roles lists; needs enforce
```

All `output.*` paths resolve against the **project root** (the design folder's parent, or `-c`; the module path comes from the nearest `go.mod` at or above it) and must stay inside it; a backslash reads as a slash on every OS. Override any of them to relocate the corresponding artifact. `"-"` turns off `output.main`, `output.openapi` and `output.pb` (and an event target's `out`); on any other key it is an error: `craftgo: output.types cannot be "-" - other generated code imports this package, so there is nothing to disable; "-" is for output.main, output.openapi, output.pb and the event targets`. Quote it, as a bare `-` is YAML's list marker. Setting `main: "-"` also skips `config/` and `svccontext/svccontext.go`, which gen notes is yours to write; the middleware and security scaffolds and `svccontext/middlewares.go` are still generated.

The Go module path is **not** in this file. craftgo reads it from `go.mod` at gen time.

A key the manifest does not declare is ignored: `craftgo gen` names it on stderr (`craftgo: warning: output.typs is not a manifest key and is ignored`) and generates, and the editor shows the warning on the manifest. Each removed key (`design`, `output.services`, `output.consumeMiddleware`, `events.asyncapi`, an event target's `layout`) is an error that says what to do instead. A second YAML document after `---` is ignored with a warning.

`output.kind: contracts` generates only what other projects import - payload types, the event library and the documents - and stops before the application half. Its defaults move out of `internal/`, which Go forbids importing across modules: `output.types: ./gen/types` and `events.targets[].out: ./gen/events`.

### Stale output is pruned

A generated header - `// Code generated by craftgo. DO NOT EDIT.` in Go, `# Generated by craftgo. DO NOT EDIT.` in the YAML documents - is the whole record. At the end of a run craftgo walks the output directories the manifest names, deletes every file carrying that header the run did not write, and removes the directories that leaves empty. It covers transport, routes, wiring, `svccontext/middlewares.go`, the event packages, the `output.types` folder of a DSL package the design drops, the OpenAPI document, `output.grpc`, and the pb code of the design's protos under `output.pb` (unless it is `"-"`): a file where the plugins write the code of the proto its header names as the source, no `proto.includes` root holding it, in a directory a design proto writes into - or, in one none writes into any more, a file whose header names craftgo as the compiler (`protoc v0.0.0-craftgo`), so protoc and buf output stays. A design with no proto sweeps nothing under `output.pb`. The OpenAPI document, `wiring.go`/`grpc.go` and `middlewares.go` are swept as those files alone, never another file beside or below them. The sweep follows a link to a directory that stays inside the project root, never one leading out of it, and on a file system that folds case it never takes a file the run wrote for a stale one under another spelling. A Go event target turned off (`"-"`, `targets: []`) or moved leaves no library in its default directory (`./internal/events`, `./gen/events`): a craftgo-headed `<package>/events.go` there importing this design's `output.types` is swept. Nothing is stored on the side.

- An output directory belongs to **exactly one design**. Two different designs writing into one directory delete each other's output; share contracts through an `output.kind: contracts` project the deployables import. (Two manifests generating the *same* design into one directory is fine - they write the same files.)
- Gen-once territory is never walked: `output.service`, `output.middleware`, `output.security`, `output.config` and `main.go` are written only when missing, and neither those directories nor the project root is swept.
- Strip the header and the sweep stops seeing the file - it survives when the design stops producing it, but the next run still overwrites it if the design names that path.

### `openapi.basePath`

Single string used as the path prefix in the generated spec (lands as `servers[0].url`, spelled as the routes take it: `api`, `/api/` and `//api` are all `/api`). The route of an `mcp` block does not start with it. Combine with per-service `@prefix` for full paths:

```yaml
openapi:
  basePath: /api
```

```craftgo
@prefix("/v1")
service UserService {
    get GetUser /users/{id} { request GetUserReq  response User }
    // -> /api/v1/users/{id} on the wire
}
```

A `{name}` segment of the basePath (`/t/{tenant}`) binds each request's field of that name like a path variable. The document declares it as a variable of `servers[0]`, not as an operation parameter, described by the field bound to it: its doc, an enum's values, and a default - the field's `@example`, else the enum's first value, else `0` or `false` for a number or a bool, else the variable's name. The document's server describes it so only when every operation does, bare when a raw operation binds it to no field; an operation describing it otherwise gets a server of its own.

### `openapi.securitySchemes`

Each key is the name referenced via `@security(<key>)`. Supported `type` values: `http`, `apiKey`, `oauth2`, `openIdConnect`, `mutualTLS`. Per-type extra fields:

- `http`: `scheme` (`bearer`, `basic`), optional `bearerFormat`
- `apiKey`: `in` (`header` / `query` / `cookie`), `name`
- `oauth2`: a `flows` object (e.g. `authorizationCode` with `authorizationUrl`, `tokenUrl`, and a `scopes` map); a run that writes the document stops on an oauth2 scheme with no flow, or a flow missing a URL its grant needs (`securityScheme "oauth2": flow authorizationCode has no tokenUrl: ...`)
- `openIdConnect`: `openIdConnectUrl`

`mutualTLS` has none. A run that writes the document stops on a scheme an `@security` names that lacks one of these fields, or has a `type` or an `in` outside these values. When the map declares any scheme, the semantic analyzer checks every `@security(<key>)` reference against it - unknown keys fail at gen time; with no scheme declared, any name passes and is documented as an `http` bearer JWT scheme. With `security.enforce: true` every scheme an `@security` names must be declared, and `mutualTLS` and an `http` scheme other than `bearer` and `basic` are refused.

## `config/config.yaml` (runtime config)

Read by generated `main.go` via `config.Load()`. Default content (the generated `config.yaml`, comments added; `example.config.yaml` documents every key, and also lists `otel.serviceName` and `metrics.serviceName`, empty, as per-signal overrides of the top-level `serviceName`):

```yaml
server:
  addr: ":8080"
  readTimeout: 30s # reading a whole request, body included; 0s = none
  handlerTimeout: 0s
  maxBodySize: 10485760 # 10 MiB when left out; 0 = no cap
  strictJSON: true
  compression:
    enabled: false
    minSize: 0
    level: 0

auth: # only when security.enforce guards a route with a bearerFormat: JWT scheme
  secret: "" # HS256, 32 bytes or more; or privateKey / publicKey in PEM, or jwksUrl / openIdConnectUrl of another issuer. Without a key the server does not start
  issuer: my-app
  audience: ""
  ttl: 15m

security: # only when it guards one with an openIdConnect scheme; a block per scheme, with the keys of auth
  sso:
    openIdConnectUrl: "https://sso.example.com/.well-known/openid-configuration" # from the manifest
    audience: ""

logging:
  level: info # debug | info | warn | error

serviceName: my-app # go.mod module path's last element, the one before a /vN suffix

otel:
  enabled: true
  exporter: none # none | stdout | otlp_grpc | otlp_http
  endpoint: ""

metrics:
  enabled: true
  exporter: prometheus # prometheus | otlp_grpc | otlp_http | none
  endpoint: ""
  adminAddr: ":9090"
  path: /metrics

docs:
  enabled: true
  ui: redoc # redoc | swagger | scalar
  path: /docs
  specPath: /openapi.yaml
```

With protos, `grpc: {addr: ":9000", handlerTimeout: 0s, reflection: true}` is added; a design whose only services are gRPC ones has no `server:` or `docs:`. craftgo reads no environment variable, but the OpenTelemetry SDK behind `telemetry.Init` reads its own `OTEL_*` variables: `OTEL_EXPORTER_OTLP_*ENDPOINT` when `endpoint` is empty, and `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_COMPRESSION`, `OTEL_RESOURCE_ATTRIBUTES` and `OTEL_TRACES_SAMPLER` even when it is set. Everything else comes from the YAML file. Edit `config/config.go` (gen-once) to add custom fields. `config.Load` logs a warning for a missing file (the defaults apply) and for each unknown key, which it skips. `main.go` stops at boot, naming the value, on an enabled signal's unknown `otel.exporter` / `metrics.exporter`, a `metrics.path` or docs path without a leading `/`, a `compression.level` outside -2..9, and a `docs.path` / `docs.specPath` the other, a health probe or a design route already serves (`srv.RegisterDocs` returns the error; `ServeDocs` panics with it).

## Generated layout

```
project/
├── design/
│   ├── craftgo.design.yaml
│   └── <pkg>/<file>.craftgo                       YOU WRITE
├── internal/
│   ├── types/<pkg>/                              GEN every run
│   │   ├── types.go
│   │   ├── validate.go
│   │   ├── enums.go
│   │   └── errors.go
│   ├── events/<pkg>/                             GEN every run (when the package declares an event)
│   │   └── events.go
│   ├── transport/<svc>/                          GEN every run
│   │   ├── <method>.go
│   │   └── bodies.gen.go                         (when a JSON body has a required member)
│   ├── service/<svc>/<method>.go           GEN ONCE
│   ├── routes/routes.go                          GEN every run (umbrella)
│   ├── routes/<svc>/routes.go                    GEN every run
│   ├── wiring/wiring.go                          GEN every run
│   ├── middleware/<name>_middleware.go           GEN ONCE per declared middleware
│   └── security/                                 GEN ONCE with security.enforce
│       ├── <scheme>_security.go
│       ├── principal.go
│       └── roles.go                              (when a method has an @roles)
├── svccontext/
│   ├── svccontext.go                             GEN ONCE
│   └── middlewares.go                            GEN every run
├── config/
│   ├── config.go                                 GEN ONCE
│   ├── config.yaml                               GEN ONCE
│   └── example.config.yaml                       GEN ONCE
├── docs/openapi.yaml                             GEN every run
├── main.go                                       GEN ONCE
├── go.mod                                        YOU WRITE (`go mod init`)
└── go.sum
```

`GEN every run` Go files start with `// Code generated by craftgo. DO NOT EDIT.` (`docs/openapi.yaml` with `# Generated by craftgo. DO NOT EDIT.`) and are overwritten on every `craftgo gen`; `GEN ONCE` Go files start with `// Scaffold generated by craftgo. Safe to edit; will not be overwritten.` and are written when missing and never touched again.

Default paths come from `applyDefaults()` in `internal/config/config.go`. Override any of them in `craftgo.design.yaml`.

File and directory names derived from DSL identifiers use `output.fileCase` (default `snake`), so service `UserService` method `CreateUser` produces `internal/transport/user_service/create_user.go` and `internal/service/user_service/create_user.go`. `enums.go` is emitted only when the package declares enums; `errors.go` only when it declares errors. An `mcp` block takes the place of `<svc>`, and a tool, a prompt or a resource that of `<method>`.

## Generated handler shape

Every method gets a handler that does:

```go
func <Method>(svcCtx *svccontext.ServiceContext) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        // 0. a JSON-body route answers 415 to a Content-Type other than application/json or
        // application/*+json, or to a body without one (no body and no Content-Type reaches the
        // decoder, which reports it missing); @rawRequest / @passthrough check nothing
        if !server.RequireJSONBody(w, r) {
            return
        }
        var req types.<Req>
        // 1. pre-fill the @default values of @query / @header / @cookie / @form fields
        req.Field = defaultValue
        // 2. decode JSON body (body verbs only): through a struct of pointers that tells an
        // absent member from a zero one, then into req, filling a @default where a member is absent or null
        var _b <req>Wire
        if err := server.JSON().Decode(r.Body, &_b); err != nil {
            server.WriteValidationError(w, r, err)
            return
        }
        if _m := _b.to(&req); _m != "" { // fills nested @default values too
            server.WriteValidationError(w, r, server.MissingMember(_m))
            return
        }
        // 3. bind @path / @query / @header / @cookie / @form fields
        // ...
        if err := req.Validate(); err != nil {
            server.WriteValidationError(w, r, err)
            return
        }
        l := service.New<Method>Service(r.Context(), svcCtx)
        resp, err := l.<Method>(&req)   // ctx is captured in the service, not passed
        if err != nil { server.WriteError(w, r, err); return }
        server.WriteResponse(w, r, http.StatusOK, resp, func(w http.ResponseWriter) {
            w.Header().Set("X-Total", strconv.Itoa(resp.Total)) // @header / @cookie fields, set
            http.SetCookie(w, &http.Cookie{Name: "sid", Value: resp.Session, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}) // once the body has encoded
        }) // encodes first; an encode error answers 500
    }
}
```

Plain Go. JSON goes through `server.JSON()` - the swappable codec (defaults to `encoding/json`, which reflects over the generated structs). A codec installed with `server.SetGlobalJSONCodec` must honour `omitzero`, which generated types put on optional list, map and `bytes` members, or a nil one goes out as `null` (`encoding/json`, sonic v1.15.0+ and goccy/go-json v0.11.1+ do; goccy/go-json v0.10.x/v0.11.0, jsoniter v1.1.12 and segmentio/encoding v0.5.4 do not), and must pass `null` to a `json.Unmarshaler`. Handlers register on `*http.ServeMux` via `srv.Handle("VERB /path", <Method>(svc), mws...)`.

## Generated logic shape

`internal/service/<svc>/<method>.go` (gen-once - you fill):

```go
type <Method>Service struct {
    log.Logger
    ctx    context.Context
    svcCtx *svccontext.ServiceContext
}

func New<Method>Service(ctx context.Context, svcCtx *svccontext.ServiceContext) *<Method>Service {
    return &<Method>Service{
        Logger: log.Default().WithContext(ctx),
        ctx:    ctx,
        svcCtx: svcCtx,
    }
}

func (l *<Method>Service) <Method>(req *types.<Req>) (*types.<Resp>, error) {
    // TODO: implement
    return nil, server.ErrNotImplemented
}
```

A new stub answers 501 `{"message":"not implemented"}` (`server.ErrNotImplemented`) until it is written; an RPC's stub returns `status.Error(codes.Unimplemented, "not implemented")`.

The struct embeds `log.Logger` so logic can call `l.Info(...)` directly. Trace IDs flow into log lines automatically when OTel is enabled.

## Runtime entry points

```go
import (
    "github.com/craftgodotdev/craftgo/pkg/log"
    "github.com/craftgodotdev/craftgo/pkg/server"
    "github.com/craftgodotdev/craftgo/pkg/telemetry"
)

tel, err := telemetry.Init(ctx, cfg.Config) // traces + metrics as configured in config.yaml
srv := server.New(svcCtx, server.WithTelemetry(tel.HTTPMiddleware())) // span opens outside Recovery and every Use middleware
srv.Use(server.AccessLog(log.Follow()))
wiring.Register(ctx, srv, svcCtx)
srv.Start(":8080")
```

`server.Server` wraps `*http.ServeMux`. `srv.Use` accepts any `func(http.Handler) http.Handler`. Routes register with `srv.Handle("VERB /path", ...)` using Go 1.22+ pattern syntax.

### Built-in runtime middleware

| Constructor                  | Effect                                                   |
| ---------------------------- | -------------------------------------------------------- |
| `server.Recovery(logger)`    | Panic -> 500 `{"message":"internal server error"}` + structured log, or log + aborted connection once the response started; auto-installed, outermost except for the `server.WithTelemetry` middleware, which wraps it so the panic line carries trace ids (health probes get Recovery only); `http.ErrAbortHandler` aborts it unlogged |
| `server.AccessLog(logger)`   | One `http access` line per request (health probes never reach it); `server.AddAccessFields(w, fields...)` adds to it |
| `server.BodyLimit(maxBytes)` | Cap request body size; over it, 413 `{"message":"request entity too large"}` |
| `server.Timeout(d)`          | Deprecated: use `srv.SetDefaultHandlerTimeout(d)` / `@timeout` |
| `srv.SetCORS(opts)`          | CORS headers + genuine-preflight short-circuit (opts via `server.CORSPermissive()` / `server.CORSStrict(origin)`; a Server method, not a `srv.Use` middleware) |
| `server.Compress(opts...)`   | gzip / deflate response compression (`opts` optional; panics on a `Level` outside -2..9, which `CompressOptions.Validate` reports) |

## Error response format

The default `server.WriteError`:

- Typed errors that marshal themselves, as every generated one does: their JSON - a declared body's fields, `{}` when every body field is optional and unset, or `{"code":"<CODE>","message":"<text>"}` for an error with no field on its JSON body (none, or only `@header`, `@cookie` and `@sensitive` ones). Status from `HTTPStatus()`.
- Other typed errors whose JSON is `{}`: `{"message":"<text>"}`, plus `"code":"<CODE>"` when the error implements `ErrCode() string`. Status from `HTTPStatus()`.
- Plain (non-`StatusError`) errors: `{"message":"internal server error"}` - the raw `err.Error()` text is logged with trace context but **never** written to the response (it routinely carries DSNs / file paths). Status 500.
- Context errors are the exception: an error wrapping `context.DeadlineExceeded`, or any context error after the request's own deadline passed, answers 504 `{"message":"gateway timeout"}`, unlogged (a dependency's deadline on a live request is logged at Warn, `dependency deadline exceeded`); once the client has gone, a context error writes nothing and logs nothing; a `context.Canceled` on a live request is an ordinary logged 500.

Every error the framework writes - `WriteError`, `WriteValidationError` (400, or 413 `{"message":"request entity too large"}` past the body cap), `RequireJSONBody` and a form route's parser (415 `{"message":"unsupported media type"}`), a body the connection fails to deliver (408 `{"message":"request timeout"}` past the read timeout, else 400 `{"message":"bad request"}`, the detail logged at Warn), the mux's 404 `{"message":"not found"}` and 405 `{"message":"method not allowed"}`, and a panic `Recovery` catches (500 `{"message":"internal server error"}`) - is `application/json; charset=utf-8` with `X-Content-Type-Options: nosniff`. The deprecated `server.Timeout` middleware answers a plain-text 503, and the route of an `mcp` block a plain-text 400 or 415 to a request that is no message of its protocol. None of these framework-written errors is in the OpenAPI document, which lists each operation's success response, its `@errors` and, with `security.enforce`, the 401 and 403 of its guard.

To customise the envelope: `server.SetHandleUnknownError(fn)` overrides the 500 for untyped errors (it never sees a deadline or a gone client's context error), and `server.SetDefaultValidationFailed(fn)` overrides the 400 (default `{"message": <err text>}`); a body read past its cap answers 413 without calling it. `server.WriteError(w, r, err)` / `server.WriteValidationError(w, r, err)` are the entry points the generated handlers call.

## Common patterns

### CRUD

```craftgo
type CreateUserReq {
    name  string @length(1, 80)
    email string @format(email)
}

type GetUserReq {
    id string @path
}

type User { id string  name string  email string }
type OkResp { ok bool }

@prefix("/v1")
service UserService {
    post   CreateUser /users     { request CreateUserReq  response User }
    get    GetUser    /users/{id} { request GetUserReq    response User }
    delete DeleteUser /users/{id} { request GetUserReq    response OkResp }
}
```

### Pagination with defaults

```craftgo
type ListReq {
    cursor string?
    limit  int? @default(20) @gte(1) @lte(100)
    sort   string? @default("created_at")
}

type ListResp {
    items  User[]
    cursor string?
    total  int?
}
```

### Path + body combination

```craftgo
type UpdateUserReq {
    id    string  @path
    name  string?
    email string? @format(email)
}
```

`id` rides the URL; the rest ride the JSON body (default for POST/PUT/PATCH).

### Multipart upload

```craftgo
type UploadAvatarReq {
    userId string @path
    file   file   @form @maxSize(2MB) @mimeTypes(["image/png", "image/jpeg"])
}

@prefix("/v1")
service UserService {
    // craftgo auto-detects multipart from the request's `file @form`
    // field - no content-type decorator needed.
    post UploadAvatar /users/{userId}/avatar {
        request  UploadAvatarReq
        response OkResp
    }
}
```

Beside a `file`, every body or `@form` field rides a form part: a string, bool, number, a scalar or enum over one, or a single-level array of those. A struct, map, generic instance or nested array there is `binding/type`. `@form` on a request with no `file` is `binding/form-without-file`: drop it and the field rides the JSON body. A binding decorator binds only on a field of the request, response or error type itself (a mixin's included); on a field of a type held as a nested value it is `binding/nested`.

### Custom error with body and headers

```craftgo
error TooManyRequests RateLimited {
    retryAfter int @header("Retry-After")
}

service UserService {
    @errors(RateLimited)
    post CreateUser /users { request CreateUserReq  response User }
}
```

In service code:

```go
return nil, types.NewRateLimitedErr(types.RateLimitedBody{RetryAfter: 30})
```

The client gets 429, `Retry-After: 30` and `{"code":"RATE_LIMITED","message":"Too many requests"}`: every field rides a header, so the body is the envelope. A body field is the caller's to fill, except an optional one left nil with a `@default`, which `New<Name>Err` fills.

### Server-only field

```craftgo
type Order {
    id          string
    customerId  string
    internalRef string @sensitive   // populated by service code, never on wire
}
```

### Extending a service across files

```craftgo
// design/users/service.craftgo
package users

middleware AuthRequired
middleware AdminOnly

@prefix("/users")
@middlewares(AuthRequired)
service UserService {
    get GetUser /{id} { request GetUserReq  response User }
}
```

```craftgo
// design/users/admin.craftgo
package users

extend service UserService {
    @middlewares(AdminOnly)
    delete PurgeUser /{id}/purge {
        request  GetUserReq
        response OkResp
    }
}
```

Both methods share `/users` prefix and `AuthRequired`. `PurgeUser` additionally runs `AdminOnly`.

## gRPC (proto as the design)

A `.proto` under the design folder is a gRPC design; no DSL involved. `craftgo gen` compiles it in-process, runs `protoc-gen-go` + `protoc-gen-go-grpc` through `go tool` (pin once: `go get -tool google.golang.org/protobuf/cmd/protoc-gen-go@latest google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest`), and writes:

```
internal/pb/<dir>/<file>.pb.go, <file>_grpc.pb.go   plugins (output.pb; "-" = run none, then go_package required)
internal/grpc/<svc>/server.go + <rpc>.go             REGEN: Server{pb.Unimplemented<Svc>Server; svcCtx}, one method per RPC
internal/service/<svc>/<rpc>.go                      GEN-ONCE: logic stub, same shape as HTTP
internal/wiring/grpc.go                              REGEN: RegisterGRPC(ctx, srv *rpc.Server, svcCtx) (shutdown, error)
config/ (grpc: addr/handlerTimeout/reflection), main.go (rpc.New + interceptors + RegisterGRPC)   GEN-ONCE
```

Logic signatures: unary `X(req *pb.Req) (*pb.Resp, error)`; server stream `X(req *pb.Req, stream grpc.ServerStreamingServer[pb.Resp]) error`; client stream `X(stream grpc.ClientStreamingServer[pb.Req, pb.Resp]) error`; bidi `X(stream grpc.BidiStreamingServer[pb.Req, pb.Resp]) error`. The server layer calls `rpc.Validate(req)` (a `Validate() error` on the message → `InvalidArgument`; a client-streaming or bidi RPC's logic gets its stream through `rpc.ValidateClientStream` / `rpc.ValidateBidiStream`, whose `Recv` runs the same check on every message) and `rpc.Error(ctx, err)` (status errors pass through; craftgo typed errors map HTTP status → code with an `ErrorInfo{Reason: ErrCode()}` detail; a context error becomes `Canceled` or `DeadlineExceeded`, unlogged; unknown errors log and answer `Internal`).

A proto you import but do not own goes under `proto.includes` (read, not generated, so it needs `option go_package`); a root inside the design folder makes its protos includes too. A design proto's `go_package` path is ignored. While the plugins run, gen refuses a copy of a well-known type or of a proto whose Go code the runtime links in (`google/rpc/*`, `google/api/httpbody.proto`, `grpc/health|reflection|binlog/*`, `opentelemetry/proto/*`, `io/prometheus/client/*`): its generated copy would register the file twice and panic at init. A `go_package` naming another module's package only draws a warning: init panics the same way if that module is linked in too, and `proto.includes` is the remedy. Gen also refuses protos whose directories, one Go package each, import one another in a ring (`a/a2.proto` → `b/b1.proto` → `a/a1.proto`), naming the imports that close it.

Runtime `pkg/rpc`: `rpc.New(svc, rpc.WithStatsHandler(tel.GRPCServerHandler()), rpc.WithReflection(bool))`, `Use(rpc.AccessLog(l))`, `Use(rpc.Timeout(d))` (unary only), Recovery always outermost, `grpc.health.v1` registered, `Start(addr)` / `Serve(lis)` / `Stop(ctx)` (a `Stop` first makes a later `Start` or `Serve` return at once). `tel.GRPCServerHandler()` emits spans + `rpc.server.call.duration`. A design of protos alone boots gRPC only; routes + protos boot both listeners. The generated `main.go` binds each listener before it logs the address (the real port of `:0`), shuts down with exit status 1 when one cannot bind, and on SIGINT/SIGTERM stops both at once - gRPC health `NOT_SERVING` as HTTP stops accepting - draining them side by side within a 5s budget.

Calling one: the pb client is generated (`pb.NewGreeterClient(cc)`), and the connection comes from `rpc.Dial(addr, rpc.WithClientStatsHandler(tel.GRPCClientHandler()), rpc.WithClientTimeout(d), rpc.WithClientAccessLog(l), rpc.WithClientTransportCredentials(c), rpc.WithDialOptions(...))`. **A gRPC client sends no `traceparent` without a stats handler**, so an uninstrumented caller breaks the trace at the wire. Dial once, keep the conn on the ServiceContext. Another module can import the client only when the pb code is outside `internal/` - `output.kind: contracts` puts it in `./gen/pb`.

## MCP blocks

An `mcp` block declares what an AI client gets over the Model Context Protocol: tools, which the model picks and calls, prompts, texts the user picks, and resources, texts a client reads by their URI:

```craftgo
@doc("Orders and returns of the signed-in customer.")
@prefix("/mcp/assistant")
@middlewares(SignedIn)
mcp Assistant {
	@doc("The customer's orders, newest first.")
	@readOnly
	tool ListOrders {
		request  ListOrdersReq
		response OrderList
	}

	@doc("Cancel an order that is not on its way yet. The customer is asked to confirm it.")
	tool CancelOrder {
		request  CancelOrderReq
		ask      CancelForm
		response Order
	}

	@doc("Sum up what you spent in a month.")
	prompt MonthlySpending {
		request  MonthlySpendingReq
		response Text
	}

	@doc("One order: what is in it, what it cost and where it is.")
	resource OrderDetails /orders/{id} {
		request  OrderKey
		response Order
	}
}

type CancelForm {
	@doc("Where the money goes.")
	refundTo RefundTo
	@doc("What the shop could do better.")
	comment  string?  @maxLength(500)
}

type MonthlySpendingReq {
	@doc("The month, such as 2026-11.")
	month string @pattern("^[0-9]{4}-[0-9]{2}$")
}

type OrderKey {
	id string @pattern("^[0-9]+$")
}

scalar Text string
```

- A block is one route, `POST` on its `@prefix`, or on `/mcp/<kebab-cased name>` without one, on the same `server.Server` as the services and registered by the same `wiring.Register`. A design may have several. An empty block registers nothing.
- A tool generates what a method does, a handler and a gen-once stub, and a call runs that handler with the arguments as the JSON body: required members, `@default`, validators and typed errors work as on a `post`. An argument the request does not declare is refused, whatever `server.strictJSON` says.
- A client calls `ListOrders` as `list_orders`. Its title is `@summary`, else `List orders`.
- The model reads `@doc`, never a `//` comment: a block's as the server's instructions, a tool's as its description, an argument's joined by that of its type. A tool without one is `tool/doc-missing`; an argument without one, or an error in `@errors` without one, is a warning. The schema of the arguments carries `@default`, `@example` and the validators. In an argument's `@doc`, say which tool returns the id it takes, and ask for no id the logic can look up. A text that names a tool the block does not list draws `tool/unknown-name`.
- Request and response are one JSON message each: no field bound with `@path`, `@query`, `@header`, `@cookie` or `@form` and no `file` (`tool/binding`, `binding/file-position`), and no request that contains itself (`tool/recursive-request`). The response is text to the model, with no schema. An id that can pass 2^53 is a `string`: many clients round a whole number that large.
- A call that fails is a 200 whose result has `isError` and the text `CODE: <text>`: the error's `@doc` when `@errors` names it, else its message. A validation failure reads as on a method (`limit: out of range [1, 50]`), a deadline `gateway timeout`, an unknown error `internal server error`. The `http access` line has the tool and its status as `tool` and `tool_status`, or the code of an error of the protocol as `mcp_error`.
- The block's `@middlewares` run on the route before the member is known, so authentication belongs there; a member's own run around it. A member takes no `@ignoreMiddleware`. `@timeout` replaces `server.handlerTimeout` for its member.
- `ask` names the form the logic can put to the user with `mcp.Ask` (below). Each field is one value: `string`, `bool`, a number, `datetime`, an enum of strings, none empty, or a scalar over one of these, optional or not. Anything else, a bound field and a `@sensitive` one are `tool/form`: a form must not ask for a secret. The user sees the field's name in words, its `@doc`, each enum value with its `@doc`, and the `@default`.
- A prompt is a text the user picks, in Claude Code the slash command `/mcp__<server>__monthly_spending 2026-11`, with the arguments by their order in the design. The logic returns the text, written as the user would say it: `text := types.Text("..."); return &text, nil`. `response` is required and a scalar over `string` (`prompt/response`). Each argument is one value: `string`, `bool`, a number, an enum or a scalar over one of these, never a list, a type or a `datetime` (`prompt/argument`). A prompt needs a `@doc`, which the user picks it by, and takes no `@errors`. One that fails is an error of the protocol: `month: does not match pattern`, or `CODE: <message>` of a typed error. The access line has `prompt` and `prompt_status`.
- A resource is a text a client reads by its URI, the block's name in kebab-case and the path: `assistant://orders/{id}`, or without a path its own name in kebab-case, `assistant://return-policy`. `@prefix` is no part of it, and renaming the block changes it. `request` has a required field for each variable of the path, one segment and one value each, and no other field (`resource/request`), so what takes a filter is a tool. A variable of the block's route cannot be one of a resource. No two resources may answer one URI, but `/orders/latest` beside `/orders/{id}` is fine; the path `/` is an error too (`resource/path`), as are a trailing slash and a `{rest...}` (`syntax/parse`). `response` is required: a scalar over `string` or an enum of strings goes out as `text/plain`, anything else as JSON. A resource needs a `@doc` and takes no `@errors`. A block with resources is not named `File`, `Http` or `Https` (`resource/scheme`). An unknown URI and a 404 of the logic are `Resource not found`. The access line has `resource` and `resource_status`.
- Middlewares guard a resource as they do a tool, but a URI is easy to guess: check in the logic that what it names belongs to the caller. Claude Code lists the resources without a variable and does not ask by itself for the others, so what the model has to look up is a tool.
- A change that would refuse a call of the old list is a new tool, in an `extend mcp` block with a `@group` for its files: mark the old one `@deprecated("Call return_order_v2.")`, then `@hidden`, which leaves the list and still answers, then delete it.

Asking the user, in the logic of a tool:

```go
var form types.CancelForm
question := fmt.Sprintf("Cancel order %s and refund %s?", order.ID, order.Total)
if err := mcp.Ask(l.ctx, question, &form); err != nil {
	return nil, err // as it is, or wrapped with %w
}
return l.svcCtx.Orders.Cancel(l.ctx, order.ID, form.RefundTo, form.Comment)
```

- `mcp.Ask` ends the call with the question. The client asks the user and makes the call again with the answer, and the logic runs again from its start, middlewares included. So read before `mcp.Ask` and write after it, word the message the same both times (no time or random number in it), and put one question in a call.
- `mcp.Ask(l.ctx, "Delete it?", nil)` asks for a plain yes or no, in any tool, without an `ask`.
- A user who declines or closes the form is `mcp.ErrDeclined`, a 409, and the model reads `the user declined`. A client that cannot ask, as it speaks a protocol before 2026-07-28 or offers no forms, is `mcp.ErrCannotAsk`, a 412. An answer that fails the form's validators is asked for again, with the reason below the message. A question is logged with `tool_status` 202.
- The answer says what the user chose, not who they are: authorization stays with the middlewares.

Runtime `pkg/mcp`: the generated `routes.go` passes `mcp.Handler(srv, mcp.Info{...}, mcp.Tool{...}, mcp.Prompt{...}, mcp.Resource{...}, ...)` to `srv.Handle`. Run `go mod tidy` after the first block. Connect with `claude mcp add --transport http <name> <url> --header "Authorization: Bearer ..."`. A page of another origin needs `srv.SetCORS` with `Mcp-Protocol-Version`, `Mcp-Method` and `Mcp-Name` in its `AllowedHeaders`. The OpenAPI document has nothing of the block in it.

## Things craftgo does not do

- MCP progress messages, resource subscriptions or OAuth
- Service discovery (etcd, k8s)
- Database model generation
- Runtime middleware library (ratelimit, breaker) - use any `func(http.Handler) http.Handler` (or a gRPC interceptor)
- Sessions, refresh tokens, a key set (JWKS) or discovery document of its own, or a check of `mutualTLS`; `@security` guards the methods of a service, not gRPC or an `mcp` block
- Multi-language client gen - emit OpenAPI and run a generator over it; Go is craftgo's only source-code target
- Broker adapters in the core module - `pkg/events` defines the transport interfaces and depends on nothing; the Kafka and NATS adapters ship as their own modules under `pkg/events/`, and anything else (RabbitMQ, SQS) is an external `Publisher` / `Subscriber`
- Custom routers - uses Go 1.22+ stdlib `*http.ServeMux`
- Environment-variable config - craftgo reads no environment variable (the OpenTelemetry SDK still reads its own `OTEL_*` ones)

## Things craftgo guarantees

- Generated code compiles, and the server starts, for a design Go and `net/http` can carry out; one with an enforced `bearerFormat: JWT` scheme starts once `auth:` in `config.yaml` has a key, and one with an `openIdConnect` scheme while its provider answers. A few designs `craftgo gen` accepts are the design's to fix: a type holding itself by value, directly or through another type, a mixin or a generic argument (make one link optional, a list or a map); a name Go keeps for itself, as a package, service or `@group` named `internal`, a proto directory named `error` or `nil`, or a `.proto` file whose name ends in a GOOS or GOARCH suffix (`push_ios.proto`); and a `HEAD` route overlapping a `GET` one, which ServeMux refuses at startup
- `craftgo gen` is deterministic (same input -> same output)
- Logic stubs (`internal/service/...`) are never touched after first creation
- The generated OpenAPI is structurally valid OAS 3.1 and renders cleanly in Swagger UI, ReDoc, and openapi-generator (Spectral / Redocly may flag nullable-union representations under their default 3.1 rulesets), its security schemes included: a run stops on one that lacks a field its type requires. Two paths that differ only in a variable's name, as `/items/{id}` beside `/items/{itemId}`, are written as designed, though OAS 3.1 forbids them: give the variable one name
- The runtime is `net/http` only - no fork, no patch, no parallel runtime
- The DSL is a closed set: unknown decorators fire `decorator/unknown` at gen time, never silently ignored
- The event model carries no broker or codec concept: transports, codecs, groups and consumer middleware are the application's runtime wiring, never the design's

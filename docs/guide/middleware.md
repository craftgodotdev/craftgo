# Middleware

Middleware in craftgo is a regular `func(http.Handler) http.Handler`. There are two ways to wire it up: directly in `main.go`, or declared in the DSL and attached to services, methods, `mcp` blocks or their members.

This page is the **HTTP** side. Event consumers have their own middleware - a different Go shape (`func(sub events.Subscription, next events.Handler) events.Handler`), never declared in the DSL, but the same outermost-first ordering as below. See [Middleware](/guide/events#middleware) in the events guide.

## At a glance

```
[ 1 ] Runtime middleware - srv.Use(...) in main.go - applies to every request
[ 2 ] Declared middleware - DSL keyword + @middlewares(...) - per service, method, mcp block or member of one
```

(For consumers: `bus.Use(...)` is the same idea on the events side - a chain built in ordinary Go where the bus is, covered in the [events guide](/guide/events#middleware).)

Use **runtime middleware** for cross-cutting concerns that apply globally regardless of the API contract: access log, compression, request-wide guards of your own. Tracing and metrics go in with `server.WithTelemetry` at `server.New`, and Recovery is built into the server.

Use **declared middleware** when the DSL needs to know about it: what opts in, and in which order.

To check who calls, declare `@security` rather than a middleware: with `security.enforce: true` the server reads the credential and refuses the request itself, and the document says the same. See [Security](/guide/security). The auth middlewares on this page are for a project without that switch, and for an `mcp` block.

The rest of this page covers each in detail.

## Runtime middleware (no DSL involved)

For cross-cutting concerns that apply globally regardless of the API contract, use `srv.Use`:

```go
srv := server.New(svcCtx, server.WithTelemetry(tel.HTTPMiddleware())) // traces + metrics, outside Recovery and every Use
srv.Use(server.AccessLog(log.Follow())) // log.Follow writes through log.Default as it is at each line
srv.SetDefaultMaxBodySize(1 << 20) // default body cap; a per-method @maxBodySize overrides it
```

Order matters. The first `Use` is the outermost frame of the `Use` chain; the `WithTelemetry` middleware and Recovery wrap the whole chain.

## Declared middleware (DSL-driven)

Declare a middleware once at file (package) level:

```craftgo
// design/shared/middlewares.craftgo
package shared

middleware AuthRequired
middleware RateLimit
middleware CORS
middleware RequestID
```

A middleware name is global to the whole design: any package references it by its bare name (or qualified, `shared.AuthRequired`), and declaring one name in two packages is a `middleware/collision` error. `Config` and `Middlewares` name fields `ServiceContext` declares itself, so neither is a middleware name (`decl/go-name-collision`), nor is `Security` with `security.enforce: true` (`middleware/collision`), and two names whose scaffolds write one file, as `APIKey` and `ApiKey` both write `api_key_middleware.go`, are `middleware/collision`. Declarations do not live inside a service body.

Codegen produces:

- A typed slot on `ServiceContext.Middlewares` for each name (e.g. `svc.AuthRequired`, `svc.RateLimit`)
- An empty stub at `internal/middleware/<name>_middleware.go` you fill in
- A registration step in main.go that wires your stubs into the slots

The DSL only carries the contract (the name and where it applies). The implementation lives in the stub.

### Implementing a stub

```go
// internal/middleware/auth_required_middleware.go
func NewAuthRequiredMiddleware() server.Middleware {
    return func(next http.Handler) http.Handler {
        return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            token := r.Header.Get("Authorization")
            if !strings.HasPrefix(token, "Bearer ") {
                http.Error(w, "unauthorized", http.StatusUnauthorized)
                return
            }
            next.ServeHTTP(w, r)
        })
    }
}
```

The signature matches `server.Middleware`, the same shape as any `func(http.Handler) http.Handler`.

### Wiring in main.go

The generated `main.go` already wires every declared middleware. You can edit `main.go` to pass parameters:

```go
svc.AuthRequired = middleware.NewAuthRequiredMiddleware(jwtVerifier)
svc.RateLimit    = middleware.NewRateLimitMiddleware(redisClient, 100)
```

`main.go` is gen-once - your edits stick across regenerations.

## Attaching middleware to services and methods

Use the `@middlewares` decorator. The order matches the order they will run.

### Per-service

Every method in the service runs the listed middlewares:

```craftgo
@prefix("/users")
@middlewares(RequestID, RateLimit, CORS, AuthRequired)
service UserService {
    get GetUser /{id} { request GetUserReq  response User }
    post CreateUser / { request CreateUserReq  response User }
    delete DeleteUser /{id} { request GetUserReq }
}
```

All three methods inherit the same chain.

### Per-method

A method-level `@middlewares` appends additional frames after the service-level chain:

```craftgo
@prefix("/users")
@middlewares(AuthRequired)
service UserService {
    get GetUser /{id} { request GetUserReq  response User }

    @middlewares(AdminOnly)
    delete DeleteUser /{id} { request GetUserReq }
}
```

`DeleteUser` runs `AuthRequired` then `AdminOnly`. `GetUser` only runs `AuthRequired`.

### On an `mcp` block

The middlewares of an [`mcp` block](/guide/mcp) run on its one route, before the member is known, so a client that one of them refuses does not get the lists either. Those of a member run around that member:

```craftgo
@middlewares(AuthRequired)
mcp Assistant {
	@doc("The orders of the signed-in customer.")
	@readOnly
	tool ListOrders {
		response OrderList
	}

	@doc("Refund an order to the customer.")
	@middlewares(AdminOnly)
	tool RefundOrder {
		request  RefundOrderReq
	}
}
```

When `AdminOnly` refuses, the call fails and the model reads why; the HTTP response is still a 200. A value `AuthRequired` puts on the request context reaches the logic of every member. A tool that [asks the user](/guide/mcp#ask-the-user) is called again with the answer, so both chains run again too. A middleware of a prompt gets a `GET` with the arguments in the query, one of a resource a `GET` with its URI as `uri` in the query and the variables of that as path values, and a client either refuses gets an error in place of the text.

## `extend service` for cross-file additions

A service can be defined in one file and extended in others. Extension blocks add methods to the original service without redeclaring its decorators.

```craftgo
// design/users/service.craftgo
package design

@prefix("/users")
@middlewares(AuthRequired)
service UserService {
    get GetUser /{id} { request GetUserReq  response User }
}
```

```craftgo
// design/users/admin.craftgo
package design

extend service UserService {
    @middlewares(AdminOnly)
    delete DeleteUser /{id} { request GetUserReq  response shared.OkResp }
}
```

The extended methods live under the same `/users` prefix and inherit `AuthRequired` from the primary block. Their own `@middlewares(AdminOnly)` appends to that chain.

When to use `extend`:

- Split a large service across files for readability
- Keep admin / internal endpoints next to the public ones but easy to find

An `extend` block can also carry any method decorator but `@operationId` (`@middlewares`, `@security`, `@tags`, `@deprecated`, `@timeout`, ...) - those propagate to every method inside. Useful for the 50/50 split: primary holds public endpoints, an extend block holds the authenticated chain.

```craftgo
service Users {
    get  Healthz /healthz { response HealthResp }   // public
    post Signup  /signup  { request SignupReq response User } // public
}

@middlewares(AuthRequired)
extend service Users {
    get    List /users      { response UserList }    // inherits AuthRequired
    delete Del  /users/{id} { request GetUserReq response OkResp } // inherits
}
```

Restrictions:

- The extended service must exist somewhere in the same package.
- `@prefix` lives on the primary `service` block; an extend block carrying it raises `service/extend-decorator-not-method`. `@group` is allowed on an extend block and moves that block's methods into the group's directory.
- Inside an extend block, individual methods may opt out of the inherited chain via `@ignoreMiddleware`, and an `@ignoreMiddleware` on the block itself opts out every method of the block (see [Opt-out: `@ignoreMiddleware`](#opt-out-ignoremiddleware) below).

## Opt-out: `@ignoreMiddleware`

A method with `@ignoreMiddleware` drops the inherited middleware chain (from primary + extend block) entirely. The method-level chain (if any) then starts from empty - useful for a public endpoint sitting inside an otherwise-authenticated service, or for an admin endpoint that needs a completely different chain:

```craftgo
@middlewares(AuthRequired, RateLimit)
service Secured {
    get ListItems / { response ItemList }              // chain: [AuthRequired, RateLimit]

    @ignoreMiddleware
    get Healthz /healthz { response HealthResp }       // chain: [] - no middleware

    @ignoreMiddleware
    @middlewares(BasicAuth, Audit)
    post Reset /reset { request ResetReq response OkResp } // chain: [BasicAuth, Audit] - reset + replace
}
```

The combine semantic is **clear-then-append**: `@ignoreMiddleware` clears the inherited chain, then any method-level `@middlewares(...)` decorators append to the now-empty chain.

`@ignoreMiddleware` takes no arguments. Pair it with `@ignoreSecurity` / `@ignoreTags` to drop those inherited chains too: `@ignoreMiddleware` leaves the check of an enforced `@security` in place. On an `extend service` block it applies to every method of the block: the primary service's chain is dropped, and the block's own `@middlewares(...)` start the chain afresh. A method of such a block may write its own, which drops the block's chain too; two at one place are `decorator/duplicate`.

## Middleware order at runtime

For a request to a method like `DeleteUser` above, the chain executes outermost-first:

```
[runtime] server.WithTelemetry middleware (traces + metrics), when set
[runtime] Recovery (installed by the server)
[runtime] CORS, when srv.SetCORS is set - it answers a preflight here
[runtime] srv.Use middleware in declaration order
[runtime] @timeout / @maxBodySize (server.WithLimits), else the server's default handler timeout and body cap
[DSL]     @security, then @roles, with security.enforce     } the per-route mws routes.go
[DSL]     service-level @middlewares in declaration order  } passes to srv.Handle
[DSL]     method-level @middlewares appended                }
[handler] decode body, validate, call logic, encode response
```

The health probes are answered ahead of all of it, inside Recovery only. A route's limits wrap its own `@middlewares`, so a middleware that reads the body, as a webhook signature check does, meets the body cap, and one that calls a dependency sees the deadline. On the route of an `mcp` block, a member's own `@timeout` and `@middlewares` come last, around its handler.

An HTTP middleware does its work on the way IN, so the first one listed is the first to run and that reads the way it sounds. A consumer [`events.Chain`](/guide/events#middleware) folds the same way - first listed is outermost - so the intuition carries over unchanged.

Recovery wraps every `srv.Use` and per-route middleware, so a panic in any of them surfaces as 500 `{"message":"internal server error"}` with its stack logged, instead of a connection `net/http` drops. Only the `WithTelemetry` middleware sits outside it, so the panic line carries the trace ids; a panic in that middleware itself is not recovered. The generated `routes.go` reads the DSL `@middlewares(...)` values as typed fields on `svcCtx` (e.g. `svcCtx.AuthRequired`, `svcCtx.RateLimit`, pre-wired at startup by `main.go`) and passes them as variadic args to `srv.Handle(pattern, h, mws...)`. The service- and method-level chains are merged into one flat, outermost-first list before the call (first entry = first hit on the way in). See the [Runtime API](/reference/runtime-api#chain) for composing your own chains with `server.Chain`.

## Accessing middleware values from logic

A middleware that puts data on the request context is read by your service code:

```go
// in middleware
ctx := context.WithValue(r.Context(), userKey, principal)
next.ServeHTTP(w, r.WithContext(ctx))

// in the logic stub
func (l *GetUserService) GetUser(req *types.GetUserReq) (*types.User, error) {
	p, ok := l.ctx.Value(userKey).(*Principal)
	if !ok {
		return nil, types.NewUnauthorizedErr()
	}
	...
}
```

Use a typed key (`type ctxKey int`) to avoid stringly-typed lookups. The caller an enforced `@security` accepted is there already, for a middleware and the logic alike: [`security.From(ctx)`](/guide/security#reading-the-caller).

## What declared middleware is not

- Not auto-imported - the stub file is a starting point you customize
- Not configured by the DSL - rate limits, allowed origins, JWT issuers belong in your config (`config.yaml`) and read inside the middleware
- Not transport-aware on its own - if you later add a gRPC transport, write a separate gRPC interceptor with the same business logic; the DSL middleware applies only to HTTP handlers

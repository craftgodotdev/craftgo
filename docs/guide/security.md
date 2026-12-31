---
title: Security
description: Guard the routes of a design with @security and @roles - what the generated server checks, in which order, and the few functions your project writes.
---

# Security

`@security` says how a caller proves who they are, and `@roles` which callers may call. With `security.enforce: true` in the manifest the generated server checks both before a request reaches your code. craftgo finds the credential, keeps the order and writes the refusals; your project says whether a credential is good and what a role allows.

## At a glance

The manifest declares the scheme and turns the guard on:

```yaml
# design/craftgo.design.yaml
openapi:
  securitySchemes:
    bearer:                 # Authorization: Bearer <JWT>
      type: http
      scheme: bearer
      bearerFormat: JWT

security:
  enforce: true
  roles: account.Role       # the enum whose members an @roles lists
```

The design names them:

```craftgo
@prefix("/orders")
@security(bearer)
service Orders {
	@doc("The orders of the user who calls.")
	get Mine /mine {
		response OrderList
	}

	@doc("Refund an order.")
	@roles(Admin, Seller)
	post Refund /{id}/refund {
		request  OrderRef
		response Order
	}
}
```

And the project fills in two functions that `craftgo gen` leaves for it, who the caller is and what a list of roles asks of them:

```go
// internal/security/bearer_security.go
func NewBearerSecurity(jwt *auth.JWT) auth.Verifier {
	return auth.JWTVerifier(jwt, func(r *http.Request, c *auth.Claims) (*Principal, error) {
		role, _ := c.Extra["role"].(string)
		return &Principal{ID: c.Subject, Role: account.Role(role)}, nil
	})
}

// internal/security/roles.go
func NewRoles() auth.Roles[account.Role] {
	return auth.RoleCheck(func(r *http.Request, p *Principal, roles []account.Role) error {
		if slices.Contains(roles, p.Role) {
			return nil
		}
		return auth.ErrForbidden
	})
}
```

A `POST /orders/7/refund` is then answered:

| The request carries | Answer |
|---|---|
| No token, or one that is wrong or has expired | 401 |
| The token of a user who is neither an admin nor a seller | 403 |
| The token of a seller | The handler runs, and `security.From(l.ctx)` gives the logic the caller |

For a whole project, read `example/auth` in the repository: a shop with users who sign in, partners with a key, an operations token and a payment provider's callbacks.

## Turning it on

| Manifest key | Default | Effect |
|---|---|---|
| `security.enforce` | `false` | `true` makes each `@security` a guard on the routes it covers, for every scheme of the design at once. |
| `security.roles` | - | The enum, as `package.Enum`, whose members an `@roles` lists. A design with an `@roles` needs it. |
| `output.security` | `./internal/security` | The directory of the scaffolds: one file per scheme, `principal.go` and `roles.go`, each written once and then yours. |

Without `security.enforce`, `@security` documents a route in `openapi.yaml` and **stops nobody**: every request reaches the handler unless a middleware of yours refuses it. An `@roles` is an error there, so that no list looks like a guard and checks nothing.

The guard is on the routes of the design's services. The health probes, the docs page and what you register yourself with `srv.Handle` are outside it.

## Schemes

Each entry of [`openapi.securitySchemes`](/guide/configuration#openapi-securityschemes) tells the guard where a request carries the credential. The document and the server read the same lines, so they cannot disagree.

| Entry | The guard reads | Your code gets |
|---|---|---|
| `type: http`, `scheme: bearer`, `bearerFormat: JWT` | `Authorization: Bearer <token>` | The claims, once `pkg/auth` has checked the token |
| `type: http`, `scheme: bearer` | `Authorization: Bearer <token>` | The token |
| `type: openIdConnect` | `Authorization: Bearer <token>` | The claims, once `pkg/auth` has checked the token with the keys of the provider |
| `type: oauth2` | `Authorization: Bearer <token>` | The token |
| `type: http`, `scheme: basic` | `Authorization: Basic <user:password>` | The username and the password |
| `type: apiKey` | The header, query parameter or cookie, as `in` says, called `name` | Its value |

`craftgo gen` refuses an `@security` that names a `mutualTLS` scheme or an `http` one other than `bearer` and `basic`: the guard cannot read those.

An `oauth2` or `openIdConnect` scheme describes the provider to a client of the document, and it is the client that signs in there. From the provider of an `openIdConnect` scheme the server reads [the keys of its tokens](#the-tokens-of-another-issuer). It never contacts that of an `oauth2` one; checking the token is up to your verifier.

## The rules

### One `@security`, or several

The names in one `@security` are **all** required. Several `@security` at one place are alternatives, and **any** of them is enough:

```craftgo
@prefix("/orders")
service Orders {
	@security(bearer, opsToken)     // a user's token and the operations token
	delete Purge /{id} {
		request OrderRef
	}

	@security(bearer)               // a user's token, or a partner's key
	@security(partnerKey)
	post Create / {
		request  CreateOrderReq
		response Order
	}
}
```

Alternatives are tried in the order written, and the first that passes lets the request in.

### The service, the `extend` block and the method

An `@security` may stand at each of the three, and a request must pass **every** place that has one. A method adds to what its service asks and never takes away from it:

```craftgo
@prefix("/orders")
@security(bearer)
service Orders {
	get Mine /mine {                // a user's token
		response OrderList
	}

	@security(opsToken)             // a user's token, and the operations token
	delete Purge /{id} {
		request OrderRef
	}
}
```

A scheme two places name is checked once. Two schemes that ride in the same header cannot both be required: under a service with `@security(bearer)`, a method with the `@security` of an `oauth2` scheme would need two `Authorization` headers, and `craftgo gen` refuses it.

It refuses only a method that no request could call. Below, `user` and `staff` are both `http` `bearer` schemes, and a method narrows the service's two ways in to one:

```craftgo
@prefix("/orders")
@security(user)                 // a user's token, or a staff member's
@security(staff)
service Orders {
	get Mine /mine {
		response OrderList
	}

	@security(staff)                // a staff member's token, which passes both places
	get All /all {
		response OrderList
	}
}
```

### `@ignoreSecurity`

`@ignoreSecurity` drops the `@security` and the `@roles` a method inherits. What the method writes itself stands alone, and with nothing of its own the method is public:

```craftgo
@prefix("/orders")
@security(bearer)
service Orders {
	@ignoreSecurity                 // public
	get Track /{id}/track {
		request  OrderRef
		response Order
	}

	@ignoreSecurity                 // the service's line gives way to these two
	@security(bearer)
	@security(partnerKey)
	post Create / {
		request  CreateOrderReq
		response Order
	}
}
```

On an `extend service` block it drops the service's for every method of the block. A method in such a block may write its own, which drops the block's as well.

### `@roles`

`@roles` lists members of the enum `security.roles` names, by their names in the design:

```craftgo
package account

enum Role {
	Admin   = "admin"
	Seller  = "seller"
	Partner = "partner"
}
```

A service, an `extend` block and a method take one `@roles` each. Their names make **one list**, the service's first and each name once, and [your role function](#deciding-on-roles) is asked about it once. So an `@roles` on a method adds to that of its service; it cannot narrow it:

```craftgo
@prefix("/reports")
@security(bearer)
@roles(Admin, Seller)
service Reports {
	get Mine /mine {                // Admin, Seller
		response Report
	}

	@roles(Partner)                 // Admin, Seller, Partner
	get Shared /shared {
		response Report
	}

	@ignoreSecurity                 // Admin alone
	@security(bearer)
	@roles(Admin)
	get Sales /sales {
		response Report
	}
}
```

To let in fewer callers than the service does, drop what the method inherits and state the whole rule again, as `Sales` does. Or let your role function decide: it gets the request.

An `@roles` needs an `@security` on the same method or above it, as there has to be a caller to ask about. That `@security` must also name one: behind a [fixed token](#a-fixed-token) alone, which says nothing of who calls, an `@roles` refuses every request with 403.

### The order of a request

1. What `main.go` puts on the server for every request: telemetry, recovery, CORS, the `srv.Use` middlewares. Then the route's `@timeout` and `@maxBodySize`.
2. Each `@security`: the service's, the `extend` block's, the method's. The first that fails ends the request.
3. The caller goes on the request's context. When several schemes name one, it is the first of them.
4. The roles: your function is asked once, about the names of every `@roles` that applies.
5. The route's `@middlewares`.
6. The handler: binding, validation, your logic.

So a declared middleware can read the caller, and does not run for a request the guard refused. Nor is the input of such a request looked at: it gets a 401 or a 403, never a 400.

Whatever must see a refused request too goes on the server with `srv.Use` in `main.go`: a request id, or a limit per client address that slows down someone guessing keys. A browser's preflight carries no credential, and `srv.SetCORS` answers it ahead of the guard.

## What is generated

```
internal/security/<scheme>_security.go  GEN-ONCE  what checks the credential of a scheme
internal/security/principal.go          GEN-ONCE  Principal, the caller, and From, which reads it
internal/security/roles.go              GEN-ONCE  what an @roles asks, for a design with one
internal/routes/<service>/routes.go     REGEN     auth.Require(...) on each guarded route
svccontext/middlewares.go               REGEN     the Security struct: a field per scheme, and Roles
internal/wiring/wiring.go               REGEN     the check that each of those fields is assigned
```

The guard is one middleware ahead of the route's own, and its arguments read as the design does. In `routes.go`:

```go
srv.Handle("DELETE /orders/{id}", transport.Purge(svcCtx), auth.Require(bearer, opsToken), svcCtx.Audit)
srv.Handle("POST /orders", transport.Create(svcCtx), auth.Require(auth.Any(bearer, partnerKey), roles.Of(account.RoleSeller)), svcCtx.Audit)
srv.Handle("GET /orders/{id}/track", transport.Track(svcCtx), svcCtx.Audit)
```

`svccontext/middlewares.go` declares what the project has to provide, embedded in your `ServiceContext`:

```go
// Security holds, for each scheme an @security names, what checks its credential, and what
// answers an @roles.
type Security struct {
	Bearer     auth.Verifier // http bearer
	OpsToken   auth.Verifier // apiKey in header X-Ops-Token
	PartnerKey auth.Verifier // apiKey in header X-Partner-Key

	// Roles decides whether a caller may call a method whose @roles lists some roles.
	Roles auth.Roles[account.Role]
}
```

A new `main.go` assigns each field from its scaffold:

```go
svc.Security.Bearer = security.NewBearerSecurity(jwt)
svc.Security.OpsToken = security.NewOpsTokenSecurity()
svc.Security.PartnerKey = security.NewPartnerKeySecurity()
svc.Security.Roles = security.NewRoles()
```

Two things keep a half-finished project closed:

- **A scaffold lets no request in until you write it.** A scheme answers 501 `{"message":"not implemented"}` to a credential it is asked about, and the role function 403. Without a credential, or with a JWT that fails its check, the answer is a 401 already.
- **A field left unassigned stops the boot.** `main.go` is written once, so a scheme you add later gets its scaffold from the next `craftgo gen` and its line in `main.go` from you. `wiring.Register` names it:

  ```
  wiring: Orders.Mine has `@security(bearer)`, but svcCtx.Security.Bearer is nil - assign `svc.Security.Bearer = security.NewBearerSecurity(/* args */)` in main.go
  ```

A scheme no route is guarded by any more loses its field, so delete its line in `main.go` and its scaffold.

### The key of the JWT

A design with a scheme of `bearerFormat: JWT` has an `auth:` block in `config/config.yaml`, from which `main.go` builds the one `auth.JWT` that signs and verifies. The scaffolded block has no key, and **the server does not start until you set one**. Its log says why:

```
"msg":"read the JWT key from the auth: block of the config file","error":"auth: none of secret, privateKey, publicKey, jwksUrl and openIdConnectUrl is set"
```

Set `auth.secret` to 32 random bytes or more, such as what `openssl rand -base64 32` prints, or `auth.privateKey` to a PEM key. Keep it out of the repository, as any other secret in `config.yaml`. When an identity provider signs the tokens, set the URL of [its keys](#the-tokens-of-another-issuer) instead. The block has one kind of key at a time. [Configuration](/guide/configuration#auth) lists the keys of the block.

## Writing a verifier

A verifier gets the credential and returns the caller, a `*Principal`, or an error that refuses the request. It runs only when the request carries the credential. `Principal` is yours: give it the fields your logic needs.

Return `auth.ErrInvalid` for a credential that is wrong. Return the error of a lookup that failed as it is: a database that is down is a 500 in the log, not a 401 that sends every user back to the sign-in page. Do not read `r.Body` here, as the handler finds nothing left of it.

### A JWT

`auth.JWTVerifier` checks the signature, the algorithm, the expiry, the issuer and the audience. The function you write turns the claims into the caller, as [above](#at-a-glance).

Signing in is an ordinary method, without an `@security`. Its logic checks the password and signs the token with `svcCtx.JWT`:

```go
func (l *LoginService) Login(req *types.LoginReq) (*types.Tokens, error) {
	user, ok := l.svcCtx.Users.CheckPassword(l.ctx, req.Email, req.Password)
	if !ok {
		return nil, types.NewInvalidCredentialsErr()
	}
	token, expiresAt, err := l.svcCtx.JWT.Sign(auth.Claims{
		Subject: user.ID,
		Extra:   map[string]any{"role": user.Role},
	})
	if err != nil {
		return nil, err
	}
	// Whole seconds, as the token counts them.
	expiresIn := expiresAt.Unix() - time.Now().Unix()
	return &types.Tokens{AccessToken: token, ExpiresIn: int(expiresIn)}, nil
}
```

`Extra` holds the claims of your own; `Sign` fills in the registered ones from the `auth:` block. A token stays good until it expires, whatever happens to its user. Where that is too long, keep `auth.ttl` short, or load the user in the verifier and return `auth.ErrInvalid` for one who is gone.

When another server signs the tokens, the JWT takes [the keys of that server](#the-tokens-of-another-issuer) in place of one of yours.

### The tokens of another issuer

An identity provider signs the tokens it hands out and publishes the keys that verify them. Give the JWT the URL of those keys in place of a key, and it reads them itself:

| Key | The URL of |
|---|---|
| `openIdConnectUrl` | The issuer's OpenID Connect discovery document, `https://.../.well-known/openid-configuration`, which names the issuer and the key set |
| `jwksUrl` | The key set (JWKS) itself, for an issuer without such a document |

Set one of the two. For an issuer that publishes no keys, set `publicKey` to its PEM key, with its `issuer` and `audience`. Each makes a JWT that verifies tokens and signs none. Where the key goes depends on the scheme in the manifest.

**A bearer scheme of `bearerFormat: JWT`** has it in the `auth:` block of `config.yaml`, in place of the secret:

```yaml
auth:
  openIdConnectUrl: https://sso.example.com/.well-known/openid-configuration
  audience: shop-api
```

Take out the `issuer` that the scaffolded block has, or with `jwksUrl` put that of the provider there. It is the name of the project, and every token of the provider is refused while it stands. Nothing else changes, in the design or in the code, except that `svcCtx.JWT.Sign` returns an error: this design has no sign-in method of its own.

**An `openIdConnect` scheme** has a JWT of its own, so a design can take the tokens of a provider beside those it signs with `auth:`, even as alternatives on one route. The manifest says where the document is:

```yaml
# design/craftgo.design.yaml
openapi:
  securitySchemes:
    sso:
      type: openIdConnect
      openIdConnectUrl: https://sso.example.com/.well-known/openid-configuration
```

The scaffolded `config.yaml` has that URL under the name of the scheme, with an `audience` for you to set. The server reads it from there, so each environment can have a provider of its own:

```yaml
# config/config.yaml
security:
  sso:
    openIdConnectUrl: "https://sso.example.com/.well-known/openid-configuration"
    audience: shop-api
```

`main.go` builds the JWT from that block and passes it to the scaffold of the scheme, which is that of any JWT. An existing project adds the block and the lines [by hand](#the-files-written-once):

```go
// internal/security/sso_security.go
func NewSsoSecurity(jwt *auth.JWT) auth.Verifier {
	return auth.JWTVerifier(jwt, func(r *http.Request, c *auth.Claims) (*Principal, error) {
		return &Principal{ID: c.Subject}, nil
	})
}
```

In both, a token passes when these hold, beside its expiry:

- **The issuer.** With `openIdConnectUrl`, the `iss` of a token must be the issuer that the document names. That is `https://sso.example.com` for the URL above; when the document names one of another place, the server does not start until you set `issuer`, and a token must then have that. The boot log has a warning when `issuer` is set and is not the document's. With `jwksUrl`, set `issuer` yourself: without it any `iss` passes.
- **The audience.** Set `audience` to the name the issuer has for your API, and the `aud` of a token must hold it. **Without it the JWT takes every token the issuer signs**, also one meant for another API. The access tokens of some providers carry no `aud`. Leave `audience` empty for those, and check the claim that names the client in the scaffold:

  ```go
  if client, _ := c.Extra["client_id"].(string); client != "shop-web" {
  	return nil, auth.ErrInvalid
  }
  ```

- **The signature.** It is by a key of the set, the one that the token names if it names one, and of an algorithm which that key can do. The keys are public ones: RSA of 2048 bits or more, ECDSA on P-256, P-384 or P-521, and Ed25519. `algorithm` pins one algorithm, and a key that cannot do it is passed over.

The keys are read at boot, and **the server does not start without them**: an issuer that does not answer within 5 seconds, or whose set has no key to use, ends the boot with an error in the log. After that a token has the set read again when it needs to, and nothing runs in the background:

- A token that names a key (`kid`) which the set lacks has the set read again, at most once a minute. The read at boot counts, so in its first minute the server refuses such a token without reading again.
- A set older than an hour is read again at the next token, and a key the issuer has taken out is refused from then on. For an issuer whose tokens carry no `kid`, only this read finds a key it has added.
- When a read fails, the keys stay as they are and the log has a warning, `auth: key set refresh failed`.

Give the final URL, as a redirect is not followed. Use `https` outside a trusted network, since the keys decide who may sign; a document read over `https` must name a key set of `https`.

Some tokens need a function of your own. An OpenID Connect provider may hand out access tokens that are no JWTs: have `NewSsoSecurity` return an `auth.Verifier` that asks the provider, and take the `auth.NewJWT` of the scheme out of `main.go`. An `oauth2` scheme does not say what its tokens are, as `bearerFormat` is a field of `http` schemes alone, so its scaffold gets the token as it is. Where they are JWTs, build an `auth.NewJWT` with a `jwksUrl` in `main.go`, pass it to the scaffold and return an `auth.JWTVerifier` there.

### An API key

Store the hash of a key, `auth.HashKey(key)`, and look the caller up by it. Whoever reads the table then holds no key:

```go
// PartnerKeys finds the partner a key belongs to, by the key's hash.
type PartnerKeys interface {
	Find(ctx context.Context, hash string) (partner string, ok bool, err error)
}

func NewPartnerKeySecurity(keys PartnerKeys) auth.Verifier {
	return func(r *http.Request, key string) (any, error) {
		partner, ok, err := keys.Find(r.Context(), auth.HashKey(key))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, auth.ErrInvalid
		}
		return &Principal{ID: partner, Role: account.RolePartner}, nil
	}
}
```

`main.go` passes what the constructor takes: `security.NewPartnerKeySecurity(partners)`. `HashKey` is for keys made at random. A password needs a slow hash such as bcrypt.

### A fixed token

`auth.StaticKey` accepts one value, compared in constant time, and nothing while that value is empty:

```go
func NewOpsTokenSecurity(token string) auth.Verifier {
	return auth.StaticKey(token)
}
```

It names no caller. Beside another scheme, as in `@security(bearer, opsToken)`, the caller is the one the other scheme names. Alone, `security.From` finds none.

### A username and a password

`auth.StaticBasic` does the same for the one pair that a `basic` scheme often has, such as that of a provider that calls your webhook:

```go
func NewProviderSecurity(username, password string) auth.BasicVerifier {
	return auth.StaticBasic(username, password)
}
```

A verifier of your own for a `basic` scheme gets the two as `username` and `password`.

## Deciding on roles

craftgo does not decide what a list of roles means. It hands the list of the method to the function in `roles.go`, with the request and the caller, and lets the request through when that returns nil. The caller needs **one of** the roles in the version [above](#at-a-glance), which most projects want.

A role above the others, whom no `@roles` has to name:

```go
if p.Role == account.RoleAdmin || slices.Contains(roles, p.Role) {
	return nil
}
return auth.ErrForbidden
```

A role that depends on the request: whoever owns the store in the path `/stores/{storeId}/...` is its `StoreOwner`:

```go
func NewRoles(stores Stores) auth.Roles[account.Role] {
	return auth.RoleCheck(func(r *http.Request, p *Principal, roles []account.Role) error {
		if slices.Contains(roles, p.Role) {
			return nil
		}
		if slices.Contains(roles, account.RoleStoreOwner) {
			owns, err := stores.IsOwner(r.Context(), r.PathValue("storeId"), p.ID)
			if err != nil {
				return err
			}
			if owns {
				return nil
			}
		}
		return auth.ErrForbidden
	})
}
```

A rule that needs the record itself, such as that a seller refunds only an order they placed, belongs in the logic, which loads that record anyway.

## Reading the caller

In the logic, `security.From` reads the caller from the context:

```go
func (l *MineService) Mine() (*types.OrderList, error) {
	p, ok := security.From(l.ctx)
	if !ok {
		return nil, auth.ErrMissing
	}
	orders, err := l.svcCtx.Orders.PlacedBy(l.ctx, p.ID)
	if err != nil {
		return nil, err
	}
	return &types.OrderList{Items: orders}, nil
}
```

`ok` is false on a public route and behind a scheme that names no caller. A declared middleware runs after the guard and reads the caller the same way, from `r.Context()`:

```go
func NewAuditMiddleware() server.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			who := "anonymous"
			if p, ok := security.From(r.Context()); ok {
				who = p.ID
			}
			log.Default().WithContext(r.Context()).Info("audit", log.String("who", who), log.String("route", r.Pattern))
			next.ServeHTTP(w, r)
		})
	}
}
```

To have the caller on each log line of your logic, read it in [`log.SetContextFields`](/guide/runtime#logging). A test of the logic needs no token: `auth.WithPrincipal(ctx, &security.Principal{ID: "u1"})` returns a context with that caller.

## What a refused client gets

| Refused because | Answer |
|---|---|
| The request has no credential: `auth.ErrMissing` | 401 `{"message":"unauthorized"}` |
| The credential is wrong: `auth.ErrInvalid`, or has expired: `auth.ErrExpired` | 401 `{"message":"unauthorized"}` |
| The role function returned `auth.ErrForbidden`, or there is no caller to ask about | 403 `{"message":"forbidden"}` |
| Your function returned an error of the design | Its own status and body |
| Your function returned any other error | 500 `{"message":"internal server error"}`, and the error in the log |

A 401 has a `WWW-Authenticate` header for each scheme that failed and reads `Authorization`: `Bearer`, with `error="invalid_token"` for a token that was refused, or `Basic realm="api", charset="UTF-8"`, on which a browser asks for a password. An API key has none. When several `@security` are alternatives and none passes, the client gets the error of the first credential it sent, and `auth.ErrMissing` when it sent none.

To tell a caller more, declare an error in the design and return it from your verifier or role function:

```go
return types.NewStoreSuspendedErr()
```

Every refusal of the guard goes through one handler, those of `pkg/auth` itself included, such as that of an expired token. `auth.SetHandleFailure` in `main.go` replaces it for the whole process:

```go
auth.SetHandleFailure(func(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, auth.ErrExpired) {
		err = account.NewTokenExpiredErr() // error Unauthorized TokenExpired
	}
	server.WriteError(w, r, err)
})
```

The [OpenAPI document](/guide/openapi#security-schemes) lists the 401 of a guarded operation and the 403 of one with an `@roles`.

## What `craftgo gen` refuses

The editor shows those of the design as you type.

| The error says | Why |
|---|---|
| `@security: scheme "x" is not declared in openapi.securitySchemes` | The guard has to know where the credential rides. Without `security.enforce`, a manifest that declares no scheme at all is let off. |
| `@security: security.enforce cannot check scheme "x"` | A `mutualTLS` scheme, an `http` one other than `bearer` and `basic`, or an `apiKey` without `in` or `name`. |
| `@security: S.M requires both "x" and "y", and a request carries only one credential in header Authorization` | No request could pass, whichever alternatives it takes. Drop one, or put both at one place as alternatives, behind an `@ignoreSecurity` when the service has one of them. |
| `@roles: nothing checks it while @security is not enforced` | An `@roles` works with `security.enforce: true` alone. |
| `@roles: craftgo.design.yaml does not say which enum its names are members of` | `security.roles` is not set. |
| `security.roles names "x.Y", which is no enum of the design` | The package or the enum has another name. The error is on the manifest, in a design without an `@roles` too, and on each `@roles`. |
| `@roles: "X" is not a member of enum account.Role` | A slip, or a wire value: write `Admin` for `Admin = "admin"`. |
| `@roles: no @security applies to method "M" of service "S"` | There is no caller to ask about. An `@ignoreSecurity` on the method may have dropped the `@security`. |
| `duplicate decorator @roles on method S.M` | One place takes one `@roles`. Write every name in it. |
| `@security is not allowed on mcp M`, `@roles is not allowed on ...` | Neither guards an `mcp` block, with or without the switch; see [below](#what-is-not-there). |
| `middleware "Security" takes the ServiceContext field that security.enforce generates` | Rename the middleware. |
| `openapi.securitySchemes: "x" makes the Go name Roles`, `"x" and "y" both make the Go name X` | Each scheme has a field in the `Security` struct, beside `Roles`. Rename the scheme. |
| `security.roles is set without security.enforce: true` | The enum has no use without the switch. |

## In an existing project

### The files written once

`craftgo gen` writes the scaffolds in `internal/security/` and regenerates the rest. `main.go`, `config.go` and `svccontext.go` are yours, so add these to them. The first two, and the JWT of the third, are for a design with a scheme of `bearerFormat: JWT`, and the fourth for one with an `openIdConnect` scheme:

1. In `config/config.go`, a field of `Config`, and in `config.yaml` its block with a key:

   ```go
   Auth auth.JWTConfig `yaml:"auth"`
   ```

   ```yaml
   auth:
     secret: "..."           # 32 bytes or more
     issuer: shop
     ttl: 15m
   ```

2. In `svccontext/svccontext.go`, a field of `ServiceContext`, for the method that signs tokens:

   ```go
   JWT *auth.JWT
   ```

3. In `main.go`, after `svccontext.NewServiceContext` and before `wiring.Register`, the JWT and one line per scheme:

   ```go
   jwt, err := auth.NewJWT(cfg.Auth)
   if err != nil {
   	log.Default().Error("read the JWT key from the auth: block of the config file", log.Err(err))
   	os.Exit(1)
   }
   svc.JWT = jwt

   svc.Security.Bearer = security.NewBearerSecurity(jwt)
   svc.Security.Roles = security.NewRoles()
   ```

4. For each `openIdConnect` scheme, here `sso`, [a JWT of its own](#the-tokens-of-another-issuer). In `config/config.go`, a field of `Config` and its type, with a field per scheme:

   ```go
   Security SecurityConfig `yaml:"security"`
   ```

   ```go
   type SecurityConfig struct {
   	Sso auth.JWTConfig `yaml:"sso"`
   }
   ```

   In `config.yaml`, its block:

   ```yaml
   security:
     sso:
       openIdConnectUrl: "https://sso.example.com/.well-known/openid-configuration"
       audience: shop-api
   ```

   And in `main.go`, beside the lines of the third step:

   ```go
   ssoJWT, err := auth.NewJWT(cfg.Security.Sso)
   if err != nil {
   	log.Default().Error("read the keys of the sso scheme from security.sso of the config file", log.Err(err))
   	os.Exit(1)
   }

   svc.Security.Sso = security.NewSsoSecurity(ssoJWT)
   ```

Then run `go mod tidy`. The boot names each `svc.Security` line you forgot, one at a time.

The `Security` field is in `middlewares.go`, which every `ServiceContext` embeds. A `ServiceContext` with a `Security` field of its own hides it, and the generated routes do not compile until you rename yours.

`principal.go` is written once too. When you set `security.roles` after it was, give `Principal` a field for the role yourself.

### From a middleware to `@security`

An `@security` that only documented a route starts to refuse requests with the switch, so read the design once before you turn it on:

- **A method with an `@security` beside its service's needs both.** Where either is meant, write `@ignoreSecurity` and both lines on the method. The [document](/guide/openapi#security-schemes) showed the two as alternatives until then.
- **A method that opts out with `@ignoreMiddleware` alone is guarded.** Give it `@ignoreSecurity` to keep it public.
- **The guard runs ahead of every `@middlewares`.** A middleware that has to come first, such as one for a request id, moves to `srv.Use`.

Then move what the middleware does:

1. The check of the credential goes into the scheme's verifier, and what the middleware put on the context into `Principal`.
2. A middleware such as `AdminOnly` becomes `@roles(Admin)`. On a method whose service has an `@roles` too, that adds a role where the middleware kept callers out: write `@ignoreSecurity` and [the whole rule](#roles) there.
3. Logic that read the context value calls `security.From(l.ctx)`.
4. Once nothing names the middleware, delete its declaration, its scaffold and its line in `main.go`.

## What is not there

- **An `mcp` block** takes neither decorator. Guard it with a [middleware](/guide/mcp#runtime) on the block. In `main.go`, after the `svc.Security` lines, the same verifier makes one: `svc.SignedIn = auth.Require(auth.Bearer(svc.Security.Bearer))`.
- **gRPC** has no guard either: check the token in an interceptor, with `JWT.Verify`.
- The server is not an OpenID Connect provider. It reads the keys of [another issuer](#the-tokens-of-another-issuer) and publishes none: there is no key set and no discovery document of its own. Another server that checks the tokens it signs has the `publicKey` in its config.
- `mutualTLS` is not read.
- There are no refresh tokens and no sessions: a token is signed, and is good until it expires.

`pkg/auth` works without the switch as well, in a middleware you write; its API is on the [Runtime API](/reference/runtime-api#auth-runtime) page.

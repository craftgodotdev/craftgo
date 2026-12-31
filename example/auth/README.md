# auth

A shop API whose generated server checks who calls and what they may do. The
manifest turns it on, and says where each credential rides:

```yaml
# design/craftgo.design.yaml
security:
  enforce: true
  roles: account.Role
```

What the design shows, and where:

| In the design | A request needs |
|---|---|
| `Account.Login`, no `@security` | nothing; it checks a password and returns a JWT |
| `Account.Me`, `@security(bearer)` on the method | a signed-in user |
| `Orders.Mine`, `@security(bearer)` on the service | the same: a method inherits it |
| `Orders.Refund`, `@roles(Admin, Seller)` | a signed-in user with one of the roles |
| `Orders.Purge`, `@security(opsToken)` under the service's `bearer` | both: an admin's token and `X-Ops-Token` |
| `Orders.Create`, `@ignoreSecurity` and two `@security` lines | either: a seller's token or a partner's `X-Partner-Key` |
| `Orders.Track`, `@ignoreSecurity` alone | nothing |
| `Reports`, `@roles(Admin)` on the service | an admin, for each of its methods |
| `Webhooks.Payment`, `@security(provider)` | the payment provider's basic auth |

No credential, or a bad one, is a 401; a caller the role logic refuses is a 403.

`craftgo gen` writes the guard, and once per project the files your checks go in:

```
internal/routes/                auth.Require(...) on each guarded route      regenerated
internal/wiring/                stops the boot when a check is not assigned  regenerated
svccontext/middlewares.go       svc.Security, one field per scheme           regenerated
docs/openapi.yaml               the security, 401 and 403 of each operation  regenerated
internal/security/principal.go  the caller: what your logic knows of it      written once, yours
internal/security/*_security.go one per scheme: checks its credential        written once, yours
internal/security/roles.go      what an @roles means                         written once, yours
internal/service/, middleware/  the logic, which reads security.From(ctx)    written once, yours
config/, svccontext/, main.go   auth.NewJWT, and each check assigned         written once, yours
```

`internal/store/` is hand-written: two users, a partner and the orders, in memory.
`internal/middleware/audit_middleware.go` runs after the guard, so its log line
names the caller, and a request the guard refuses has none.

## Try it

```sh
go run .
```

The secrets in `config/config.yaml` are example values; replace every one before
you deploy. A `secret` under 32 bytes stops the boot.

| Caller | Credential |
|---|---|
| admin | `ada@shop.test` / `admin-password` |
| seller | `sam@shop.test` / `seller-password` |
| partner | `X-Partner-Key: acme-key-1f6b0c52` |
| operations | `X-Ops-Token: example-ops-token` |
| payment provider | `provider` / `example-provider-password` |

Sign in, and keep the token:

```sh
login() { curl -s localhost:8080/api/account/login -H 'Content-Type: application/json' \
  -d "{\"email\":\"$1\",\"password\":\"$2\"}" | sed 's/.*"accessToken":"\([^"]*\)".*/\1/'; }
SELLER=$(login sam@shop.test seller-password)
ADMIN=$(login ada@shop.test admin-password)
```

Call a guarded route:

```sh
curl localhost:8080/api/account/me -H "Authorization: Bearer $SELLER"
# {"id":"sam","email":"sam@shop.test","role":"seller"}
```

Without a token, 401:

```sh
curl -i localhost:8080/api/account/me
# HTTP/1.1 401 Unauthorized
# Www-Authenticate: Bearer
# {"message":"unauthorized"}
```

With one whose role is not on the list, 403:

```sh
curl -i localhost:8080/api/reports/sales -H "Authorization: Bearer $SELLER"
# HTTP/1.1 403 Forbidden
# {"message":"forbidden"}
```

Place an order as the seller, then as the partner:

```sh
curl localhost:8080/api/orders -H "Authorization: Bearer $SELLER" \
  -H 'Content-Type: application/json' -d '{"sku":"mug","quantity":2}'
# {"id":"1","sku":"mug","quantity":2,"status":"placed","placedBy":"sam"}
curl localhost:8080/api/orders -H 'X-Partner-Key: acme-key-1f6b0c52' \
  -H 'Content-Type: application/json' -d '{"sku":"mug","quantity":3}'
# {"id":"2","sku":"mug","quantity":3,"status":"placed","placedBy":"partner:acme"}
```

The payment provider reports order 1 paid, and anyone may track it:

```sh
curl localhost:8080/api/webhooks/payment -u provider:example-provider-password \
  -H 'Content-Type: application/json' -d '{"orderId":"1","paid":true}'
# {"ok":true}
curl localhost:8080/api/orders/1/track
# {"id":"1","status":"paid"}
```

Deleting an order takes the admin's token and the operations token, both:

```sh
curl -i -X DELETE localhost:8080/api/orders/1 -H "Authorization: Bearer $ADMIN"
# HTTP/1.1 401 Unauthorized
curl -i -X DELETE localhost:8080/api/orders/1 -H "Authorization: Bearer $ADMIN" \
  -H 'X-Ops-Token: example-ops-token'
# HTTP/1.1 204 No Content
```

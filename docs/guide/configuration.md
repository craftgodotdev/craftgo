# Configuration

A craftgo project has two configuration files. They live in different places and serve different stages. [Architecture](/guide/architecture) shows what each stage produces.

## At a glance

| File                               | Read by      | When        | Controls                                                |
| ---------------------------------- | ------------ | ----------- | ------------------------------------------------------- |
| `<design>/craftgo.design.yaml`     | `craftgo` CLI | At gen time | Where generated files land + OpenAPI metadata           |
| `<project>/config/config.yaml`     | `main.go`    | At boot     | Server addr, OTel, metrics, your own custom fields      |

The first is read once when you run `craftgo gen`. The second is read every time the binary starts. Both are gen-once - craftgo writes them when missing and never overwrites your edits.

## Codegen config (`craftgo.design.yaml`)

Lives **inside** the design folder. The directory containing this file is the **design root**; its parent is the **project root** (its `go.mod` may sit there or in a parent directory).

```
myproject/
├── design/                          design root
│   ├── craftgo.design.yaml          ← this file
│   └── users/service.craftgo
├── go.mod
└── internal/                        generated, sits at project root
```

`craftgo init` writes a commented starter file. An empty manifest works too: every `output:` key takes its default, the document's title is the design's first package name (alphabetically), its version is `0.1.0`, and there is no basePath. The keys, with the `output:` defaults and example `openapi:` values:

```yaml
output:
  kind:       application
  types:      ./internal/types
  transport:  ./internal/transport
  routes:     ./internal/routes
  service:    ./internal/service
  middleware: ./internal/middleware
  security:   ./internal/security    # written with security.enforce
  wiring:     ./internal/wiring
  svccontext: ./svccontext/svccontext.go
  openapi:    ./docs/openapi.yaml
  config:     ./config
  main:       ./main.go
  # pb:       ./internal/pb        # only meaningful when the design holds a .proto
  # grpc:     ./internal/grpc

events: # only meaningful when the design declares events
  targets:
    - lang: go
      out: ./internal/events

proto: # only meaningful when the design holds .proto files
  includes: []
  plugins:
    go: ""
    goGrpc: ""

openapi:
  title:    My API
  version:  1.0.0
  basePath: /api
  securitySchemes:
    bearer:
      type: http
      scheme: bearer
      bearerFormat: JWT

security:
  enforce: true
  roles:   account.Role
```

A key the manifest does not declare - a misspelling, say - is ignored, and `craftgo gen` names it in a warning on stderr (`craftgo: warning: output.typs is not a manifest key and is ignored`); the editor shows the same warning on `craftgo.design.yaml`. A removed key - `design`, `output.services`, `output.consumeMiddleware`, `events.asyncapi` or `events.targets[].layout` - is an error that names what replaced it. The manifest is the file's first YAML document: a second one, after a `---` line, is ignored with a warning.

### `output.*` paths

All paths are relative to the **project root** (the parent of the design folder, or `-c`), and must stay inside it. Override any of them to relocate the corresponding artifact. A backslash reads as a slash on every OS, so a manifest written on Windows (`.\internal\types`) generates the same project anywhere.

| Key          | Default                              | Kind                | Holds                                                     |
| ------------ | ------------------------------------ | ------------------- | --------------------------------------------------------- |
| `kind`       | `application`                        | mode                | `application` (default) or `contracts` - see below |
| `types`      | `./internal/types`                   | directory           | One subfolder per design package; `types.go`, `validate.go`, `enums.go`, `errors.go` |
| `transport`  | `./internal/transport`               | directory           | One subfolder per service; `<method>.go` per method |
| `routes`     | `./internal/routes`                  | directory           | Per-service `routes.go` plus an umbrella `routes.go` |
| `service`    | `./internal/service`                 | directory           | One subfolder per service; `<method>.go` per method (gen-once) |
| `middleware` | `./internal/middleware`              | directory           | One file per declared `middleware Name` (gen-once) |
| `security`   | `./internal/security`                | directory           | With [`security.enforce`](#security-block): one file per scheme that guards a route, `principal.go` and `roles.go` (gen-once) |
| `wiring`     | `./internal/wiring`                  | directory           | The generated `wiring.Register` package `main.go` calls; `grpc.go` with `RegisterGRPC` lands beside it while a proto declares a service |
| `pb`         | `./internal/pb`                      | directory           | Where `protoc-gen-go` + `protoc-gen-go-grpc` write the pb code of every `.proto` under the design folder, mirroring the proto's directory. `"-"` runs no plugin (your own buf/protoc pipeline; every proto then needs `option go_package`) |
| `grpc`       | `./internal/grpc`                    | directory           | One subfolder per proto service: `server.go` plus `<rpc>.go` per RPC, delegating to the logic under `service` |
| `svccontext` | `./svccontext/svccontext.go`         | **file path**       | Single Go file with the dependency container (gen-once); `middlewares.go` lands beside it |
| `openapi`    | `./docs/openapi.yaml`                | **file path**       | The generated OpenAPI 3.1 spec. It describes the `.craftgo` design, so a project whose design holds only `.proto` files writes none |
| `config`     | `./config`                           | directory           | `config.go`, `config.yaml`, `example.config.yaml` (all gen-once) |
| `main`       | `./main.go`                          | **file path**       | The project entry point (gen-once), written when the design declares an HTTP route, a member of an `mcp` block or a proto service |

The three "file path" entries point at exact files. The other path keys are directories where craftgo writes one subfolder per package or service. `kind` is not a path at all - it says how much of the design this project generates.

### `events.*`

Configures the event output. `targets` lists the languages the event artefacts
are generated for - Go is a row in the list: a manifest that writes `targets`
names every target it wants, and one that omits the block gets the Go target
below.

| Key                | Default                   | Holds                                                       |
| ------------------ | ------------------------- | ----------------------------------------------------------- |
| `targets[].lang`   | -                         | `go` - the only language target                              |
| `targets[].out`    | -                         | Destination directory, relative to the project root; no `output.*` key may resolve to it |

```yaml
events:
  targets:
    - lang: go
      out: ./internal/events
```

Omit the block entirely and a design that declares events gets one Go target at
`./internal/events` - `./gen/events` under `output.kind: contracts`, whose
output is imported from other modules; a design that declares none generates
nothing either way. `targets: []` names no target, so nothing is generated. Set
a target's `out` to `"-"` to skip it.

Turning the Go target off, or moving it, sweeps the event library it left in a
default directory, `./internal/events` or `./gen/events`: each
`<package>/events.go` there carrying the generated header and importing this
design's `output.types`, so another design's library stays. A library left in a
directory of your own choosing is not tracked - delete it by hand.

Transport and codec are deliberately absent: they are runtime wiring chosen in
`main.go`, not design-time facts. See [Events](/guide/events).

### `proto.*`

Read only when the design folder holds `.proto` files - see [gRPC](/guide/grpc).

| Key                | Default | Meaning                                                                                          |
| ------------------ | ------- | ------------------------------------------------------------------------------------------------ |
| `includes`         | `[]`    | Extra import roots for protos the design imports but does not own, relative to the project root or absolute. craftgo only reads them, so they may lie outside the project - `../shared-protos` beside it, say. Each file found there must carry `option go_package`. The design folder is always the first import root. |
| `plugins.go`       | `""`    | The `protoc-gen-go` command. Empty runs `go tool protoc-gen-go`, pinned by the `tool` directive in `go.mod`. A bare name is looked up on `PATH`, a path is run as given. |
| `plugins.goGrpc`   | `""`    | The `protoc-gen-go-grpc` command, same rules.                                                     |

### File and directory naming (`output.fileCase`)

The names craftgo derives from your DSL identifiers - the per-method `<method>.go`
handler and service files, the per-service directory, and each middleware file
and security scheme's, as `bearer_security.go` - follow the case set by
`output.fileCase`:

| `fileCase`        | method / RPC file | service directory | middleware file      |
| ----------------- | ----------------- | ----------------- | -------------------- |
| `snake` (default) | `create_user.go`  | `user_service/`   | `auth_middleware.go` |
| `kebab`           | `create-user.go`  | `user-service/`   | `auth-middleware.go` |
| `camel`           | `createUser.go`   | `userService/`    | `authMiddleware.go`  |

```yaml
output:
  fileCase: snake   # snake (default) | kebab | camel
```

It affects **on-disk names only**. URL routes are unaffected (they come from
`@prefix` and the method path), Go package names and identifiers are unchanged,
and the `types/<package>/` layout - named after the DSL package - is untouched.
A `@group` directory keeps the exact group string you wrote. Changing it in a
project that has generated before scaffolds the gen-once stubs anew under the
new names; gen names each `output.service` directory still holding the old
ones, with the service it belongs to, and each middleware and security scheme
scaffold left under its old name, for you to move your code from.

### Customizing paths

A common use is to put generated artifacts at the project root instead of under `internal/`:

```yaml
output:
  types:     ./types
  transport: ./transport
  routes:    ./routes
  service:   ./service
```

Or split off the spec to a separate `api/` folder:

```yaml
output:
  openapi: ./api/openapi.yaml
```

Or skip an artifact with `"-"`. `output.main`, `output.openapi` and `output.pb` accept it, and so does an event target's `out`; any other key set to it is an error. Quote it, because a bare `-` is YAML's list marker:

```yaml
output:
  main: "-"          # do not generate main.go
```

When `main: "-"` is set, craftgo also skips `config/` and the `svccontext.go` scaffold, since those exist to support `main.go` - the container type is then yours to write, and `svccontext/middlewares.go` and the middleware and security scaffolds are still generated against it. Useful for projects that import the generated types as a library and run their own server.

### Module path is auto-resolved

The `craftgo.design.yaml` does **not** carry a Go module / package field. craftgo reads `module <path>` from the nearest `go.mod` at or above the project root at gen time, adds the project root's path below that file, and uses the result for every Go import in generated files.

If `go.mod` is missing, `craftgo gen` fails with a clear error. Run `go mod init <module>` first.

### A contract library or a whole application (`output.kind`)

`application` - the default - generates both halves of the design: the contract half (payload types, the event library, the documents) and the application around it (transport handlers, routes, service stubs, middleware, security, wiring, config, `svccontext` and `main.go`).

`contracts` generates only the half **other projects import** - the payload types, the event library, the pb code of any proto, and the documents - and stops there. Nothing under `output.transport`, `output.routes`, `output.service`, `output.middleware`, `output.security`, `output.wiring`, `output.grpc`, `output.config`, `output.svccontext` or `output.main` is written.

Its two defaults move out of `internal/`, because Go forbids importing that path across modules and being imported is the whole point of the project:

| Key                     | `application`        | `contracts`     |
| ----------------------- | -------------------- | --------------- |
| `output.types`          | `./internal/types`   | `./gen/types`   |
| `output.pb`             | `./internal/pb`      | `./gen/pb`      |
| `events.targets[].out`  | `./internal/events`  | `./gen/events`  |

```yaml
# contracts/design/craftgo.design.yaml
output:
  kind:  contracts
  types: ./gen/types

events:
  targets:
    - lang: go
      out: ./gen/events
```

Each deployable around it holds its own design folder and its own manifest, generates its own application half, and imports the contracts project for the payload types and the event descriptors - see [Events layout](/guide/project-structure#events-layout) for the shape on disk. A deployable that serves no HTTP wants no OpenAPI document of its own - turn it off with `output.openapi: "-"`.

Switching an existing project to `kind: contracts` leaves whatever it generated as an application exactly where it was. A contracts project names no `output.transport`, `output.routes`, `output.service`, `output.wiring` or `output.middleware`, so the sweep walks none of those directories. craftgo reports it - naming the application paths that still hold generated files - but deletes nothing: the directory may hold something else of yours. The old `./internal/types`, left behind when `output.types` moves to `./gen/types`, is neither swept nor named.

### Stale output is pruned

Every file craftgo REGENERATES opens with a generated header - `// Code generated by craftgo. DO NOT EDIT.` in Go, `# Generated by craftgo. DO NOT EDIT.` in the YAML documents. That header is the whole record: at the end of a run, craftgo walks the output directories the manifest names and **deletes every file carrying it that this run did not write**, then removes the directories that leaves empty. Nothing is stored on the side and nothing extra is committed.

It covers every output the run regenerates, not just the event contracts: the transport handlers, the routes, `wiring.go`, `svccontext/middlewares.go`, the event library, the `output.types` folder of a DSL package that is gone, the OpenAPI document, the gRPC server packages and, under `output.pb`, the pb code of a design proto that is gone. Rename a service and its old files go with its name; delete an `event` and its descriptor goes with it. Nothing else could know: the current design does not name them.

The OpenAPI document, `wiring.go` and `grpc.go`, and `middlewares.go` are swept as those files alone, never another file beside or below them: a frozen copy of the document or a docs site under `docs/` stays, even in a directory a Go output shares, while a document the run no longer writes, for a design left with no DSL package, goes.

The sweep follows a link to a directory as long as it stays inside the project root - an output directory may be one - and never one that leads out of it. A file the run wrote is never taken for a stale one under another spelling: on a file system that folds case, as macOS and Windows do by default, a `@group` renamed in case only keeps its old spelling on disk, and the files the run wrote there stay.

Under `output.pb` a plugin's header is not enough, since your own protoc output may sit there too: the sweep takes a file only where the plugins write the code of the proto its header names as the source, and only when no `proto.includes` root holds that proto. In a directory a design proto writes into, that is all. In one no design proto writes into any more - its protos moved or deleted - the header must also name craftgo as the compiler, `protoc v0.0.0-craftgo`, which is what craftgo has the plugins print: protoc's and buf's output there stays. A design with no proto sweeps nothing there, so the pb code of a project's last proto stays until you delete it.

Three rules follow, and all three are load-bearing:

- **An output directory belongs to exactly one design.** Point a second design's manifest at a directory the first one writes into and the first run to finish deletes the other's output. Give each design its own `output.*` paths - or, when several deployables share contracts, generate those from one contracts project and import them (see [`output.kind`](#a-contract-library-or-a-whole-application-output-kind)). Two manifests generating the *same* design into one directory stay fine: they write the same files, so neither sweep finds anything to delete.
- **Gen-once territory is never walked.** `output.service`, `output.middleware`, `output.security`, `output.config` and `main.go` are written only when missing, so the sweep never enters those directories and your own code in them is never a question it has to answer. The project root is never swept either, whatever else the repository keeps there.
- **The header is the only thing the sweep reads.** Strip it from a generated file and the sweep stops seeing that file, so it survives a design that does not produce it - but it is not protected: if the design still names that path, the next run rewrites the file, header and all.


### `openapi.*` block

Metadata that flows into the generated `openapi.yaml`.

| Key                | Type          | Effect                                                |
| ------------------ | ------------- | ----------------------------------------------------- |
| `title`            | string        | OpenAPI document title; the design's first package name when unset |
| `version`          | string        | OpenAPI document version, and the version an [`mcp` block](/guide/mcp) tells its clients; `0.1.0` when unset |
| `description`      | string        | OpenAPI document description (`info.description`)     |
| `basePath`         | string        | Path prefix prepended to every operation path; no part of an [`mcp` block's route](/guide/mcp#declaring-tools) |
| `securitySchemes`  | map           | Named OpenAPI security schemes (see below)            |

`version` and `description` can also be set by a file-level `@version("...")` or `@doc("...")` - the decorator wins when present. `title` is manifest-only.

`basePath` rides into the `servers[0].url` field of the generated spec, spelled as the routes take it: `api`, `/api/` and `//api` are all `/api`. A `{name}` segment of it is a server variable, not an operation's path parameter, described by the request field bound to it: its doc, an enum's values, and a default - the field's `@example`, else the enum's first value, else `0` or `false` for a number or a bool, else the variable's name. The document's server describes a variable so only when every operation does, and leaves it bare when a raw operation binds it to no field; an operation describing it otherwise gets a server of its own. A constraint such as `@minLength` has no place in a server variable. The document is regenerated on every run, so multiple servers or richer descriptions belong in a step of your build that post-processes it.

### `openapi.securitySchemes`

Each entry is a named scheme referenced from the DSL with `@security(<name>)`. Schemes:

```yaml
openapi:
  securitySchemes:
    bearer:                    # @security(bearer)
      type: http
      scheme: bearer
      bearerFormat: JWT

    apiKeyHeader:              # @security(apiKeyHeader)
      type: apiKey
      in: header
      name: X-API-Key

    oauth2:                    # @security(oauth2)
      type: oauth2
      flows:
        authorizationCode:
          authorizationUrl: https://auth.example.com/authorize
          tokenUrl: https://auth.example.com/token
          scopes:
            read: Read access
            write: Write access

    openIdConnect:
      type: openIdConnect
      openIdConnectUrl: https://issuer.example.com/.well-known/openid-configuration
```

Supported `type` values: `http`, `apiKey`, `oauth2`, `openIdConnect`, `mutualTLS`. Each type requires its own fields, and a `craftgo gen` run that writes the OpenAPI document stops on a missing one, or on a `type` or `in` outside these values, naming the scheme and the field. Only a scheme an `@security` names reaches the document, so only such a scheme is checked:

- `http`: `scheme` (e.g. `bearer`, `basic`), optional `bearerFormat`
- `apiKey`: `in` (`header` / `query` / `cookie`), `name`
- `oauth2`: `flows`, at least one of `implicit` (needs `authorizationUrl`), `password` and `clientCredentials` (each needs `tokenUrl`), and `authorizationCode` (needs both); each flow takes an optional `refreshUrl` and `scopes`, a map of scope name to description. A missing flow or URL is named with the flow
- `openIdConnect`: `openIdConnectUrl`
- `mutualTLS`: no other field

When `openapi.securitySchemes` declares any scheme, the semantic analyzer checks every `@security(<name>)` against it, and an unknown name fails at gen time, not at deploy. With no scheme declared, any name passes and is documented as an HTTP bearer (JWT) scheme.

With [`security.enforce: true`](#security-block) the server reads the same entries to find the credential, so every scheme an `@security` names must be declared, and of a type it can check: `http` with `bearer` or `basic`, `apiKey`, `oauth2` or `openIdConnect`. See [Security](/guide/security#schemes) for what each becomes.

### `security.*` block

Whether the generated server checks the `@security` and `@roles` of the design. See [Security](/guide/security).

| Key       | Type   | Effect                                                         |
| --------- | ------ | -------------------------------------------------------------- |
| `enforce` | bool   | `true` checks each `@security` and `@roles` before the handler runs. `false`, the default: `@security` only documents, and `@roles` is an error. |
| `roles`   | string | The enum whose members an `@roles` lists, as `package.Enum`, such as `account.Role`. The design must declare it. Needs `enforce: true`. |

## Runtime config (`config/config.yaml`)

Generated by `craftgo gen` on first run alongside `config.go`. Read by `main.go` via `config.Load()`. Default content:

The blocks a project gets follow its design: `server:` and `docs:` are absent from a project whose design declares gRPC services and no HTTP route, and `grpc:` is present only when a proto declares a service. [`security.enforce`](#security-block) adds `auth:` when it guards a route with a scheme of `bearerFormat: JWT`, and `security:` when it guards one with an `openIdConnect` scheme.

```yaml
server:                # absent when the design's only services are gRPC ones
  addr: ":8080"
  readTimeout: 30s
  handlerTimeout: 0s
  maxBodySize: 10485760
  strictJSON: true
  compression:
    enabled: false
    minSize: 0
    level: 0

grpc:                  # present when a proto declares a service
  addr: ":9000"
  handlerTimeout: 0s
  reflection: true

auth:                  # present when an enforced scheme is of bearerFormat: JWT
  secret: ""           # set one, or the server does not start
  issuer: my-app
  audience: ""
  ttl: 15m

security:              # present when an enforced scheme is of type openIdConnect
  sso:                 # one block per scheme, by its name
    openIdConnectUrl: "https://sso.example.com/.well-known/openid-configuration"
    audience: ""

logging:
  level: info

serviceName: my-app

otel:
  enabled: true
  exporter: none
  endpoint: ""

metrics:
  enabled: true
  exporter: prometheus
  endpoint: ""
  adminAddr: ":9090"
  path: /metrics

docs:                  # absent when the design's only services are gRPC ones
  enabled: true
  ui: redoc
  path: /docs
  specPath: /openapi.yaml
```

A key left out of `config.yaml` takes a default. `config.go`'s `defaults` sets `server.readTimeout` (`30s`) and `server.maxBodySize` (10 MiB) before the file is read, so a value in the file wins, a zero included; its `applyDefaults` fills `server.addr` (`":8080"`), `grpc.addr` (`":9000"`) and `serviceName` (the last segment of the project's import path). Every other key falls to the runtime: the switches (`otel.enabled`, `metrics.enabled`, `docs.enabled`, `strictJSON`, `compression.enabled`, `grpc.reflection`) are off; an empty `otel.exporter` keeps spans in process; an empty `metrics.exporter` serves the Prometheus scrape, with no listener unless `adminAddr` is set; the scrape path is `/metrics`; the docs use `redoc` at `/docs` and `/openapi.yaml`; logging is `info`.

`config.Load` skips a key `Config` has no field for, logging a warning with yaml's `line N: field K not found in type T`, so a misspelt key leaves its setting at the default and says so. A value the runtime cannot use stops `main.go` at boot with an error naming it: an enabled signal's `otel.exporter` or `metrics.exporter` other than those below, a `metrics.path` that does not start with `/`, a `server.compression.level` outside -2 to 9, an `auth` block or one of `security` without a key, with a weak one or with a URL whose keys it cannot read, and a `docs.path` or `docs.specPath` that does not start with `/` or that the other, a health probe or a design route already serves.

### `server`

Absent only from a project whose design declares gRPC services and no HTTP route.

| Key                          | Type      | Effect                                                                  |
| ---------------------------- | --------- | ----------------------------------------------------------------------- |
| `addr`                       | string    | Listen address. `":8080"`, `"127.0.0.1:8080"`, etc.                     |
| `readTimeout`                | duration  | Deadline for reading a whole request, its body included; a client sending slower is cut off. `30s` when left out; `0s` = none. |
| `handlerTimeout`             | duration  | Global per-handler deadline. `0s` = no global cap; the `@timeout` of a method or of a member of an `mcp` block overrides. |
| `maxBodySize`                | int       | Global request body cap in bytes; per-method `@maxBodySize` overrides. 10 MiB (`10485760`) when left out; `0` = no cap. |
| `strictJSON`                 | bool      | Reject a JSON body with an unknown field (400 `{"message":"<field>: unknown field"}`) or data after the JSON value (400 `{"message":"body: unexpected data after the JSON value"}`). `false` ignores both, as `encoding/json` does; a tool's call is held to the names of its arguments either way. |
| `cookies.path`               | string    | `Path` of the cookies a response's or an error's `@cookie` fields set. `/` when left out; `""` lets the browser scope a cookie to the request's directory. |
| `cookies.domain`             | string    | `Domain` of those cookies, sharing them with its subdomains; `""`, the default, keeps them to the host. |
| `cookies.httpOnly`           | bool      | `HttpOnly`: scripts cannot read the cookies. `true` when left out. |
| `cookies.secure`             | bool      | `Secure`: the cookies go over HTTPS only (browsers count `http://localhost` as secure). `true` when left out. |
| `cookies.sameSite`           | string    | `lax` (when left out), `strict` or `none`, which needs `secure`; `""` sends no `SameSite`. Another value stops the server at boot. |
| `compression.enabled`        | bool      | Toggle gzip / deflate response compression.                             |
| `compression.minSize`        | int       | Skip compression when body is smaller. `0` falls back to 1024.          |
| `compression.level`          | int       | Compression level (1-9). `0` falls back to default. A level outside -2 to 9 stops the server at boot. |

Compression is off by default. Turn it on only when not behind a compressing reverse proxy (Nginx, Envoy, CloudFront).

### `grpc`

Present when a proto declares a service; see [gRPC](/guide/grpc).

| Key              | Type     | Meaning                                                                 |
| ---------------- | -------- | ----------------------------------------------------------------------- |
| `addr`           | string   | Listen address of the gRPC server. `":9000"`, `"127.0.0.1:9000"`, etc.   |
| `handlerTimeout` | duration | Default deadline for unary RPCs, carried on the handler context; a shorter client deadline still wins. Streams are not bounded. `0s` = no default. |
| `reflection`     | bool     | Serve `grpc.reflection` so `grpcurl` / `grpcui` work without the `.proto` files. Leave it off on a public listener. |

### `auth`

Present when [`security.enforce`](#security-block) guards a route with a scheme of `bearerFormat: JWT`. `main.go` builds the `auth.JWT` that signs and verifies tokens from it, and **a new project does not start until it has a key**: `auth: none of secret, privateKey, publicKey, jwksUrl and openIdConnectUrl is set`. It has one kind of key: a secret, PEM keys, or the URL of another issuer's keys.

| Key          | Type     | Effect                                                              |
| ------------ | -------- | ------------------------------------------------------------------- |
| `secret`     | string   | Signs and verifies with HS256; 32 bytes or more, 48 for `HS384` and 64 for `HS512`. |
| `privateKey` | string   | PEM key that signs: RSA of 2048 bits or more, ECDSA or Ed25519.     |
| `publicKey`  | string   | PEM key that verifies. Empty: the public half of `privateKey`. Alone: tokens are verified and never signed. |
| `jwksUrl`    | string   | The key set (JWKS) of another issuer, whose tokens are verified; none is signed. |
| `openIdConnectUrl` | string | The same through the issuer's OpenID Connect discovery document, `https://.../.well-known/openid-configuration`, which names the key set and the issuer. |
| `algorithm`  | string   | The only algorithm a token may have. Empty: `HS256` for a secret, `RS256`, `ES256` / `ES384` / `ES512` by its curve, or `EdDSA` for a PEM key. With the URL of another issuer's keys, any that the key of the token can do. |
| `issuer`     | string   | Written into every token and required of every token; empty does neither. With `openIdConnectUrl`, empty requires the issuer the document names. |
| `audience`   | string   | The same, for whom a token is meant.                                |
| `ttl`        | duration | Life of a token whose logic sets no expiry. `15m` when left out.    |
| `leeway`     | duration | Clock difference allowed between the signer and the verifier.       |

A key that is too short, or that the algorithm cannot use, stops the server at boot. So does an issuer that does not answer, or that has no key to use. See [Security](/guide/security#a-jwt), and [The tokens of another issuer](/guide/security#the-tokens-of-another-issuer) for the two URLs.

### `security`

Present when [`security.enforce`](#security-block) guards a route with an `openIdConnect` scheme, with one block per such scheme, by its name. `main.go` builds an `auth.JWT` from each, which verifies the tokens of that provider. A block takes the keys of [`auth`](#auth), of which these matter here:

| Key                | Type     | Effect                                                        |
| ------------------ | -------- | ------------------------------------------------------------- |
| `openIdConnectUrl` | string   | The provider's discovery document. The run that writes the file copies it from the manifest; the server reads the one here. |
| `jwksUrl`          | string   | The provider's key set itself, in place of `openIdConnectUrl`. |
| `audience`         | string   | Required of every token. Empty: every token the provider signs is taken, also one meant for another API. |
| `issuer`           | string   | Required of every token. Empty: the issuer the document names, or none with `jwksUrl`. |
| `algorithm`        | string   | The only algorithm a token may have. Empty: any that the key of the token can do. |
| `leeway`           | duration | Clock difference allowed between the provider and this server. |

This block is not the [`security` of the manifest](#security-block), which turns the check on.

### `logging`

| Key     | Effect                                                                              |
| ------- | ----------------------------------------------------------------------------------- |
| `level` | Minimum log level: `debug` / `info` / `warn` / `error`. Default `info`; unrecognised values keep `info`. Feeds `log.SetLevel` in `main.go`, retuning the server and the generated logic layer together. |

### `otel`

| Key           | Effect                                                                 |
| ------------- | ---------------------------------------------------------------------- |
| `enabled`     | Toggle span emission. The HTTP wrapper emits both signals, so this does not stop metrics. |
| `serviceName` | Overrides the top-level `serviceName` for spans.                       |
| `exporter`    | `none` / `stdout` / `otlp_grpc` / `otlp_http`; another value stops the server at boot. |
| `endpoint`    | OTLP collector address. Ignored for `none` / `stdout`.                 |

Setting `enabled: true` with `exporter: none` produces in-process spans whose IDs flow into log lines but are not exported.

### `metrics`

| Key          | Effect                                                                 |
| ------------ | ---------------------------------------------------------------------- |
| `enabled`    | Toggle the meter provider; with the Prometheus exporter and an `adminAddr` it also starts the scrape listener. |
| `exporter`   | `prometheus` / `otlp_grpc` / `otlp_http` / `none`; another value stops the server at boot. |
| `endpoint`   | OTLP collector address (ignored for prometheus / none).                |
| `serviceName`| Overrides the top-level `serviceName` for metrics.                      |
| `adminAddr`  | Listen address of the Prometheus scrape (prometheus only). Empty starts no listener: mount `Telemetry.ScrapeHandler()` on a server of your own. The generated `config.yaml` sets `":9090"`. |
| `path`       | URL path for the scrape (default `/metrics`); one that does not start with `/` stops the server at boot. |

For `otlp_grpc`, `endpoint` may be a bare `host:port` (plaintext) or a full URL
whose scheme selects transport security - `http://…` (plaintext) or `https://…`
(TLS). `otlp_http` takes the URL form only: under a URL with no path, or `/`, it
sends to `/v1/traces` and `/v1/metrics`, and any other path is used as it is.
An empty `endpoint` leaves the collector to the OpenTelemetry exporter:
`OTEL_EXPORTER_OTLP_ENDPOINT` (or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` /
`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`), else its default, `localhost:4317` for
`otlp_grpc` and `localhost:4318` for `otlp_http`, over TLS. `telemetry.Init`
refuses any other `endpoint` at startup. `exporter: none` installs a silent
meter (no scrape, no push).

### Telemetry identity

The top-level `serviceName` is the `service.name` both signals report under -
what a backend keys on to tell one service's telemetry from another's. Each
block can override it, but only do that to report under a different name on
purpose. The generated `config.go` fills a blank `serviceName` with the last
segment of the project's import path - the one before it when that is a
major-version suffix, so `example.com/billing/v2` reports as `billing` - so a
generated project always reports a name; a `telemetry.Config` built without it, and with none of the three set,
falls back to the SDK's `unknown_service:<binary>`: survivable for a Prometheus
scrape, where the target labels already identify the process, but under OTLP
push every service in the fleet arrives at the collector under that one name.

The two `enabled` switches are independent. One `otelhttp` wrapper emits both
signals, so `otel.enabled: false` stops the spans while `http.server.*` keeps
flowing as long as `metrics.enabled` is true.

### `docs`

Absent only from a project whose design declares gRPC services and no HTTP route. The docs page is served on the HTTP listener, by a `main.go` that embeds the document: one written when the design has HTTP routes and the document sits in or below `main.go`'s directory.

| Key        | Effect                                                                 |
| ---------- | ---------------------------------------------------------------------- |
| `enabled`  | Serve the OpenAPI document + a rendered docs page (off unless set; the generated `config.yaml` sets `true`). |
| `ui`       | `redoc` / `swagger` / `scalar` - the renderer (assets load from a CDN at a pinned version, checked against their integrity hashes). |
| `path`     | HTML docs page route (default `/docs`).                                |
| `specPath` | Raw OpenAPI document route (default `/openapi.yaml`).                   |

A docs path that does not start with `/`, or that the other, a health probe or a design route already serves, stops the server at boot.

The admin listener runs separately from the public API listener.

### Adding custom fields

Edit `config/config.go` (gen-once - your edits stick):

```go
type Config struct {
	Server           ServerConfig `yaml:"server"`
	Logging          LogConfig    `yaml:"logging"`
	telemetry.Config `yaml:",inline"`
	Docs             DocsConfig `yaml:"docs"`

	DB struct {
		DSN string `yaml:"dsn"`
	} `yaml:"db"`
}
```

A project with proto services also has `GRPC GRPCConfig`, one with an enforced scheme of `bearerFormat: JWT` `Auth auth.JWTConfig`, one with an enforced `openIdConnect` scheme `Security SecurityConfig`, and a gRPC-only one has no `Server` or `Docs`.

Then add the matching block to `config.yaml`:

```yaml
db:
  dsn: postgres://localhost/myapp
```

Read from your service via `svcCtx.Config.DB.DSN`.

### File location at runtime

`main.go` reads the `config.yaml` beside `config.go`, which `config.Path()` names: `config/config.yaml` under the default `output.config`. Pass a different path by editing the call:

```go
cfg, err := config.Load("/etc/myapp/config.yaml")
```

craftgo reads no environment variable, but the OpenTelemetry SDK behind `telemetry.Init` reads its own `OTEL_*` variables: `OTEL_EXPORTER_OTLP_ENDPOINT` (and the per-signal `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` / `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`) when `endpoint` is empty, and `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_COMPRESSION`, `OTEL_RESOURCE_ATTRIBUTES` and `OTEL_TRACES_SAMPLER` whatever the YAML says. Everything else comes from the file. Mount the right file per environment:

```
deploy/
├── config.dev.yaml
├── config.staging.yaml
└── config.production.yaml
```

CI / your deployer copies the right file to `config/config.yaml` before the binary starts. `config.Load` treats a missing file as empty, logging a warning that names the path, so a binary started without one runs on the defaults above.

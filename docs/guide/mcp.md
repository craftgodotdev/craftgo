---
title: MCP
description: Declare tools for AI clients in the DSL as a service declares its methods, and craftgo generates the handlers, the logic stubs and one more route on the server your services use.
---

# MCP

An `mcp` block declares **tools**: calls that an AI client - Claude Code, an editor, an agent of your own - makes over the Model Context Protocol (MCP). The client asks your server for its list of tools and gives it to the model. The model picks a tool by its description, sends the arguments as JSON and reads the answer as text.

The block is the twin of `service`. A tool has a request, a response, validators, typed errors, middlewares and a gen-once logic stub, all as a method has them. What differs is the reader. A model knows only the names, the types with their limits and defaults, and your texts.

## How it fits together

```
design/shop/assistant.craftgo           yours - the design
        │
        ▼ craftgo gen
internal/types/shop/                    REGEN     types, validators, errors
internal/transport/assistant/<tool>.go  REGEN     one handler per tool
internal/service/assistant/<tool>.go    GEN-ONCE  the logic, yours
internal/routes/assistant/routes.go     REGEN     the block's one route
```

Each block is **one route** on the server your services use, attached by the same `wiring.Register`: no second process, port or listener. One block can hold the tools for all your services, so a client connects to one URL. A design may declare several blocks. To a client each is an MCP server of its own, with its own URL, tools and middlewares.

A call runs the tool's handler in memory with the arguments as the JSON body, so required members, `@default`, validators and typed errors work as on a `post`.

## Declaring tools

```craftgo
package shop

@doc("Orders and returns of the signed-in customer.")
@prefix("/mcp/assistant")
@middlewares(SignedIn)
mcp Assistant {
	@doc("The customer's orders, newest first.")
	@readOnly
	@closedWorld
	tool ListOrders {
		request  ListOrdersReq
		response OrderList
	}

	@doc("Times a courier can pick up a return. Let the customer choose one.")
	@readOnly
	tool ListSlots {
		response SlotList
	}

	@doc("Send an order back. A courier comes at the slot the customer chose.")
	@errors(SlotTaken)
	@timeout(10s)
	tool ReturnOrder {
		request  ReturnOrderReq
		response OrderReturn
	}
}

type ListOrdersReq {
	@doc("How many orders to list.")
	limit int? @default(10) @range(1, 50)
}

type ReturnOrderReq {
	@doc("Order to send back, as list_orders returns it.")
	orderId string
	@doc("Slot the customer chose, as list_slots returns it.")
	slotId  string
}

@doc("The slot is gone. Call list_slots and ask the customer again.")
error Conflict SlotTaken
```

The response types and the `SignedIn` middleware are declared as they are for a service. `@readOnly` and `@closedWorld` are [hints](#hints) to the client. The [registry](/reference/decorator-registry#mcp-level) lists the decorators a block and a tool take.

- **The route** is `POST` on the block's `@prefix`, or on its name in kebab-case when it has none, under `openapi.basePath`: with the `/api` that `craftgo init` writes, `POST /api/mcp/assistant`.
- **The name** a client calls is the tool's in snake_case, `return_order`, whatever `output.fileCase` says. The title it shows is `@summary`, or else the name in words, `Return order`.
- **`request`** names a type and **`response`** a type, an enum or a scalar; a tool may leave out either. Each is one JSON message: none of its fields, at any depth, is bound with `@path`, `@query`, `@header`, `@cookie` or `@form`, and none is a `file`. A request type may not contain itself.
- **`extend mcp Assistant { ... }`** adds tools in another file of the package. `@group` moves the generated files, as on a service; the block's route does not change.

## What the model reads

Of your texts, `@doc` and the reason of a `@deprecated` reach the model. A `//` comment never does, so it stays the place for a note to your team.

| `@doc` on | What the model gets from it |
|---|---|
| the block | The server's instructions, beside the list of tools. |
| a tool | The description the model picks it by. Say what it does and when to use it. |
| the request type | The description of the arguments as a whole. |
| an argument, its type, an enum value | The description of that argument. |
| an error | What to do after a call that failed with it; see [When a call fails](#when-a-call-fails). |

A tool without `@doc` is an error. An argument draws a warning when neither it nor its type has one: the model then knows only a name and a type. What `@default`, `@example` and the validators say is in the schema of the arguments, so a `@doc` need not repeat a limit.

The model gets no description of the response: it reads the JSON itself. Name its fields for that reader, and put what a name leaves open, such as a currency, in the tool's `@doc`.

### When one tool needs another

The model decides which tool to call, and in which order. A tool that needs an id says in the argument's `@doc` which tool returns it, as `slotId` does above. The required argument keeps the order: a model without a slot has to call `list_slots` first, because a call without one fails with `slotId: required`.

Fewer steps leave less to go wrong. Ask only for what the logic cannot look up: `ReturnOrder` takes no address, as the order has one. Where nobody has a choice to make between two steps, make them one tool whose logic does both.

In a text, write the name the client knows, `list_slots`. craftgo looks at each name of two words or more and warns about three kinds:

- a tool the block does not list: one of another block, or a `@hidden` one;
- a name close to a tool's: with a slip (`list_slot`) or another first word (`get_slots`);
- a tool spelled as in the DSL: `@doc names the tool ListSlots, which an AI knows as list_slots - write that`.

Any other name passes, so after a rename search your texts for the old one.

### Hints

A client is told four things about each tool, and may use them to decide when to ask its user first. A tool without hints is described as the worst case: it changes and destroys things, does more when repeated, and reaches outside your application. Each hint corrects one part of that:

| Decorator | What the client is told |
|---|---|
| `@readOnly` | It changes nothing. |
| `@additive` | It only adds: it deletes and overwrites nothing. |
| `@idempotent` | The same call again changes nothing more. |
| `@closedWorld` | It reaches nothing outside your application. |

On an `extend mcp` block a hint holds for each tool of it, and `@closedWorld` goes on the `mcp` block too. Put `@readOnly` on every tool that only reads. `@additive` and `@idempotent` say how a tool changes things, so either one beside `@readOnly` is an error. `ReturnOrder` above has no hint, as it changes an order and calls a courier. craftgo does not check a hint against your logic: it has to be true.

## When a call fails

A failed call is an answer as well: the model reads it and decides what to do next. Name in `@errors` the errors it can act on, and say in the `@doc` of each what to do. When the logic returns `types.NewSlotTakenErr()`, the model reads:

```
SLOT_TAKEN: The slot is gone. Call list_slots and ask the customer again.
```

| What fails | What the model reads |
|---|---|
| An error in `@errors` with a `@doc` | `CODE: <the @doc>`. |
| Any other declared error | `CODE: <its message>`, as in `SLOT_TAKEN: Conflict`. |
| A missing or invalid argument | The validation message: `slotId: required`, `limit: out of range [1, 50]`. |
| An argument the request does not declare | `slot: unknown field`. |
| The deadline | `gateway timeout`. |
| Any other error, or a panic | `internal server error`; the cause goes to the log. |
| A stub you have not written yet | `not implemented`. |

An error with fields of its own adds its JSON on the next line; its `@header` and `@cookie` fields do not reach the model. An unknown argument is refused at any depth, a name in another case included, whatever `server.strictJSON` says: a model that misspells an optional argument would not notice otherwise.

## Changing a tool

An open client session keeps the list of tools it read, so calls written for the old list still arrive after a deploy. Adding a tool or an optional argument is safe, and so is changing a `@doc` or the response. When a change would refuse such a call - another name, one more required argument, an argument taken away, a tighter limit - add a new tool beside the old one. `ReturnOrderV2` asks for a reason as well:

```craftgo
@group("assistant/v2")
extend mcp Assistant {
	@doc("Send an order back. A courier comes at the slot the customer chose.")
	@errors(SlotTaken)
	@timeout(10s)
	tool ReturnOrderV2 {
		request  ReturnOrderV2Req
		response OrderReturn
	}
}

type ReturnOrderV2Req {
	ReturnOrderReq
	@doc("Why the customer sends it back, in their words.")
	reason string
}
```

1. Mark the old tool `@deprecated("Call return_order_v2.")`. It stays in the list, and the reason ends its description.
2. Put `@hidden` on it. It leaves the list, and a call to it is still answered.
3. Delete it and its logic stub once the access log shows no more calls to it.

## What is generated

The handler, the stub and the types are those of a method. The block adds one `srv.Handle` to `routes.go`:

```go
srv.Handle("POST /api/mcp/assistant", mcp.Handler(srv, mcp.Info{
	Name:         "Assistant",
	Version:      "1.0.0",
	Instructions: "Orders and returns of the signed-in customer.",
}, mcp.Tool{
	Name:        "list_orders",
	Title:       "List orders",
	Description: "The customer's orders, newest first.",
	InputSchema: `{"type":"object", ...}`,
	ReadOnly:    true,
	ClosedWorld: true,
	Handler:     transport.ListOrders(svcCtx),
}, mcp.Tool{
	Name: "list_slots",
	// ...
}, mcp.Tool{
	Name: "return_order",
	// ...
}), svcCtx.SignedIn)
```

`Version` is that of the OpenAPI document: `openapi.version` in the manifest, or a file-level `@version`. The document has no tools in it: the block's route is no operation, and the types only tools use are left out.

## Runtime

- **Middlewares.** Those of the block run on the route, so a client that one of them refuses does not get the list either. Those of a tool, or of its `extend mcp` block, run around a call to it, and a refusal there is a failed call. One named in both places runs once, on the route.
- **Authentication** is a middleware on the block that reads a header. Let it check the token and [put the caller on the request's context](/guide/middleware#accessing-middleware-values-from-logic), where the logic of every tool finds it. Never take the caller from an argument: the model writes the arguments.
- **Deadlines.** `@timeout` replaces `server.handlerTimeout` for its tool, shorter or longer. A client that leaves cancels the call. Neither undoes what the logic has done, and `gateway timeout` does not say so. Where that matters, return an error of your own once `l.ctx` has ended, with a `@doc` that says how to check: `The return may be booked. Look with list_orders before you try again.`
- **Access log.** The `http access` line has `mcp_method`, and for a call `tool` and `tool_status`. A failed call is an HTTP 200, so `tool_status` is where it shows. A message the protocol refuses, such as a call to a tool that is gone, has the protocol's code instead, as `mcp_error`.

## Connecting a client

A client needs the URL of the block, and the header your middleware reads. For Claude Code:

```sh
claude mcp add --transport http shop https://api.example.com/api/mcp/assistant \
  --header "Authorization: Bearer $TOKEN"
```

Claude Code says `Dynamic Client Registration rejected` when you added the server without the header: after the 401 it looks for an OAuth sign-in, and there is none.

Any other client needs the same URL and header; where it asks for a transport, choose Streamable HTTP. To see what a client is told, ask the server yourself:

```sh
curl http://localhost:8080/api/mcp/assistant \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

To call a tool, send this body instead:

```json
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_orders","arguments":{"limit":5}}}
```

The protocol asks for both types in `Accept`; with one of them alone the answer is 400.

### Browser clients

A page of another origin is refused with 403 unless `srv.SetCORS` allows it. The client in the page sends three headers that neither `CORSPermissive` nor `CORSStrict` allows, so list them:

```go
srv.SetCORS(server.CORSOptions{
	AllowedOrigins: []string{"https://app.example.com"},
	AllowedMethods: []string{"POST"},
	AllowedHeaders: []string{
		"Authorization", "Content-Type",
		"Mcp-Protocol-Version", "Mcp-Method", "Mcp-Name",
	},
})
```

`SetCORS` is one setting for the whole server, and a second call replaces the first. If your services have one already, add the three headers to it and keep its methods.

A client that is no browser sends no `Origin` and needs none of this. A page of the server's own origin needs it in one case: behind a proxy on the same machine that passes `Host` on, the server takes it for a foreign page, so list that origin as well.

## Adding tools to an existing project

`main.go` calls `wiring.Register` already, so a block adds nothing to it but the line that assigns a new middleware, as a service does. Run `go mod tidy` once after the first block: the generated routes import `pkg/mcp`, which brings the Go SDK of the protocol. A project with gRPC services alone has no HTTP listener yet, and `craftgo gen` names the files to extend, as it does for a first HTTP route.

A tool's logic has the `ServiceContext` a method's has. To do what a method does, call that method's logic, as in `orders.NewListOrdersService(l.ctx, l.svcCtx).ListOrders(req)`, rather than writing it twice.

For a whole project, read `example/taskflow` in the repository: its assistant runs the logic of the services beside it, and `mcp_test.go` shows a tool changing what the HTTP API returns.

## What is not there

- Tools are all a block serves: there are no prompts, resources or progress messages.
- There is no OAuth: a client sends a token you gave out, in a header.
- An answer is text: no images, and no schema of the response.
- The list of tools is fixed while the server runs, and nothing tells an open session of a new one.
- An HTTP request holds one message, and the server keeps nothing from one to the next. A batch, several messages in one JSON array, is refused with 400.

The runtime is `pkg/mcp`; its API is on the [Runtime API](/reference/runtime-api#mcp-runtime) page.

---
title: MCP
description: Declare tools, prompts and resources for AI clients in the DSL as a service declares its methods, and craftgo generates the handlers, the logic stubs and one more route on the server your services use.
---

# MCP

An `mcp` block declares what your app offers an AI client - Claude Code, an editor, an agent of your own - over the Model Context Protocol (MCP). It holds three kinds of members:

| Member | Who picks it | What it is |
|---|---|---|
| [`tool`](#declaring-tools) | The model | A call that looks something up or changes it. |
| [`prompt`](#prompts) | The user | A text for the conversation, often behind a slash command. |
| [`resource`](#resources) | The client or the user | A text to read by its URI, such as a document or a record. |

A **tool** is what most blocks need. The client asks your server for its list of tools and gives it to the model. The model picks a tool by its description, sends the arguments as JSON and reads the answer as text.

The block is the twin of `service`. A member has a request, a response, validators, typed errors, middlewares and a gen-once logic stub, all as a method has them. What differs is the reader. A model knows only the names, the types with their limits and defaults, and your texts.

## How it fits together

```
design/shop/assistant.craftgo           yours - the design
        │
        ▼ craftgo gen
internal/types/shop/                    REGEN     types, validators, errors
internal/transport/assistant/<name>.go  REGEN     one handler per member
internal/service/assistant/<name>.go    GEN-ONCE  the logic, yours
internal/routes/assistant/routes.go     REGEN     the block's one route
```

Each block is **one route** on the server your services use, attached by the same `wiring.Register`: no second process, port or listener. One block can hold what all your services offer, so a client connects to one URL. A design may declare several blocks. To a client each is an MCP server of its own, with its own URL, members and middlewares.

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

- **The route** is `POST` on the block's `@prefix`, or on `/mcp/` and its name in kebab-case when it has none. `openapi.basePath` is for the routes of your services and no part of it, so the URL your users have connected stays when the API moves to `/api/v2`. Where a proxy forwards `/api` alone, forward the block's route too, or write it whole: `@prefix("/api/mcp/assistant")`.
- **The name** a client calls is the tool's in snake_case, `return_order`, whatever `output.fileCase` says. No two members of a block may share one. The title it shows is `@summary`, or else the name in words, `Return order`.
- **`request`** names a type and **`response`** a type, an enum or a scalar; a tool may leave out either. Each is one JSON message: none of its fields, at any depth, is bound with `@path`, `@query`, `@header`, `@cookie` or `@form`, and none is a `file`. A request type may not contain itself.
- **`ask`**, between the two, names a form the logic can put to the user; see [Ask the user](#ask-the-user).
- **An id that can pass 2^53** is a `string`: many clients round a whole number that large.
- **`extend mcp Assistant { ... }`** adds members in another file of the package. `@group` moves the generated files, as on a service; the block's route does not change.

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

Any other name passes, that of a prompt or a resource too, so search your texts for the old one after you rename a tool or make it one of these.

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

## Ask the user

A tool can stop and ask the user before it goes on. Ask before a change that cannot be undone, and for a choice that has to be the user's own. A choice the model can put into words, as the slot of `ReturnOrder` above, needs no question from the logic: the model asks for it in the conversation.

`ask` names the form, a type whose fields the user fills in:

```craftgo
extend mcp Assistant {
	@doc("Cancel an order that is not on its way yet. The customer is asked to confirm it.")
	@errors(OrderShipped)
	tool CancelOrder {
		request  CancelOrderReq
		ask      CancelForm
		response Order
	}
}

type CancelOrderReq {
	@doc("Order to cancel, as list_orders returns it.")
	orderId string
}

type CancelForm {
	@doc("Where the money goes.")
	refundTo RefundTo
	@doc("What the shop could do better.")
	comment  string?  @maxLength(500)
}

enum RefundTo {
	@doc("The card you paid with, in up to five days.")
	Card   = "card"
	@doc("Your balance in the shop, at once.")
	Credit = "credit"
}

@doc("The order is on its way. Offer to send it back with return_order.")
error Conflict OrderShipped
```

The logic puts the question with `mcp.Ask`, from `github.com/craftgodotdev/craftgo/pkg/mcp`:

```go
func (l *CancelOrderService) CancelOrder(req *types.CancelOrderReq) (*types.Order, error) {
	order, err := l.svcCtx.Orders.Find(l.ctx, req.OrderID)
	if err != nil {
		return nil, err
	}
	if order.Status == "shipped" {
		return nil, types.NewOrderShippedErr()
	}

	var form types.CancelForm
	question := fmt.Sprintf("Cancel order %s and refund %s?", order.ID, order.Total)
	if err := mcp.Ask(l.ctx, question, &form); err != nil {
		return nil, err
	}
	return l.svcCtx.Orders.Cancel(l.ctx, order.ID, form.RefundTo, form.Comment)
}
```

With `nil` for the form, `mcp.Ask(l.ctx, "Delete all your saved addresses?", nil)` asks for a plain yes or no. That needs no `ask` clause, so any tool can do it.

### The logic runs again

No request waits for the user. The call ends with the question, and the client makes it again with the answer:

1. The model calls `cancel_order`. The logic reads the order and gets an error from `mcp.Ask`, which it returns. The call answers with the question and the form.
2. The client shows them to the user. No deadline runs meanwhile.
3. The client makes the same call with the answer. The logic runs again from its start. `mcp.Ask` fills `form` and returns nil this time, and the rest runs.

So the logic keeps four rules:

- **Read before `mcp.Ask`, write after it.** What stands before it runs both times, as the middlewares do.
- **Word the message the same both times.** An answer holds for one message and one form. A message with the time or a random number in it is another question each time, and the user is asked again. Do put in what the user agrees to, such as the amount: when that has changed in between, they are asked about the new one.
- **Put one question in a call.** Ask for all you need in one form. A second question fails the call with `internal server error`, and the log says that `Ask put two questions in one call`.
- **Return the error of `mcp.Ask` as it is**, or wrapped with `%w`. That error is what ends the call with the question.

### What the user sees

The user sees the message, and below it one input for each field, in the order of the design. The field's name in words is the label, `Refund to`, and its `@doc` explains it. An enum is a list to pick from, with the `@doc` of each value: `Card: The card you paid with, in up to five days.` A field with a `?` may be left out, and a `@default` is filled in already.

The answer is held to the validators of the form as a request is. When one fails, nothing after `mcp.Ask` runs and the user is asked again, with the reason below the message:

```
Cancel order 7 and refund 42.00 EUR?

comment: length greater than 500
```

A client knows the lengths and bounds, and the formats `email`, `uri`, `date` and `date-time`, and may check those before it sends the answer.

### When there is no answer

| What happens | What the model reads | `tool_status` in the log |
|---|---|---|
| The user declines, or closes the form | `the user declined` | 409 |
| The client cannot ask | `this needs the user's answer, and their client cannot ask them` | 412 |

The question itself is logged with 202. A client can ask when it speaks protocol version 2026-07-28 and offers forms, as Claude Code does. For one that cannot, the logic may return an error of its own, whose `@doc` says what to do instead:

```go
if errors.Is(err, mcp.ErrCannotAsk) {
	return nil, types.NewUseTheSiteErr()
}
```

`mcp.ErrDeclined` tells a user who declined in the same way.

### What a form can hold

Each field is one value: a `string`, a `bool`, a number, a `datetime`, an enum of strings, or a scalar over one of these. Anything else, such as a list, a map or another type, is an error, and so is an enum of numbers or one with an empty value.

A form asks for no secret, as the answer passes through the user's client: a `@sensitive` field is an error. For a password or a card number, give the user a link to a page of your own.

The answer says what the user chose. It does not prove who they are, and a client could send one without asking anybody. Who may cancel an order is checked as for any tool, by the middlewares and against the caller on the context.

## Prompts

A prompt is a text the user picks in their client instead of typing it. Use one for a request that comes back again and again, where the wording is worth getting right once: which tools to call, what to leave out, how to answer.

```craftgo
extend mcp Assistant {
	@doc("Sum up what you spent in a month.")
	prompt MonthlySpending {
		request  MonthlySpendingReq
		response Text
	}
}

type MonthlySpendingReq {
	@doc("The month, such as 2026-11.")
	month   string   @pattern("^[0-9]{4}-[0-9]{2}$")
	@doc("What to add up by.")
	groupBy GroupBy? @default(Week)
}

enum GroupBy {
	Week     = "week"
	Category = "category"
}

scalar Text string
```

The logic returns the text. It has all a tool's logic has, so it can look up what belongs in the text:

```go
func (l *MonthlySpendingService) MonthlySpending(req *types.MonthlySpendingReq) (*types.Text, error) {
	text := types.Text(fmt.Sprintf(
		"Call list_orders and add up what I spent in %s, one line per %s. Leave out what I sent back.",
		req.Month, *req.GroupBy))
	return &text, nil
}
```

The text enters the conversation as a message of the user, so write it in their voice. A tool in it has the name the client knows, `list_orders`; craftgo does not check the texts in your Go.

- **`request`** names the arguments. The user gives each as a text, read as a `get` reads its query: a string, a bool, a number, an enum or a scalar over one of these. A list, another type or a `datetime` is an error. Validators and `@default` work as on a method.
- **`response`** is a scalar over `string`, such as `Text`. A prompt has to have one.
- **`@doc`** is what the user picks the prompt by, so a prompt without one is an error. That of an argument says what to give.
- The other decorators of a prompt are `@summary`, `@deprecated`, `@hidden`, `@middlewares` and `@timeout`. A prompt has no hints and no `@errors`, and cannot [ask](#ask-the-user): what it needs to know are its arguments.

### What the client shows

A client gets each prompt with its title and `@doc`, and each argument with its name, whether it is required, and a text: its `@doc`, the values of its enum and its default. For `groupBy` that is:

```
What to add up by.

One of:
week
category

Default: week
```

In Claude Code a prompt is a slash command, `/mcp__<server>__<prompt>`, with the name the user gave the server and the arguments behind it:

```
/mcp__shop__monthly_spending 2026-11 category
```

The arguments go by their order in the design, so put the required ones first.

### When a prompt fails

The client gets an error in place of the text, and nothing enters the conversation:

| What fails | What the client is told |
|---|---|
| A required argument left out | `invalid params: missing required argument "month" for prompt "monthly_spending"` |
| An invalid argument | The validation message: `month: does not match pattern`, `groupBy: must be one of [week category]`. |
| An argument the prompt does not have | `by: unknown argument` |
| A declared error the logic returns | `CODE: <its message>`, as in `ORDER_NOT_FOUND: Not found`. |
| The deadline | `gateway timeout` |
| Any other error, or a panic | `internal server error`; the cause goes to the log. |
| A stub you have not written yet | `not implemented` |

## Resources

A resource is a text with a URI: something to read, which changes nothing. Use one for what a user puts into a conversation as it is, such as a policy or an order. What the model has to find by itself is a tool, as many clients do not show their model the resources.

```craftgo
extend mcp Assistant {
	@doc("How long an order can be sent back, and who pays for it.")
	resource ReturnPolicy {
		response Text
	}

	@doc("One order: what is in it, what it cost and where it is.")
	resource OrderDetails /orders/{id} {
		request  OrderKey
		response Order
	}
}

type OrderKey {
	id string @pattern("^[0-9]+$")
}
```

The logic returns what the client reads, as that of a method does:

```go
func (l *OrderDetailsService) OrderDetails(req *types.OrderKey) (*types.Order, error) {
	return l.svcCtx.Orders.Find(l.ctx, req.ID)
}
```

- **The URI** is the block's name in kebab-case, then the path: `assistant://return-policy`, `assistant://orders/{id}`. Without a path a resource has its own name in kebab-case. The block's `@prefix` is no part of it, so the URI stays when the route moves.
- **A variable** in the path, `{id}`, stands for one segment. The request has a required field for each variable and no other field: a `string`, a `bool`, a number, an enum or a scalar over one of these. What takes a filter or a page is a tool.
- **Two resources** may not answer one URI. `/orders/latest` beside `/orders/{id}` is fine, as the path that spells a segment out wins. The path `/` alone, one that ends in `/` and a `{rest...}` are errors.
- **`response`** is what the client reads, so a resource has to have one. A scalar over `string` and an enum of strings go out as they are, as `text/plain`, and anything else as JSON, `application/json`.
- **`@doc`** says what the resource holds, and a resource without one is an error. The other decorators are those of a prompt.

A variable of the block's own route cannot be one of a resource as well: with `@prefix("/shops/{id}/mcp")`, name the one in the resource `{orderId}`. A block with resources cannot be named `File`, `Http` or `Https`, as a client takes such a URI for a file or a web page.

### What the client reads

A client gets two lists, with the title, the `@doc` and the type of each resource: the ones it can read right away, and the ones with a variable, which it has to fill in first. The answer to a read is one text. That of `assistant://orders/7` is the order as JSON.

Claude Code lists the resources without a variable. The user puts one into a message with `@`, and the model can read one by its URI. Claude Code does not ask by itself for those with a variable. Offer a tool as well when the model is to look an order up.

### Who may read it

The middlewares guard a resource like a tool: those of the block run before it, and its own around the read. A middleware of the resource gets a `GET`, and finds the variables with `r.PathValue("id")` and the URI with `r.URL.Query().Get("uri")`.

A URI is easy to guess, so check in the logic that the order belongs to the caller. A variable holds whatever the client sent, `..` or a `/` it has escaped included. Never make a path of a file from it without a check.

### When a read fails

| What fails | What the client is told |
|---|---|
| No resource has the URI, or the logic returns a 404 | `Resource not found` |
| An invalid variable | The validation message: `id: does not match pattern`. |
| Another declared error the logic returns | `CODE: <its message>`, as in `SLOT_TAKEN: Conflict`. |
| The deadline | `gateway timeout` |
| Any other error, or a panic | `internal server error`; the cause goes to the log. |
| A stub you have not written yet | `not implemented` |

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

`@deprecated` and `@hidden` do the same for a prompt and a resource. The name of a prompt is a command its users type, and Claude Code fills the arguments in by their order, so keep both. The URI of a resource may stand in a user's notes. It starts with the name of the block, so renaming the block changes the URIs of all its resources, and a client that reads an old one is told `Resource not found`. The route changes too when the block has no `@prefix`.

craftgo does not change a stub that is there. A member with a new name or another `@group` gets a new one, which answers `not implemented` until you move your logic over. A tool you make a prompt keeps its stub, and the build does not tell that the `response` is another type now: logic that still returns an `OrderList` puts the JSON of that list into the conversation.

## What is generated

The handler, the stub and the types are those of a method. The block adds one `srv.Handle` to `routes.go`:

```go
srv.Handle("POST /mcp/assistant", mcp.Handler(srv, mcp.Info{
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

A tool with an `ask` has one field more, `FormSchema`, the JSON Schema of its form. A prompt is an `mcp.Prompt` in the same list, with its `Arguments`, and a resource an `mcp.Resource`, with its `URI` and `MIMEType`.

`Version` is that of the OpenAPI document: `openapi.version` in the manifest, or a file-level `@version`. The document has nothing of the block in it: its route is no operation, and the types only its members use, forms included, are left out. The names of those types still count: a type `Order` that a block declares makes the `Order` of a package `orders` `OrdersOrder` in the document, as any two types of one name have their package's prefix there.

## Runtime

- **Middlewares.** Those of the block run on the route, so a client that one of them refuses does not get the list either. Those of a member, or of its `extend mcp` block, run around that member, and a refusal there is a failed call, prompt or read. One named in both places runs once, on the route. A middleware of a prompt gets a `GET` with the arguments in the query, and one of a resource a `GET` with the URI it is read by as `uri` in the query and the variables as path values. The URL of a prompt does not name it, so do not put a middleware that goes by the URL, such as a cache, on two prompts.
- **Authentication** is a middleware on the block that reads a header. Let it check the token and [put the caller on the request's context](/guide/middleware#accessing-middleware-values-from-logic), where the logic of every member finds it. Never take the caller from an argument or a form: the model writes the one, and the user the other. `@security` and `@roles` are for a service and refused here, but a project that uses them can [make the middleware of the same verifier](/guide/security#what-is-not-there).
- **Deadlines.** `@timeout` replaces `server.handlerTimeout` for its member, shorter or longer. A client that leaves cancels the call. Neither undoes what the logic has done, and `gateway timeout` does not say so. Where that matters, return an error of your own once `l.ctx` has ended, with a `@doc` that says how to check: `The return may be booked. Look with list_orders before you try again.`
- **Access log.** The `http access` line has `mcp_method`, for a call `tool` and `tool_status`, for a prompt `prompt` and `prompt_status`, and for a read `resource` and `resource_status`. A failed call is an HTTP 200, so `tool_status` is where it shows. A message that gets an error of the protocol, such as a call to a tool that is gone or a prompt or read that failed, has its code as `mcp_error`.

## Connecting a client

A client needs the URL of the block, and the header your middleware reads. For Claude Code:

```sh
claude mcp add --transport http shop https://api.example.com/mcp/assistant \
  --header "Authorization: Bearer $TOKEN"
```

Claude Code says `Dynamic Client Registration rejected` when you added the server without the header: after the 401 it looks for an OAuth sign-in, and there is none.

Any other client needs the same URL and header; where it asks for a transport, choose Streamable HTTP. To see what a client is told, ask the server yourself:

```sh
curl http://localhost:8080/mcp/assistant \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

To call a tool, send this body instead:

```json
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_orders","arguments":{"limit":5}}}
```

`prompts/list` lists the prompts, and this gets one:

```json
{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"monthly_spending","arguments":{"month":"2026-11"}}}
```

`resources/list` lists the resources without a variable, `resources/templates/list` those with one, and this reads one:

```json
{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"assistant://orders/7"}}
```

The protocol asks for both types in `Accept`; with one of them alone the answer is 400.

### Trying a tool that asks

The `tools/call` above says nothing of forms, so a tool that [asks the user](#ask-the-user) answers such a call with `this needs the user's answer, and their client cannot ask them`. To see the question, send the call as version 2026-07-28 has it, and say that your client can ask:

```sh
curl http://localhost:8080/mcp/assistant \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'Mcp-Protocol-Version: 2026-07-28' \
  -H 'Mcp-Method: tools/call' \
  -H 'Mcp-Name: cancel_order' \
  -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{
    "name":"cancel_order",
    "arguments":{"orderId":"7"},
    "_meta":{
      "io.modelcontextprotocol/protocolVersion":"2026-07-28",
      "io.modelcontextprotocol/clientCapabilities":{"elicitation":{}}
    }
  }}'
```

`inputRequests` in the result holds the message and the form under an id. To answer, send the same call with that id and what the user filled in, beside `arguments`:

```json
"inputResponses":{"<the id>":{"action":"accept","content":{"refundTo":"card"}}}
```

In a Go test, the `ElicitationHandler` of the SDK's `mcp.ClientOptions` answers for the user, as in `TestArchiveProjectAsksTheUser` of `example/taskflow/mcp_test.go`.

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

## Adding a block to an existing project

`main.go` calls `wiring.Register` already, so a block adds nothing to it but the line that assigns a new middleware, as a service does. Run `go mod tidy` once after the first block: the generated routes import `pkg/mcp`, which brings the Go SDK of the protocol. A project with gRPC services alone has no HTTP listener yet, and `craftgo gen` names the files to extend, as it does for a first HTTP route.

A tool's logic has the `ServiceContext` a method's has. To do what a method does, call that method's logic, as in `orders.NewListOrdersService(l.ctx, l.svcCtx).ListOrders(req)`, rather than writing it twice. The Go package in `internal/service/orders` has the name of the design package, as the tool's own has, so import it as `orders "<module>/internal/service/orders"`.

For a whole project, read `example/taskflow` in the repository: its assistant runs the logic of the services beside it, its `ArchiveProject` asks the user first, `Standup` is a prompt, `assistant://projects/{id}` a resource, and `mcp_test.go` shows a tool changing what the HTTP API returns.

## What is not there

- There are no progress messages.
- A prompt is one message of text, and the client gets no suggestions for its arguments or for the variable of a resource.
- A client cannot subscribe to a resource: it reads the resource again to see a change.
- There is no OAuth: a client sends a token you gave out, in a header.
- A question to the user is a form or a yes or no: a tool cannot have the client open a web page.
- An answer is text: no images, and no schema of the response.
- The lists are fixed while the server runs, and nothing tells an open session of a new member.
- An HTTP request holds one message, and the server keeps nothing from one to the next. A batch, several messages in one JSON array, is refused with 400.

The runtime is `pkg/mcp`; its API is on the [Runtime API](/reference/runtime-api#mcp-runtime) page.

# http/routes

`http/routes` keeps route metadata next to handlers and builds a standard HTTP handler backed by `chi`.

## Usage

Declare routes with `routes.Blueprint`. Methods configure the group and route options configure individual endpoints. Use `routes.NewBlueprint()` or the zero value of `Blueprint` without any group settings.

```go
api := routes.NewBlueprint()
api.Tags("api")
api.Get("/users", "List users", listUsers, routes.Tags("users"))
return api.MountAt(router, "/v1")
```

Typed methods such as `Get` take a path, summary, handler and optional route options. You can configure the group before or after registering endpoints. `Routes`, `RoutesAt`, mounting and exporting use the settings at the time of the call. Earlier copies and mounted handlers stay unchanged.

Use `parent.Include("/api", child)` to copy a child Blueprint's current routes and settings, or `parent.Add(list...)` to copy a route slice. A `routes.Route` accepts any `http.Handler`. Later edits to the child do not propagate to the parent.

- Parent policies fill in missing settings. `parent.Auth(routes.AuthRequired)` respects an explicit `AuthPublic`. `routes.IncludeAuth` overrides authentication on every route in that copy.
- Middleware runs from outermost to innermost in this order — parent, `IncludeMiddleware`, child, endpoint. Repeated `Use` calls preserve declaration order.
- Tags accumulate in parent, child, endpoint, `IncludeTags` order.

## Complete HTTP handler

Use `NewHandler` to build a standard `http.Handler` without creating a chi router in application code. Declare and include routes first, then pass their final paths to the constructor:

```go
root := routes.NewBlueprint()
root.Include("/api", api)

handler, err := routes.NewHandler(root.Routes(), routes.HandlerOptions{
	Middleware: []routes.Middleware{
		middleware.RequestID,
		middleware.AccessLog(middleware.AccessLogOptions{Logger: logger}),
		middleware.Recover(middleware.RecoverOptions{Logger: logger}),
		apiBoundary,
	},
	NotFound:         http.HandlerFunc(notFound),
	MethodNotAllowed: http.HandlerFunc(methodNotAllowed),
	Unauthorized:     http.HandlerFunc(unauthorized),
})
if err != nil {
	return err
}

server := &http.Server{
	Addr:              ":8080",
	Handler:           handler,
	ReadHeaderTimeout: 5 * time.Second,
}
```

`api`, `apiBoundary`, and the failure handlers are application-owned. The constructor creates one flat chi router and uses the same validation, conflict checks, and authentication guard as `MountWithOptions`. Invalid declarations return errors or panic as documented below. No middleware is installed automatically.

For optional JSON failure handlers and examples of replacing presets or adding business errors, see [http/response](../response/README.md).

| Option | Contract |
|---|---|
| `Middleware` | Runs in declaration order, outermost first; exits in reverse order. Wraps successful and unmatched requests, even with an empty route table. Nil entries are ignored. |
| `NotFound` | Receives unmatched paths; nil uses the standard plain-text 404. |
| `MethodNotAllowed` | Receives method mismatches after `Allow` is set from matching registered methods in alphabetical order. Nil returns an empty 405. HEAD and OPTIONS are not inferred from GET. |
| `Unauthorized` | Same contract as `MountOptions.Unauthorized`; nil retains the JSON 401 guard. |

Construct the handler during startup. Later changes to the supplied slices do not reconfigure it; application handlers and middleware must themselves be safe for concurrent requests.

Put request-boundary policies in `HandlerOptions.Middleware`. For an API-only policy, the application middleware should match `/api` or the `/api/` prefix before applying cache headers or `LimitBody`. `Blueprint.Use` and `routes.IncludeMiddleware` wrap endpoints only and do not cover routing failures. Body limits apply when reading; they do not pre-read a body or automatically replace 404/405 with 413.

Use `NotFound` for SPA fallback rather than registering a global `/*` alongside API endpoints. The application's failure handler decides which paths receive JSON errors, static files, or pages. This keeps fallback out of method matching and conflict checks. For reusable middleware, see [http/middleware](../middleware/README.md).

## Paths

Non-empty endpoint paths and route prefixes start with a single `/`: use `Get("/users", ...)` with `MountAt(router, "/api")`. Prefixes cannot end with `/`; use `""` for no prefix. Surrounding whitespace is rejected for both.

Paths are composed as `prefix + path`. An empty endpoint selects the prefix itself; `"/"` selects its trailing-slash endpoint. A combined path cannot be empty: use `"/"` for the HTTP root.

| Prefix | Endpoint path | HTTP path |
|---|---|---|
| `""` | `"/"` | `/` |
| `"/api"` | `""` | `/api` |
| `"/api"` | `"/"` | `/api/` |
| `"/api"` | `"/users"` | `/api/users` |
| `"/api"` | `"/users/"` | `/api/users/` |

`Route.Path` uses the same endpoint syntax. `RoutesAt("/api")` and `WithPrefix("/api", ...)` produce paths such as `/api/users`, ready for mounting with an empty prefix and for document export. Invalid slash or whitespace formatting causes Blueprint declaration/composition methods to panic and mount/export functions to return errors. Empty endpoints may be declared, but composition requires a non-empty combined path; mounting and export reject empty final paths.

Full chi route patterns are checked during mounting; chi's syntax validation panics on malformed patterns such as `/users/{id`. Blueprint declaration/composition and the `ExportJSON`/`ExportMarkdown` summary exports do not validate full route patterns.

Multiple mounts may share a prefix. Kit checks the batch and the target router's `Routes()` snapshot by HTTP method. Duplicate routes and wildcard conflicts panic before the batch is registered, with the conflicting paths in the message.

- `/users/{id}/posts` conflicts with `/users/{name}/profile`: shared parameter positions must use the same name.
- `/files/*` conflicts with `/files/download`, `/files/{name}`, or `/files/`; `/files` may be registered separately.
- `/users/{id}` and `/users/me` may coexist, with the static path taking precedence; HTTP methods are checked independently.

Paths retain chi syntax. Regex and parameter-delimiter branches follow chi's rules; regex normalization only applies chi's anchors and does not infer equivalence between different expressions.

Register application endpoints through Kit to apply these checks. Direct chi registrations bypass them; chi's hidden `Mount` forwarding aliases are outside the check. Pass an existing subrouter to Kit when adding endpoints inside it.

## Blueprint

`NewBlueprint()` infers request and response types from `func(context.Context, Req) (Resp, error)` for `Get`, `Post`, `Put`, `Patch`, `Delete` and `Handle`. Use `struct{}` for no input.

```go
type itemBody struct {
	Name string `json:"name"`
}

type renameRequest struct {
	Tenant string   `path:"tenant"`
	ID     int64    `path:"id" min:"1"`
	Notify bool     `query:"notify" default:"true"`
	Trace  string   `header:"X-Trace,required"`
	Body   itemBody `body:"json"`
}

type itemResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func rename(ctx context.Context, req renameRequest) (itemResponse, error) {
	return items.Rename(ctx, req.Tenant, req.ID, req.Body.Name, req.Notify, req.Trace)
}
```

```go
api := routes.NewBlueprint()
api.Patch("/items/{id}", "Rename item", rename,
	routes.OperationID("renameItem"),
	routes.Use(middleware.LimitBody(1<<20)),
)
routeList := api.RoutesAt("/tenants/{tenant}")
handler, err := routes.NewHandler(routeList, routes.HandlerOptions{})
```

The application supplies `items`. A `PATCH /tenants/acme/items/42?notify=false` request with `X-Trace`, `Content-Type: application/json` and `{"name":"kit"}` passes `ID=42`, `Tenant="acme"`, `Notify=false` and `Body.Name="kit"` to the handler.

- The compiler checks the function signature. Registration parses tags and defaults and panics for non-struct requests, conflicting or missing sources, or unsupported parameter types. Only exported fields can declare input bindings. Give each exported field one source or skip it with `json:"-"`.
- Registration checks JSON field names for conflicts in request and response structs, including nested structs. Types with a custom decoder skip this check so registration never calls application decoders. Exclude unexported embedded fields with `json:"-"`. Implement custom JSON decoding methods on the payload type, such as `itemBody`.
- Mounting matches `path` tags by name against the final path. Names must be unique and field order is irrelevant. Bind endpoint parameters with `path`, including `path:"*"` for wildcards. Use `routes.Parameters` for named parameters consumed outside the model, such as by middleware. Dynamic prefix parameters can be bound with `path` and default to required strings when undeclared.
- `path`, `query` and `header` accept strings, booleans, signed and unsigned decimal integers (except `uintptr`), finite floats and `uuid.UUID`. Query and header parameters accept a single value. Missing values use the zero value or `default`. Use `,required` to require presence and omit the default.
- `query` and `header` also accept a single pointer to any supported parameter type. For `Enabled *bool` tagged `query:"enabled"`, omission gives `nil` and `?enabled=false` gives a pointer to `false`. For `*string`, `?text=` gives a pointer to `""`. Each request gets its own value, including defaults. OpenAPI uses the underlying type and describes presence with `required`.
- Numeric `path`, `query` and `header` parameters accept optional, inclusive `min` and `max` tags. Use either, both or neither. For example, `query:"limit" min:"1" max:"100" default:"20"` accepts 1 through 100. `max:"0"` allows zero and negative values on signed fields. OpenAPI emits only the declared bounds as `minimum` and `maximum`.
- Registration panics for unsupported fields, bounds that cannot be parsed as the field type, `min > max` or an explicit default outside the range. Bounds do not make an optional parameter required. If it is absent and has no default, the field keeps its zero value.
- Header names must be valid HTTP tokens. `header:"Host"` reads `Request.Host`. HTTP handlers can bind `Accept`, `Authorization` and `Content-Type`. The optional OpenAPI generator rejects these three names as header parameters. For documented endpoints, read them through `routes.HTTP(ctx).Request.Header` or middleware and declare media types or security schemes separately.
- JSON requests and responses must specify duration units. Registration rejects bare `time.Duration` values. Use an integer such as `TimeoutMS int64` or a type with custom JSON encoding or decoding.
- For JSON alone, use a request struct with `json` tags such as `itemBody`. When binding `path`, `query` or `header` parameters too, put the JSON payload in one field tagged `body:"json"`. Combining top-level `json` fields with other input sources panics at registration.
- JSON bodies must be non-null. By default, field names are case-sensitive, unknown fields are ignored and omitted fields retain zero values. Use `LimitBody` to limit request size. Invalid parameters or JSON return 400, exceeding the body limit returns 413 and unsupported media types return 415.

To reject unknown JSON fields across a Blueprint, enable strict binding and opt out on individual endpoints as needed.

```go
api := routes.NewBlueprint()
api.StrictJSON(true)
api.Post("/items", "Create item", createItem)
api.Post("/webhook", "Receive event", receiveEvent, routes.StrictJSON(false))
```

Strict binding reports `InvalidJSON` for unknown fields, including case mismatches under the default matching rules and unknown members of nested structs. Omitted fields still retain zero values. Explicit JSON v2 rules still apply. `case:ignore` accepts alternate spellings, and a fallback map tagged `json:",embed"` accepts extra members of its value type.

OpenAPI follows the binding policy for ordinary request structs and sets `additionalProperties: false` in strict mode. A fallback map supplies the schema for extra members. OpenAPI lists only the canonical spelling for `case:ignore` fields. Manually decoded bodies, replacement models and subtrees handled by custom decoders keep their own schemas. Describe a custom decoder’s rules with `JSONSchema`.

### Binding the whole JSON body

An exported `body` field receives the entire JSON value. Its name adds no wrapper to the payload. Declaring multiple body fields panics at registration.

```go
type cancelRequest struct {
	ID   int      `path:"id"`
	Body struct{} `body:"json"`
}

type removeRequest struct {
	ID   int            `path:"id"`
	Body *DeleteOptions `body:"json,optional"`
}

type actionRequest struct {
	Action string         `path:"action"`
	Body   jsontext.Value `body:"json"`
}

api.Post("/jobs/{id}/cancel", "Cancel job", cancel, routes.StrictJSON(true))
api.Delete("/items/{id}", "Delete item", remove)
api.Post("/actions/{action}", "Run action", run)
```

| Request model | No body | `{}` | JSON `null` |
| --- | --- | --- | --- |
| `struct{}` or parameters alone | Skip binding | Skip binding | Skip binding |
| `cancelRequest` with strict JSON | 400 | Accepted | 400 |
| `removeRequest` | `Body == nil` | Non-nil if valid for `DeleteOptions` | 400 |

`body:"json"` accepts a value or a single pointer. `body:"json,optional"` requires a single pointer. Both use the same options and error mapping as JSON-only requests. With strict JSON, a `struct{}` field tagged `body:"json"` accepts only an empty object. A slice binds a top-level array. Use `jsontext.Value` from `encoding/json/jsontext` for raw JSON. The handler chooses how to interpret it.

A present body requires `Content-Type: application/json`. A whitespace-only body is invalid. For an optional stream of unknown length, immediate EOF means no body. An explicitly unsupported media type is rejected before reading the stream. With no media type, Kit waits for the first byte or EOF.

OpenAPI describes the field's underlying type and sets `requestBody.required` from the tag. The optional pointer indicates presence. A top-level JSON `null` is always invalid. `routes.JSONBody` only changes the documented contract.

### JSON limits and custom decoding

```go
api := routes.NewBlueprint()
api.JSONOptions(decoder.JSONOptions{
	DisallowUnknownFields: true,
	ValidateFields:        true,
	RejectNull:            true,
	MaxDepth:              12,
	MaxCollection:         100,
	MaxStringLength:       4096,
	MaxKeyLength:          128,
})
api.Post("/items", "Create item", createItem, routes.StrictJSON(false))
api.Post("/events", "Receive event", receiveEvent,
	routes.JSONOptions(decoder.JSONOptions{MaxDepth: 8}),
	routes.JSONDecoder(decodeEvent),
	routes.JSONBody(routes.SchemaOf[EventInput]("EventInput"), true),
)
```

`api.JSONOptions` and `routes.JSONOptions` replace all JSON settings, including zero values. Pass `decoder.JSONOptions{}` to clear inherited limits. A subsequent `StrictJSON` changes only unknown-field handling. The decoder is inherited independently. Negative limits panic when configuring the group or registering an endpoint and return a configuration error from `decoder.DecodeJSONBodyWithOptions`.

The built-in decoder counts the outer object or array as depth one. Each object and array has its own member or element limit. String values and keys have separate UTF-8 byte limits after unescaping. `RejectNull` applies everywhere, including ignored members and array elements. A typed body itself must always be non-null.

`ValidateFields` checks the presence of JSON members as each object closes, including objects in arrays and maps. Fields with `omitempty` or `omitzero` and fields promoted through embedded pointers are optional. Zero, `false` and empty strings are present values. Without `RejectNull`, pointers, interfaces and `jsontext.Value` accept null. Other fields and collection elements reject it. Types with custom decoding methods own their internal representation.

| Field | May be omitted | Accepts null with `ValidateFields` alone |
| --- | --- | --- |
| `Count int` | No | No |
| `Count int` with `omitzero` | Yes | No |
| `Name *string` | No | Yes |
| `Name *string` with `omitempty` | Yes | Yes |

The first missing field produces `InvalidJSON`. In a binding error mapper, use the JSON Pointer to locate it, including array indices and escaped map keys. For `/items/3/name`, `LastToken()` returns `name`.

```go
if field, ok := errors.AsType[*json.SemanticError](e); ok && errors.Is(field, decoder.ErrMissingField) {
	return routes.JSONError(400, map[string]string{"missing": string(field.JSONPointer)})
}
```

Default and strict-only decoding use JSON v2 directly. With extra limits, Kit checks incoming bytes during decoding and retains them for diagnostics. Valid requests with a zero destination and no custom decoding methods need one full JSON parse. Kit checks tokens before invoking custom decoding methods or updating a nonzero destination.

After binding fails, Kit checks only the bytes already received. A duplicate key or a limit violation in those bytes can take precedence over a type mismatch or unknown field. An error in a later upload chunk cannot override the rejection. String and key limits can reject an unfinished token as soon as the decoded bytes exceed the limit. Apply `middleware.LimitBody` to bound total bytes.

On HTTP/1.x keep-alive connections, Kit requests full duplex when it rejects an upload during routing, authentication, rate limiting, CAPTCHA verification, media type checks or typed binding. This lets `net/http` send the response before draining the remaining body. Response writer wrappers must support `EnableFullDuplex` or expose the underlying writer through `Unwrap` for this to work. `net/http` may still wait for more bytes within an unfinished HTTP/1.1 chunk. Set `http.Server.ReadTimeout` to bound the time spent reading a slow upload, including any drain after the response.

`api.JSONDecoder` and `routes.JSONDecoder` accept a `func(*http.Request, any, decoder.JSONOptions) error`. Kit checks parameters, body presence and media type before calling it. Decode exactly one value into the supplied destination and enforce the resolved options. The destination is a pointer to a body pointer. Leave the body pointer nil for JSON null. For a JSON-only request of type `T` or a `body` field of type `T` or `*T`, the destination is `**T`. Kit skips the decoder when an optional body is absent. Delegate to `decoder.DecodeJSONBodyWithOptions(r, dst, opts)` to retain built-in checks. Preserve cancellation and size errors when wrapping them.

OpenAPI infers required members even when `ValidateFields` is off. It applies `maxItems`, `maxProperties` and non-null constraints to inferred requests using the built-in decoder. An explicit `jsonschema:"nullable"` that conflicts with `ValidateFields` or `RejectNull` fails generation. Nesting depth and byte limits have no direct character-length equivalent. A replacement decoder owns its wire contract. Describe it with `JSONBody`, `JSONSchema` or `JSONSchemaAlias`. Documentation options do not change binding.

### Typed results

JSON v2 emits numeric zero and false with `omitempty` alone. For ordinary numeric and boolean fields, use `omitzero` to omit these values and make the response field optional.

Use `struct{}` for empty input or output. As a request type it skips parameter binding. As a response type it defaults to 204 with no body. Other results default to 200 JSON. OpenAPI reflects the same status and response body.

```go
type deleteRequest struct {
	ID int64 `path:"id"`
}

func deleteItem(ctx context.Context, req deleteRequest) (struct{}, error) {
	return struct{}{}, items.Delete(ctx, req.ID)
}

func logout(ctx context.Context, _ struct{}) (struct{}, error) {
	return struct{}{}, sessions.Logout(ctx)
}
```

```go
api.Post("/items", "Create item", createItem, routes.SuccessStatus(http.StatusCreated))
api.Delete("/items/{id}", "Delete item", deleteItem)
api.Post("/logout", "Log out", logout)
```

Use `routes.SuccessStatus` to set the default success status at registration. For example, `routes.SuccessStatus(http.StatusOK)` sends a `struct{}` result as the JSON object `{}` with status 200. Registration panics for a conflicting default response, a status outside 200–299, a default of 204 or 205 with a result other than `struct{}`, or use of `routes.SuccessStatus` on a raw HTTP handler. Additional responses can describe middleware behavior independently of the handler result. Typed registration and OpenAPI generation reject response bodies for 1xx (including `1XX`), 204, 205 and 304.

Use `routes.Error(status, code, message)` to set the HTTP status and public JSON fields for an application error.

```go
if errors.Is(err, ErrItemNotFound) {
	return itemResponse{}, routes.Error(http.StatusNotFound, "item_not_found", "Item not found")
}
```

Use `routes.JSONError` for a different public JSON body. For example, return `itemResponse{}, routes.JSONError(409, conflict{Detail: "Duplicate item", Result: item})` and declare `routes.JSONResponse(409, "Conflict", routes.SchemaOf[conflict](""))` on the endpoint. The body is sent as supplied, so include only public data.

Wrapping either error with `%w` preserves the status and body without exposing the wrapper's text. By default, ordinary errors, error statuses outside 400–599 and response encoding failures return 500 `internal_error`.

When the request context is canceled, return `ctx.Err()` or wrap it with `%w`. If both the context and the returned error indicate `context.Canceled`, Kit writes no response and discards pending headers and cookies. Canceling a child context alone still produces 500 if its error reaches the handler boundary. An explicit `routes.Error` or `routes.JSONError` takes precedence, and `context.DeadlineExceeded` keeps the default 500 unless mapped explicitly.

Typed JSON endpoints automatically declare `4XX` and `5XX` in OpenAPI using `response.ErrorResponse`. The `4XX` range covers the 404 above. To list it separately, add `routes.JSONResponse(http.StatusNotFound, "Item not found", routes.SchemaOf[response.ErrorResponse](""))`. Specific statuses take precedence over ranges. Documentation options do not change runtime responses.

For typed HEAD endpoints, OpenAPI keeps descriptions and headers but omits all response bodies, including explicitly declared ones.

### Application errors

```go
type Problem struct {
	Code      string `json:"code"`
	RequestID string `json:"request_id"`
}

api := routes.NewBlueprint()
api.Use(middleware.RequestID)
api.ErrorSchema(routes.SchemaOf[Problem]("Problem"))
api.MapError(func(r *http.Request, err error) error {
	id := middleware.RequestIDFromContext(r.Context())
	if errors.Is(err, ErrConflict) {
		return routes.JSONError(409, Problem{"conflict", id})
	}
	return routes.JSONError(500, Problem{"internal_error", id})
})
```

Use `routes.MapError` and `routes.ErrorSchema` for endpoint overrides. Explicit HTTP errors keep their status and body. The mapper receives other handler errors and `*routes.EncodingError` when a result or error body fails to encode. Inspect the cause with `errors.AsType`. Returning nil or an unrecognized error sends the built-in 500. If encoding the replacement for an encoding failure also fails, Kit sends its fixed 500 directly. An error after the response has been committed cannot be remapped.

The schema applies to automatic `4XX`, `5XX`, 400, 413, 415 and 500 declarations where present. Explicit declarations take precedence. It only affects documentation. For a uniform envelope, also configure the binding mapper below and any middleware or authentication handlers that write responses directly.

### Request binding errors

Set a Blueprint default with `api.MapBindingError` and override it on a typed endpoint with `routes.MapBindingError`. `Include` and `Add` preserve a route’s existing mapper. Return `routes.Error` or `routes.JSONError` to customize the response or `nil` for the built-in response. To reuse the default mapper, call it explicitly as shown below.

```go
mapBindingError := func(_ *http.Request, f routes.BindingError) error {
	if f.Kind == routes.InvalidParameter && f.Source == routes.SourcePath && f.Name == "id" {
		return routes.Error(422, "invalid_id", "Invalid item ID")
	}
	return nil
}
api := routes.NewBlueprint()
api.MapBindingError(mapBindingError)
api.Patch("/tenants/{tenant}/items/{id}", "Rename item", rename,
	routes.Use(middleware.LimitBody(1<<20)),
	routes.MapBindingError(func(r *http.Request, f routes.BindingError) error {
		if f.Kind == routes.InvalidJSON {
			return routes.Error(400, "bad_payload", "Invalid request body")
		}
		return mapBindingError(r, f)
	}),
)
```

`BindingError` implements `error`. Use `errors.Is` or `errors.AsType` to inspect the cause. `Err` may be nil or contain sensitive input. `Name` is empty for a malformed query string or body error. `Source` uses `BindingSource` and OpenAPI `Parameter.In` uses `ParameterLocation`.

For `InvalidJSON`, check `*jsontext.SyntacticError`, `json.ErrUnknownName` (JSON v2), or `decoder.ErrNull`, `ErrMaxDepth`, `ErrMaxCollection`, `ErrMaxStringLength` and `ErrMaxKeyLength`. The latter five also match `decoder.ErrInvalidJSON`. A missing body detected before decoding has a nil cause. Both `*http.MaxBytesError` and `decoder.ErrBodyTooLarge` produce `BodyTooLarge`.

| `Kind` | `Source` | Built-in response |
|---|---|---|
| `InvalidQuery` | `SourceQuery` | 400 `invalid_query` |
| `MissingParameter`, `RepeatedParameter` | `SourceQuery`, `SourceHeader` | 400 `invalid_parameter` |
| `InvalidParameter` (conversion failed or value out of range) | `SourcePath`, `SourceQuery`, `SourceHeader` | 400 `invalid_parameter` |
| `InvalidJSON` (including a missing required body or top-level null) | `SourceBody` | 400 `invalid_json` |
| `UnsupportedMediaType` | `SourceBody` | 415 `unsupported_media_type` |
| `BodyTooLarge` | `SourceBody` | 413 `body_too_large` |

Binding stops at the first failure and skips the endpoint. When query fields are present, the query string is parsed first. Parameters follow struct field order, then the body is checked for presence and media type before decoding under the configured size limit. Responses sent earlier by middleware or authentication bypass this callback.

Each parameter is checked against its bounds as soon as it is parsed. A range violation sets `BindingError.Err` to `strconv.ErrRange`. In the example above, `id=0` fails before the binder reads the body, so even malformed JSON yields `422 invalid_id`. Without `min:"1"`, zero is a valid integer and malformed JSON yields `400 bad_payload`. The mapper cannot change the order of checks. If decoding returns a cancellation error on a canceled request, Kit skips the mapper and writes no response.

### HTTP request and response access

Use `routes.HTTP(ctx).SetStatus` to select a final status for one request. An update can return 200 with the updated item, 409 with the current item, or 204 without a body.

```go
type putRequest struct {
	ID   int64    `path:"id"`
	Body itemBody `body:"json"`
}

func putItem(ctx context.Context, req putRequest) (itemResponse, error) {
	h := routes.HTTP(ctx)
	item, changed, err := items.Put(ctx, req.ID, req.Body)
	if errors.Is(err, ErrConflict) {
		h.SetStatus(http.StatusConflict)
		return item, nil
	}
	if err != nil {
		return itemResponse{}, err
	}
	if !changed {
		h.SetStatus(http.StatusNoContent)
	}
	return item, nil
}
```

Here `items.Put` returns the current item on conflict. Returning `routes.Error(409, ...)` instead would send the standard `code` and `message` fields. OpenAPI keeps the registered default. Declare alternative responses explicitly so the 409 schema takes precedence over `4XX`.

```go
api.Put("/items/{id}", "Update item", putItem,
	routes.OperationID("updateItem"),
	routes.JSONResponse(http.StatusConflict, "Current item", routes.SchemaOf[itemResponse]("")),
	routes.EmptyResponse(http.StatusNoContent, "No changes"),
)
```

`routes.JSONResponse` replaces the declaration for the same status. If several paths can return 500, describe all applicable bodies, including any fallback `response.ErrorResponse`.

- `h.Request` is the request after middleware. Binding has already consumed any declared JSON body.
- `h.SetStatus(code)` accepts 200–599 and panics otherwise. The last call wins. A nil error sends the result as JSON even for 4xx or 5xx. For 204, 205 and 304, any result type is allowed and the value is discarded without encoding. HEAD follows GET encoding and error handling, with the HTTP server omitting the body.
- `h.Header()` and `h.SetCookie(cookie)` stage headers and cookies for the selected response, including redirects and bodyless responses. Matching middleware headers are replaced, except that `Set-Cookie` values append. For a redirect, set `Location` explicitly.
- A handler error or JSON encoding failure discards the pending headers, cookies and status while preserving headers already set by middleware.

`routes.HTTP(ctx)` returns `*routes.HTTPState`. Use the handler’s context or a derived context and access this state synchronously during the call. A context without this state causes a panic. Middleware and raw handlers use their HTTP arguments directly.

### WebSocket

`WebSocket` binds the parameters of an HTTP/1.1 GET handshake. Use `struct{}` when there are no parameters.

```go
type joinRequest struct {
	RoomID int64   `path:"roomID" min:"1"`
	Cursor *uint64 `query:"cursor"`
	Client string  `header:"X-Client,required"`
}

api.WebSocket("/rooms/{roomID}", "Join a room",
	func(w http.ResponseWriter, r *http.Request, req joinRequest) {
		joinRoom(w, r, req.RoomID, req.Cursor, req.Client)
	},
	routes.OperationID("joinRoom"),
)
```

Route middleware and authentication run before parameter binding. The same path, query and header rules as `Get` apply. A binding failure skips the handler and uses `api.MapBindingError` or `routes.MapBindingError`. Request body declarations, JSON decoder options and `SuccessStatus` panic at registration.

The handler receives the original HTTP writer and request from the middleware chain, including for ordinary GET requests. Check access and origin, then use your WebSocket library to validate the handshake and upgrade the connection. Kit writes nothing after calling the handler. The application owns message limits, cancellation and connection closure. [http.Server.Shutdown](https://pkg.go.dev/net/http#Server.Shutdown) does not close or wait for hijacked connections.

`ResolvedResponses` and OpenAPI infer a bodyless 101 with `Connection`, `Upgrade` and `Sec-WebSocket-Accept` headers, plus a 400 binding error when the model binds parameters. Use `routes.Respond` to override a response or document other handshake errors.

### Native HTTP handlers

For streaming or direct control of the response, register an `http.Handler` on the same blueprint.

```go
api.Add(routes.Route{
	Method:  http.MethodGet,
	Path:    "/events",
	Handler: http.HandlerFunc(streamEvents),
})
```

Read path parameters with `r.PathValue(name)`. Declare endpoint path parameters explicitly for OpenAPI. Wildcard routes are unsupported by OpenAPI generation.

`Blueprint.Routes()` and `RoutesAt()` return independent copies. Mounting captures the typed configuration. Applying `routes.SuccessStatus` or `routes.MapBindingError` to a copy leaves the original Blueprint and mounted handlers unchanged. Application closures and middleware still own their state.

`Route.Responses` holds only explicit declarations. Use `responses, err := route.ResolvedResponses()` for a complete copy. Typed routes fill in missing success and error responses and omit all bodies for HEAD. Finish configuration before passing the same list to mounting and OpenAPI generation. Both reject body declarations that conflict with the default success status.

Build and mount Blueprints at startup, then leave routes and middleware configuration unchanged while serving. The same Blueprint can be mounted under different prefixes with independent parameter bindings. Pass required values explicitly to asynchronous tasks; do not access chi's route context or keep using `ResponseWriter` after routing returns.

`AuthPublic`, `AuthOptional`, and `AuthRequired` are exported as route metadata. `Mount` also guards `AuthRequired` routes at runtime, so auth middleware must mark successful requests with `routes.WithAuthenticated`.

## Application Authentication

Authentication middleware can use application-owned sessions and principals or the optional `auth/http` and `auth/rbac/http` packages. The application owns resource authorization and session lifecycle.

Supply a standard middleware and mark the request only after the application's authentication checks have succeeded:

```go
func authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := sessions.Authenticate(r)
		if err != nil {
			writeAuthError(w, r, err)
			return
		}
		ctx := withPrincipal(r.Context(), principal)
		next.ServeHTTP(w, r.WithContext(routes.WithAuthenticated(ctx)))
	})
}

api := routes.NewBlueprint()
api.Auth(routes.AuthRequired)
api.Use(authenticate)
api.Get("/account", "Current account", accountHandler)
err := routes.MountWithOptions(router, "", api.RoutesAt("/api"), routes.MountOptions{
	Unauthorized: http.HandlerFunc(writeUnauthorized),
})
```

Here `sessions`, `withPrincipal`, and the response handlers belong to the application. `MountOptions.Unauthorized` handles required routes reached without an authentication marker. It cannot continue to the endpoint or override a response already written by authentication middleware. Nil uses the default JSON 401 response.

`AuthPublic` and `AuthOptional` do not remove attached middleware. Mount login endpoints separately or use a public blueprint without required-auth middleware. `AuthRequired` proves authentication only; resource authorization stays with the application. OpenAPI security metadata must describe the actual cookie/header/Bearer scheme independently.

## Route Slices

```go
routes.Mount(r, "/api", []routes.Route{
	{
		Method:      http.MethodGet,
		Path:        "/status",
		Summary:     "Get status",
		OperationID: "getStatus",
		Auth:        routes.AuthPublic,
		Responses: map[string]routes.Response{
			"200": {
				Description: "Status",
				Content: routes.Content{
					"application/json": routes.SchemaOf[statusResponse]("Status"),
				},
			},
		},
		Handler: http.HandlerFunc(status),
	},
})
```

## OpenAPI 3.1

The optional `tools/openapi` package generates deterministic, validated OpenAPI 3.1 JSON from final route metadata. It does not validate HTTP requests or responses at runtime.

```go
spec, err := openapi.Generate(routeList, openapi.Options{
	Title:   "Updater API",
	Version: "1.0.0",
})
```

Each operation requires an explicit, globally unique `OperationID` and at least one response. `Blueprint` infers parameters, JSON request bodies, success and error responses from tags and handler signatures. `default` only affects binding. Add security and other responses through route options. Named `SchemaOf` values become stable components.

Explicit names take precedence. If automatic names collide, the generator adds parent directories until the names differ, such as `users.id.Result` and `orders.id.Result`. When a loose request shares a struct with a closed model, the generated request component gets an `.Input` suffix. Types unaffected by the policy, such as collections of scalars, still share a component.

Each explicit name must describe a single schema. The generator ignores object key order when comparing definitions and preserves number literals, so `1` and `1.0` are distinct. For different request and response constraints, use `routes.SchemaOf[Item]("ItemInput")` and `routes.SchemaOf[Item]("Item")` respectively. Distinct local types with the same package path and type name also need separate names.

For inferred `path`, `query` and `header` parameters, OpenAPI follows the type used for binding. A named `uint64` encoded as a JSON string is still an integer parameter. Its `min` and `max` tags apply only to that parameter. JSON schema methods still apply to request and response bodies and to explicitly declared schemas.

JSON v2 encodes `[N]byte` as a Base64 string by default. OpenAPI uses `type: string` with `contentEncoding: base64` for this encoding. For a custom codec, describe the JSON representation with `JSONSchemaAlias()` or supply the complete schema with `JSONSchema() *jsonschema.Schema`. Use `JSONSchemaExtend(*jsonschema.Schema)` to customize an inferred schema.

A custom schema with its own `$id` keeps its local `$defs` and `$dynamicRef` values. The OpenAPI loader resolves fragment-only `$ref` values against the whole document, so generation rejects them inside these schemas. Inline the referenced schema or use document-level components without a separate `$id`.

Presence and nullability are independent. A plain `Name *string` is required and nullable. With `omitempty` or `omitzero` the field is optional. The request still allows null unless prohibited by policy. On output, `omitempty` omits JSON null and `omitzero` omits a nil pointer. With `**string,omitzero` a non-nil outer pointer can still encode a nil inner pointer as null. An explicit `jsonschema:"nullable"` allows null. If `JSONSchemaProperty(name string) any` returns a non-nil value, its type determines the property schema. For embedded fields, this method belongs to the struct that declares the field. Distinct input constraints can produce separate named components.

Binding and OpenAPI follow Go's JSON v2 field selection. Use `json:",embed"` to flatten a named field. Go 1.27 ignores `inline`, so a named field tagged `json:",inline"` stays nested. A nil embedded pointer can omit the entire group. To customize the flattened schema, implement `JSONSchemaExtend` on the containing object.

Use `JSONSchemaAlias() any` to describe the encoded type, including when nested. Alias chains must terminate. Cycles and untyped nil aliases cause generation to fail. For example, a quantity encoded as a decimal string can return `""`. If custom encoding changes which fields appear, describe the resulting object with an alias.

```go
type Quantity uint64

func (q Quantity) MarshalJSON() ([]byte, error) {
	return json.Marshal(strconv.FormatUint(uint64(q), 10))
}

func (Quantity) JSONSchemaAlias() any { return "" }
```

The method describes the schema type and does not change JSON encoding or perform runtime validation. Validate generated schemas against real encoded payloads, especially for custom marshalers.

Response headers are declared on `routes.Response.Headers` and can use named schemas:

```go
routes.Respond("204", routes.Response{
	Description: "Completed",
	Headers: map[string]routes.Header{
		"X-Request-ID": {Required: true, Schema: routes.SchemaOf[string]("")},
	},
})
```

Header names must be valid HTTP tokens and unique ignoring case. Declare `Content-Type` through `Response.Content`, not `Headers`. Header declarations describe the contract; handlers remain responsible for writing the actual headers.

Feed the resulting JSON to an OpenAPI 3.1-compatible TypeScript type and client generator. Use `routes.ExportJSON` or `routes.ExportMarkdown` for compact route summaries.

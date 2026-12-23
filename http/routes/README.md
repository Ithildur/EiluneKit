# http/routes

`http/routes` keeps route metadata next to handlers and builds a standard HTTP handler backed by `chi`.

## Usage

Use `routes.Blueprint` to declare and compose endpoints, then pass the final route list to `routes.NewHandler`. `routes.Route` also accepts arbitrary `http.Handler` values. Apply `routes.WithPrefix` to each route slice, append the results in order and use `routes.Mount` to register them on an existing chi router.

`Blueprint` methods take `path`, `summary`, a handler function or method value, then route options.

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

Put request-boundary policies in `HandlerOptions.Middleware`. For an API-only policy, the application middleware should match `/api` or the `/api/` prefix before applying cache headers or `LimitBody`. `DefaultMiddleware` and `IncludeMiddleware` wrap endpoints only and do not cover routing failures. Body limits apply when reading; they do not pre-read a body or automatically replace 404/405 with 413.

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
type renameRequest struct {
	Tenant string `path:"tenant"`
	ID     int64  `path:"id"`
	Notify bool   `query:"notify" default:"true"`
	Trace  string `header:"X-Trace,required"`
	Name   string `json:"name"`
}

type itemResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func rename(ctx context.Context, req renameRequest) (itemResponse, error) {
	return items.Rename(ctx, req.Tenant, req.ID, req.Name, req.Notify, req.Trace)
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

The application supplies `items`. A `PATCH /tenants/acme/items/42?notify=false` request with `X-Trace`, `Content-Type: application/json` and `{"name":"kit"}` passes `ID=42`, `Tenant="acme"` and `Notify=false` to the handler.

- The compiler checks the function signature. Registration parses tags and defaults and panics for non-struct requests, conflicting or missing sources, or unsupported parameter types. Only exported fields can declare input bindings. Give each exported field one source or skip it with `json:"-"`.
- Registration checks JSON field names for conflicts in request and response structs, including nested structs. Types with a custom decoder skip this check so registration never calls application decoders. Exclude unexported embedded fields with `json:"-"`. A custom decoder on the request type requires a JSON-only model. For mixed inputs, put the decoder on a named body field.
- Mounting matches `path` tags by name against the full path, including dynamic prefixes and `*`. Names must be unique. Field order does not matter and the 15-argument limit does not apply.
- `path`, `query` and `header` accept strings, booleans, signed and unsigned decimal integers (except `uintptr`), finite floats and `uuid.UUID`. Query and header parameters accept a single value. Missing values use the zero value or `default`. Use `,required` to require presence and omit the default.
- Header names must be valid HTTP tokens. `header:"Host"` reads `Request.Host`. Registration rejects `header` tags for the OpenAPI reserved names `Accept`, `Authorization` and `Content-Type`. Read these from `routes.HTTP(ctx).Request.Header` or in middleware.
- JSON requests and responses must specify duration units. Registration rejects bare `time.Duration` values. Use an integer such as `TimeoutMS int64` or a type with custom JSON encoding or decoding.
- Any `json` field requires a non-null `application/json` body. Field names are case-sensitive, unknown fields are ignored and omitted fields retain zero values. The body cannot overwrite other sources. Set a size limit with `LimitBody` as needed.
- JSON-only requests decode directly into the request type. Parameter binding and mixed requests use reflection to assign fields by cached index. By default, invalid parameters or JSON return 400, exceeding a configured body limit returns 413 and unsupported media types return 415.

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
api.Post("/items", "Create item", createItem, routes.Status(http.StatusCreated))
api.Delete("/items/{id}", "Delete item", deleteItem)
api.Post("/logout", "Log out", logout)
```

Use `routes.Status` to set the default success status at registration. For example, `routes.Status(http.StatusOK)` sends a `struct{}` result as the JSON object `{}` with status 200. Registration panics for a conflicting default response, a status outside 200–299, a default of 204 or 205 with a result other than `struct{}`, or use of `routes.Status` on a legacy handler. Additional responses can describe middleware behavior independently of the handler result. Typed registration and OpenAPI generation reject response bodies for 1xx (including `1XX`), 204, 205 and 304.

Use `routes.Error(status, code, message)` to set the HTTP status and public JSON fields for an application error.

```go
if errors.Is(err, ErrItemNotFound) {
	return itemResponse{}, routes.Error(http.StatusNotFound, "item_not_found", "Item not found")
}
```

Wrapping with `%w` preserves the status, `code` and `message` without exposing the wrapper's text. Ordinary errors, error statuses outside 400–599 and response encoding failures return 500 `internal_error`.

Typed endpoints automatically declare `4XX` and `5XX` in OpenAPI using `response.ErrorResponse`. The `4XX` range covers the 404 above. To list it separately, add `routes.JSONResponse(http.StatusNotFound, "Item not found", routes.SchemaOf[response.ErrorResponse](""))`. Specific statuses take precedence over ranges. Documentation options do not change runtime responses.

For typed HEAD endpoints, OpenAPI keeps descriptions and headers but omits all response bodies, including explicitly declared ones.

### Request binding errors

Set a Blueprint default with `DefaultBindingErrorMapper` and override it on a typed endpoint with `MapBindingError`. `Include` and `Add` preserve a route’s existing mapper. Return `routes.Error` to customize the response or `nil` for the built-in response. To reuse the default mapper, call it explicitly as shown below.

```go
mapBindingError := func(_ *http.Request, f routes.BindingFailure) error {
	if f.Kind == routes.InvalidParameter && f.Source == routes.ParameterPath && f.Name == "id" {
		return routes.Error(422, "invalid_id", "Invalid item ID")
	}
	return nil
}
api := routes.NewBlueprint(routes.DefaultBindingErrorMapper(mapBindingError))
api.Patch("/tenants/{tenant}/items/{id}", "Rename item", rename,
	routes.Use(middleware.LimitBody(1<<20)),
	routes.MapBindingError(func(r *http.Request, f routes.BindingFailure) error {
		if f.Kind == routes.InvalidJSON {
			return routes.Error(400, "bad_payload", "Invalid request body")
		}
		return mapBindingError(r, f)
	}),
)
```

`BindingJSON` identifies a JSON body and is invalid for OpenAPI `Parameter.In`. `BindingFailure.Err` holds the underlying error when available and may contain sensitive input. `Name` is empty for a malformed query string or a body error.

| `Kind` | `Source` | Built-in response |
|---|---|---|
| `InvalidQuery` | `ParameterQuery` | 400 `invalid_query` |
| `MissingParameter`, `RepeatedParameter` | `ParameterQuery`, `ParameterHeader` | 400 `invalid_parameter` |
| `InvalidParameter` (conversion failed) | `ParameterPath`, `ParameterQuery`, `ParameterHeader` | 400 `invalid_parameter` |
| `InvalidJSON` (including a missing or null body) | `BindingJSON` | 400 `invalid_json` |
| `UnsupportedMediaType` | `BindingJSON` | 415 `unsupported_media_type` |
| `BodyTooLarge` | `BindingJSON` | 413 `body_too_large` |

Binding stops at the first failure and skips the endpoint. When query fields are present, the query string is parsed first. Parameters follow struct field order, then the body is checked for presence and media type before decoding under the configured size limit. Responses sent earlier by middleware or authentication bypass this callback.

The handler checks business rules such as `id > 0` after binding succeeds. For an integer path parameter, `0` binds successfully. If the JSON body is malformed, the endpoint returns `400 invalid_json` by default (`400 bad_payload` in the example above). `MapBindingError` cannot change the order of checks. If the ID must be checked before reading the body, use a raw `Route.Handler` to control that order.

### HTTP request and response access

Use `routes.HTTP(ctx).SetStatus` to select a final status for one request. An update can return 200 with the updated item, 409 with the current item, or 204 without a body.

```go
type putRequest struct {
	ID   int64  `path:"id"`
	Name string `json:"name"`
}

func putItem(ctx context.Context, req putRequest) (itemResponse, error) {
	h := routes.HTTP(ctx)
	item, changed, err := items.Put(ctx, req)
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

`routes.JSONResponse` replaces the declaration for the same status. If both the handler and Kit can return 500, the schema must cover both the handler's result and Kit's `response.ErrorResponse` for encoding failures.

- `h.Request` is the request after middleware. Binding has already consumed any declared JSON body.
- `h.SetStatus(code)` accepts 200–599 and panics otherwise. The last call wins. A nil error sends the result as JSON even for 4xx or 5xx. For 204, 205 and 304, any result type is allowed and the value is discarded without encoding. HEAD follows GET encoding and error handling, with the HTTP server omitting the body.
- `h.Header()` and `h.SetCookie(cookie)` stage headers and cookies for the selected response, including redirects and bodyless responses. Matching middleware headers are replaced, except that `Set-Cookie` values append. For a redirect, set `Location` explicitly.
- A handler error or JSON encoding failure discards the pending headers, cookies and status while preserving headers already set by middleware.

Pass the handler's `ctx` or a context derived from it. Access HTTP state synchronously during the handler call. Passing a context without this state panics. Middleware, raw `Route.Handler` values and legacy handlers use their HTTP arguments directly.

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

`NewBlueprintLegacy()`, `BlueprintLegacy`, its handler registration methods and the `routes.HandlerFunc` constraint are deprecated. Existing handlers can still receive up to 15 positional strings in final path order, including prefixes and `*`. Named parameters default to required strings unless overridden with `routes.Parameters`. Both builders support `Include`.

`Blueprint.Routes()` and `RoutesAt()` return owned `[]routes.Route` copies. Applying `routes.Status` or `routes.MapBindingError` to a copy leaves the original unchanged. Changing the status replaces the inferred success response and keeps explicitly declared responses. Pass the same final route list to mounting and contract generation. For HTTP handlers, dynamic prefix parameters default to required strings unless explicitly declared.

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

api := routes.NewBlueprint(
	routes.DefaultAuth(routes.AuthRequired),
	routes.DefaultMiddleware(authenticate),
)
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

JSON v2 encodes `[N]byte` as a Base64 string by default. OpenAPI uses `type: string` with `contentEncoding: base64` for this encoding. For a custom codec, describe the JSON representation with `JSONSchemaAlias()` or supply the complete schema with `JSONSchema() *jsonschema.Schema`. Use `JSONSchemaExtend(*jsonschema.Schema)` to customize an inferred schema.

Pointer types allow JSON `null`. A field such as `Name *string` can be required and still allow `null`. Use `omitempty` or `omitzero` to make the field optional. An explicit `jsonschema:"nullable"` also allows `null`. If `JSONSchemaProperty(name string) any` returns a non-nil value, its type determines the property schema, including nullability. For embedded fields, this method belongs to the struct that declares the field.

Use `JSONSchemaAlias() any` to describe the encoded type, including when nested. For example, a quantity encoded as a decimal string can return `""`. The schema generator may handle `json:",embed"`, shadowed fields or nil embedded pointers differently from JSON v2. For a fixed set of fields, return a flat struct matching the JSON object.

```go
type Item struct {
	Info Details `json:",embed"`
	Name string  `json:"name"`
}

type Details struct {
	ID int64 `json:"id"`
}

func (Item) JSONSchemaAlias() any {
	return struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}{}
}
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

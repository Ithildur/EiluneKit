# Changelog

## v0.6.0-beta.5 - Unreleased

### Breaking

- `routes.NewHandler` now calls `NotFound` (404 by default) when an unregistered HTTP method targets a missing path. `MethodNotAllowed` (405 by default) runs only when at least one method matches the path and is listed in `Allow`.
- The built-in passkey endpoints now use typed request binding. A top-level JSON `null` still returns HTTP 400. Its error code is now `invalid_json`, replacing `invalid_operation` for `POST /passkey` and `invalid_name` for `PATCH /passkeys/{id}`.
- Regenerate OpenAPI clients for models that use `inline` or combine `embed` with other options. Field validation and OpenAPI now follow Go 1.27 JSON v2. Use `json:",embed"` to flatten a named field. Go ignores `inline`, so `json:",inline"` keeps the field nested and `json:",inline,embed"` flattens it.
- `openapi.Generate` now reports invalid JSON v2 field tags on manually declared struct schemas. For example, remove `omitzero` from `json:",embed,omitzero"`.

### Fixed

- On HTTP/1.x keep-alive connections, routing, authentication, rate limiting, CAPTCHA and JSON media type checks can now reject a stalled upload before reading the remaining body. Response writer wrappers must support `EnableFullDuplex` or `Unwrap`.
- Text logs use Go's default formatting for errors. A typed nil error such as `(*os.PathError)(nil)` prints as `<nil>` without interrupting logging or panic recovery.
- OpenAPI request and response schemas for maps with signed integer keys now accept negative keys such as `"-1"`.

## v0.6.0-beta.4 - 2027-01-01

Typed routes can now [bind a whole JSON value](http/routes/README.md#binding-the-whole-json-body) and distinguish a missing body from `{}`. This beta also changes [Blueprint configuration](http/routes/README.md#usage) and the [refresh token rotation contract](auth/http/README.md#contracts).

If you are upgrading from v0.5.x, review the [beta.1 migration notes](#v060-beta1---2026-12-23), [beta.2 changes](#v060-beta2---2026-12-29) and [beta.3 changes](#v060-beta3---2026-12-31) as well.

### Breaking

#### Typed request models

- Registration now panics if a request mixes top-level JSON members with `path`, `query`, `header` or `body` fields. Move the JSON members into a payload type `T` and tag a `Body T` field with `body:"json"`. For example, handlers read `req.Body.Name` while clients keep sending `{"name":"kit"}`. JSON-only request structs still work unchanged.
- The top-level `body` tag is reserved. Remove or rename unrelated uses before registering typed routes.
- Custom JSON decoders now receive `**T` for mixed requests. Update destination type assertions and regenerate OpenAPI clients if naming the payload changes component references.

#### Blueprint configuration

`routes.NewBlueprint()` no longer takes options. Replace `routes.BlueprintOption` lists with method calls on the group. For example, create `api := routes.NewBlueprint()` and call `api.Tags("api")`. Endpoint options such as `routes.Tags("users")` are unchanged.

| Removed constructor option | Blueprint method |
|---|---|
| `routes.DefaultTags` | `api.Tags` |
| `routes.DefaultMiddleware` | `api.Use` |
| `routes.DefaultAuth` | `api.Auth` |
| `routes.DefaultJSONOptions` | `api.JSONOptions` |
| `routes.DefaultStrictJSON` | `api.StrictJSON` |
| `routes.DefaultJSONDecoder` | `api.JSONDecoder` |
| `routes.DefaultBindingErrorMapper` | `api.MapBindingError` |
| `routes.DefaultErrorMapper` | `api.MapError` |
| `routes.DefaultErrorSchema` | `api.ErrorSchema` |

- When you copy, mount or export routes, group settings apply to all endpoints, including those registered earlier. Existing copies and mounted handlers keep their settings. `api.Auth` fills in missing authentication requirements, while `routes.IncludeAuth` overrides explicit requirements for that inclusion.
- `parent.Include(prefix, child)` now takes a `*routes.Blueprint` and copies the child's current routes and settings. For a custom provider, use `parent.Add(provider.RoutesAt(prefix)...)`. To apply include options, add those routes to a child Blueprint and include it with an empty prefix.

#### Refresh token managers

- On `jwt.Manager`, replace `RotateRefreshTokens(ctx, token)` with `RotateRefreshTokensIf(ctx, token, nil)`. If you implement `auth.TokenManager`, rename the method and add a third parameter, `allow func(subject string) (bool, error)`.
- Cookie sessions pass nil to skip only the additional subject check. Managers must still validate the token and rotate the active session atomically. RBAC continues to supply a callback.

### Added

- Use `body:"json"` to require a complete JSON value, including a top-level array or a raw `jsontext.Value`. To require exactly `{}`, tag a `struct{}` field with `body:"json"` and enable `routes.StrictJSON(true)`. A request model of `struct{}` alone skips body binding.
- Use `body:"json,optional"` on a `*T` field. An absent body leaves the field nil and skips the decoder. A present body requires `Content-Type: application/json`. Both required and optional bodies reject top-level `null`.
- OpenAPI infers the payload schema and `requestBody.required` from the body field. An optional body can be omitted without allowing a top-level JSON `null`.

## v0.6.0-beta.3 - 2026-12-31

Typed routes now support [JSON validation and custom decoders](http/routes/README.md#json-limits-and-custom-decoding), [application error mapping](http/routes/README.md#application-errors) and [WebSocket handshake parameters](http/routes/README.md#websocket).

If you are upgrading from v0.5.x, first review the [beta.1 migration notes](#v060-beta1---2026-12-23) and [beta.2 changes](#v060-beta2---2026-12-29).

### Breaking

- Use keyed `decoder.JSONOptions` literals such as `decoder.JSONOptions{DisallowUnknownFields: true}`. All new validation rules are opt-in.
- `Route.Responses` contains only explicit declarations. Use `route.ResolvedResponses()` to include inferred success and error responses. `routes.DefaultErrorSchema` and `routes.ErrorSchema` customize automatic error documentation only. Explicit declarations take precedence.
- The `InvalidJSON` error for a typed `null` body now wraps `decoder.ErrNull`. A missing body detected before decoding still has a nil cause.
- Binding `Accept`, `Authorization` or `Content-Type` no longer panics at registration. OpenAPI still rejects these header parameters. For documented routes, read them from the request and declare media types or security schemes separately.
- Regenerate OpenAPI clients. A `*string` field with `omitempty` or `omitzero` can accept `null` on input and omits nil on output. Ordinary numeric and boolean response fields with `omitempty` alone are required under JSON v2. Use `omitzero` to omit zero values.
- Request and response schemas can now differ even in strict mode. Use distinct component names when their definitions differ. For named fields tagged `json:",embed"`, move object-wide `JSONSchemaExtend` hooks to the containing struct. Keep `JSONSchemaProperty` on the declaring type.

### Added

- Set `routes.DefaultJSONOptions` on a Blueprint. Child blueprints inherit it. `routes.JSONOptions` replaces all inherited options on an endpoint. `StrictJSON` and `DefaultStrictJSON` change only unknown-field handling.
- `ValidateFields` checks required members and rejects `null` for non-nullable fields and collection elements. Match `decoder.ErrMissingField` and read `JSONPointer` from `*json.SemanticError` to locate the missing member.
- `RejectNull` forbids `null` anywhere. `MaxDepth` limits nesting and `MaxCollection` caps each array or object. `MaxStringLength` and `MaxKeyLength` count UTF-8 bytes after unescaping. Each limit has a distinct binding error cause.
- Custom decoders set with `routes.DefaultJSONDecoder` or `routes.JSONDecoder` receive the resolved options and must enforce them. Describe their input with `routes.JSONBody`, `JSONSchema` or `JSONSchemaAlias`.
- `routes.DefaultErrorMapper` and `routes.MapError` handle application errors and JSON encoding failures (`*routes.EncodingError`). Explicit `routes.Error` and `routes.JSONError` responses take precedence. Binding errors keep their own mapper.
- `Blueprint.WebSocket` binds path, query and header parameters before calling `func(http.ResponseWriter, *http.Request, Req)`. Kit documents the HTTP 101 response. The application handles the upgrade and owns the connection.

### Changed

- With extra checks enabled, the built-in decoder validates incoming bytes during binding. For a zero-valued destination without custom decoding methods, it performs one full parse on success and clears partial results on failure. Later upload chunks cannot override a known binding error. String and key limits can reject a value before its closing quote arrives.
- OpenAPI applies null restrictions to inferred requests and maps `MaxCollection` to `maxItems` and `maxProperties`. Conflicting `jsonschema:"nullable"` declarations fail generation. Depth and byte limits remain runtime checks.

### Fixed

- On HTTP/1.x keep-alive connections, typed routes can return 400, 413 or 415 before a slow upload finishes when the response writer supports full duplex.
- OpenAPI respects field shadowing, preserves explicit keys matching embedded Go field names and allows fields promoted through nil pointers to be omitted.
- OpenAPI preserves the literal `-` key in `json:"-,omitempty"` and still ignores `json:"-"`.
- OpenAPI applies inferred null and collection limits to `jsontext.Value` request fields and separates input and output schemas for raw JSON aliases.

## v0.6.0-beta.2 - 2026-12-29

### Breaking

- OpenAPI generation rejects fragment-only `$ref` values inside a custom schema with its own `$id`. The loader could otherwise resolve them against an unrelated global component. Use document-level components or inline the referenced schema.
- OpenAPI compares same-named components using their JSON definitions. Different number spellings such as `1` and `1.0`, or an omitted field versus an explicit empty list such as `required: []`, now conflict. Emit the same definition or give the components distinct names.
- OpenAPI now allows additional properties in inferred JSON requests that ignore unknown fields. Use `routes.DefaultStrictJSON(true)` to reject them. If a loose request and a closed response used the same explicit component name, generation fails until you give the two schemas distinct names such as `ItemInput` and `Item`. Regenerate clients for shared models and automatically disambiguated names.
- Distinct local types with identical package paths and type names now require explicit names even when their schemas match. Set distinct names with `routes.SchemaOf` or reuse one type.

### Added

- Use `routes.DefaultStrictJSON` and `routes.StrictJSON` to control unknown JSON fields on typed endpoints. Strict binding reports `InvalidJSON` through the existing binding error mapper.
- Query and header parameters accept single pointers to supported scalars and UUIDs. An omitted optional parameter without a default stays nil. Each request owns its pointer values.
- Return `routes.JSONError(status, body)` from a typed handler or binding error mapper to send a custom JSON error. Declare its schema separately with `routes.JSONResponse`.

### Fixed

- OpenAPI preserves local `$defs` and `$dynamicRef` values in custom schemas that declare their own `$id`.
- OpenAPI preserves large integers in JSON schemas and leaves literal `$ref` fields in enum values, defaults, constants and examples unchanged.
- OpenAPI distinguishes automatically named components from packages with the same directory name, including types nested in a single model. Explicit names take precedence.
- OpenAPI describes JSON v2 fallback maps tagged `json:",embed"` through `additionalProperties` using the map value schema.

## v0.6.0-beta.1 - 2026-12-23

### Breaking

#### Upgrading from v0.5.x

- `routes.BlueprintLegacy`, `NewBlueprintLegacy` and the `routes.HandlerFunc` constraint have been removed. Use `routes.NewBlueprint()` with `func(context.Context, Req) (Resp, error)` and named `path` fields. For direct HTTP access, use `Blueprint.Add` with `Route.Handler` and read path values with `r.PathValue(name)`.
- Replace `routes.Status` with `routes.SuccessStatus` for the default 2xx response. Use `routes.HTTP(ctx).SetStatus` for a per-request override, including 3xx–5xx responses. A custom route option must preserve the typed handler. Use `routes.Use` to wrap it with middleware. When upgrading from v0.5.0 or v0.5.1, also check the [v0.5.2 response changes](#v052---2026-12-23).
- Replace `BindingFailure` and `BindingFailureKind` with `BindingError` and `BindingErrorKind`. Keep using `DefaultBindingErrorMapper` and `MapBindingError`. Compare `BindingError.Source` with `SourcePath`, `SourceQuery`, `SourceHeader` or `SourceBody`. The body source string changes from `"json"` to `"body"`. OpenAPI parameters still use `ParameterLocation`.
- `Route.Responses` holds declarations and default errors. Use `responses, err := route.ResolvedResponses()` to include the inferred success response and omit bodies on typed HEAD responses. Mounting and OpenAPI generation reject conflicting body declarations on edited typed routes.
- Undeclared named prefix parameters now default to required strings, including on typed routes. Bind them with `path` tags for conversion or validation. Named endpoint parameters read outside the request model must be declared with `routes.Parameters`.
- Top-level `min` and `max` tags now constrain numeric path, query and header parameters before body decoding. Registration panics for unsupported fields, invalid or reversed bounds and explicit defaults outside the range. Remove unrelated tags and use keyed `routes.Parameter` literals.
- Inferred parameter schemas use the underlying scalar type even when a named type defines JSON schema hooks. Move numeric bounds to `min` and `max` and regenerate clients. JSON bodies and explicit schemas retain their hooks.
- Password login and RBAC refresh and logout now reject a JSON `null` body with `400 invalid_json` before field validation. Built-in authentication routes use typed error mappings and include `4XX` and `5XX` defaults in OpenAPI. A parent Blueprint’s binding mapper now applies to these typed request bodies.
- The default refresh cookie path includes the actual mount prefix and dynamic path values. Set `RefreshCookiePath` if a proxy rewrites the public path. Clear old cookies at their original paths when changing scope.
- Typed handlers and built-in authentication skip the response when both the request and the returned error indicate cancellation. This also covers JSON decoding, bearer validation and CAPTCHA verification. A canceled child alone retains the endpoint's error mapping. Explicit HTTP errors and deadlines retain their own handling.
- Redis session commands that return or wrap `context.Canceled` now propagate cancellation through JWT. Check `errors.Is(err, context.Canceled)` separately from `ErrStoreUnavailable`. Redis timeouts and backend failures still report store unavailability.
- Failed compensation after authentication events is logged at ERROR even if the request was canceled. Configure `authhttp.Options.Logger` or `rbac.ServiceOptions.Logger` to override `slog.Default()` for these failures. Use keyed `rbac.ServiceOptions` literals.
- `middleware.AccessLog` records a normal canceled return without a final response or hijack at INFO with `status: 0` and `canceled: true`. Update `Skip` callbacks and log filters to distinguish these from panics (`aborted: true`).

#### Additional changes for v0.4.6 users

- Replace `routes.Router` and `NewRouter` with `Blueprint.Include` or combine `routes.WithPrefix` results and pass the final slice to `routes.NewHandler` or `routes.Mount`. Convert positional path arguments as described above. See the [Blueprint examples](http/routes/README.md#blueprint).
- `response.WriteJSON` and `WriteJSONError` skip encoding for 1xx, 204, 205 and 304. Omit content for those responses in OpenAPI. Send a final status separately after informational responses. Use valid HTTP header names in parameter declarations.
- Regenerate clients for pointer nullability, Base64 strings for default-encoded byte arrays and UUID strings. These schema changes preserve the JSON payloads.
- RBAC password login requires `persistence`. Send `"persistent"` for the former default or `"session"` for a session-only login. Read `access_expires_at` instead of `expires_at` in RBAC password login, passkey login and refresh responses. Cookie authentication still returns `expires_at`.
- Implement `rbac.TokenManager.RotateRefreshTokensIf` in place of separate refresh validation and rotation. Call `allow(subject)` synchronously once after validation and rotate only on approval while the token remains valid.
- Custom `store.SessionStore.RotateRefresh` implementations must check session expiry, owner, user version and the previous refresh ID atomically. Keep Redis and application clocks synchronized. Handle errors from `redissession.New` and `NewWithLimit` for nil clients, missing `ContextTimeoutEnabled` or negative limits.
- Use `auth.NewStaticPassword`, `auth.ValidateStaticPassword` and `auth.VerifyCredential` in place of the removed `auth/http` wrappers. Import lockout types, constructors, capacity policies and `LockedError` from `auth` instead of `auth/rbac`.
- Session cookie writers accept any value with `Header() http.Header`. Direct calls still work. Wrap callbacks that require the old `http.ResponseWriter` signature. Replace the removed `logging` attribute constructors with their `log/slog` equivalents.

### Added

- Numeric parameters support independent, inclusive `min` and `max` bounds. `Parameter.Bounds()` returns the declared values and OpenAPI emits exact integer limits. Use `errors.Is(err, strconv.ErrRange)` on a `BindingError` to identify range errors.
- `routes.HTTP(ctx)` returns an exported `*routes.HTTPState`. Set pending headers, cookies and a final status from 200 through 599. Dynamic 204, 205 and 304 discard the result. Declare additional JSON or empty responses explicitly.
- `authhttp.RateLimitOptions.WithClientIPDefaults` copies login rate-limit settings and fills missing trusted proxies and client IP headers.

### Fixed

- Changing a typed route's success status or binding mapper no longer reconfigures previously mounted handlers.
- OpenAPI generation detects cyclic `JSONSchemaAlias` chains and reports the affected operation.
- Password login and passkey ceremonies declare an explicit OpenAPI 429 response only when their built-in limiter is enabled.

## v0.5.2 - 2026-12-23

### Breaking

- `routes.HTTP(ctx).SetStatus` now accepts 300–599 in addition to 2xx. Returning a nil error sends the typed result with pending headers and cookies even for 4xx and 5xx. Use `routes.Error` for the standard error payload or declare a custom payload with `routes.JSONResponse`.
- Dynamic 204 and 205 responses no longer require a `struct{}` result. Like 304, they discard the result without encoding it. Registration defaults set with `routes.Status` are unchanged.
- Typed route registration now panics if a 1xx (including `1XX`) or 304 response declares a body. `openapi.Generate` rejects bodies on 1xx, 204, 205 and 304 for all routes, including raw and legacy handlers. Use `routes.EmptyResponse` for individual statuses or omit `Content` from `routes.Response` for `1XX`.
- `response.WriteJSON` and `response.WriteJSONError` now skip encoding and body writes for 1xx, 204, 205 and 304. After an informational response such as 103, send the final response separately.

## v0.5.1 - 2026-12-23

### Added

- Typed Blueprint endpoints can customize binding errors with `routes.DefaultBindingErrorMapper` and per-route `routes.MapBindingError`. Return `routes.Error` to set the status, code and message, or `nil` to keep the built-in response.

### Changed

- Updated `github.com/klauspost/compress` from v1.20.5 to v1.21.0.

### Fixed

- Applying `routes.Status` to a copy of a typed route before mounting now updates both its HTTP success status and its OpenAPI response without changing the original route.

### Deprecated

- The `routes.HandlerFunc` constraint and the `Handle`, `Get`, `Post`, `Put`, `Patch` and `Delete` methods of `routes.BlueprintLegacy` are deprecated. Use `routes.Blueprint` for typed handlers or `routes.Route.Handler` for direct HTTP access.

## v0.5.0 - 2026-12-20

### Breaking

- `routes.NewBlueprint()` now accepts `func(context.Context, Req) (Resp, error)` handlers. To keep HTTP handlers with positional path arguments, use `routes.NewBlueprintLegacy()` and change their explicit `*routes.Blueprint` references to `*routes.BlueprintLegacy`. Both builders can include children implementing `RoutesAt(string) []routes.Route`.
- `routes.Router` and `routes.NewRouter` have been removed. Append `routes.WithPrefix` results in order and pass the slice to `routes.Mount`, `routes.NewHandler`, `routes.ExportJSON` or `routes.ExportMarkdown`. Use `routes.WithPrefix("", batch)` to copy routes with complete paths.
- `openapi.Generate` rejects invalid HTTP header parameter names on all routes. Use valid tokens such as `X-Trace` in place of `X Trace`.
- Regenerate OpenAPI clients that treat default-encoded `[N]byte` or `uuid.UUID` as integer arrays. Their schemas now describe Base64 strings and UUID strings respectively. Explicit JSON schemas take precedence. The JSON payloads are unchanged.
- RBAC password login requires `persistence`. Send `"persistent"` to retain the previous default or `"session"` for a session-only login. Missing, empty or unsupported values return `400 invalid_persistence`.
- RBAC password login, passkey login and refresh responses no longer include `expires_at`. Read `access_expires_at` for the same timestamp. The `refresh_expires_at` field and cookie-based `auth/http` responses are unchanged.
- Custom `rbac.TokenManager` implementations must provide `RotateRefreshTokensIf` in place of separate `ValidateRefreshToken` and `RotateRefreshTokens` calls. Validate the token, call `allow(subject)` synchronously once, and rotate only on approval while the token remains valid. The built-in `jwt.Manager` supports both RBAC and the existing cookie API.
- Custom `store.SessionStore` implementations must check session expiry, owner, user version and the previous refresh ID atomically in `RotateRefresh`. Redis checks `expires_at` against server time even if the key still exists. Keep application and Redis clocks synchronized.
- `redissession.New` and `NewWithLimit` now return `(*Store, error)`. Handle construction errors for nil clients and clients without `ContextTimeoutEnabled`. Negative limits now return an error instead of panicking.
- Use `auth.NewStaticPassword`, `auth.ValidateStaticPassword` and `auth.VerifyCredential` in place of the removed `auth/http` wrappers.
- Import `Lockout`, `MemoryLockout`, `MemoryLockoutOptions`, `NewMemoryLockout`, `LockedError`, `CapacityPolicy`, `AllowUntrackedKeys` and `RejectNewKeys` from `auth` instead of `auth/rbac`.
- `session.SetRefreshCookie`, `session.SetCSRFCookie` and `session.ClearCookie` now accept any writer with `Header() http.Header`, including `routes.HTTP(ctx)`. Direct calls with `http.ResponseWriter` still work. Wrap calls used as callbacks with the previous signature.
- Replace `logging.String`, `Int`, `Int64`, `Bool`, `Float64`, `Time` and `Any` with the corresponding `log/slog` constructors.

### Added

- Typed Blueprint endpoints bind `path`, `query`, `header` and `json` fields on request structs and infer OpenAPI parameters, request bodies and responses. Registration checks binding sources, header names and JSON field conflicts. See the [request model rules](http/routes/README.md#blueprint) for custom decoders, embedded fields and duration units.
- Typed endpoints return 200 JSON by default, or 204 without a body for `struct{}`. Set `routes.Status(http.StatusOK)` to return `{}` with 200. Status 204 or 205 requires a `struct{}` result. `routes.Status` sets the success status for HTTP and OpenAPI.
- Use `routes.HTTP(ctx)` to access the request and set headers, cookies or a per-request success status. Pending changes are discarded on handler or JSON encoding errors.
- Return `routes.Error(status, code, message)` for a public 4xx or 5xx JSON error. Wrapping with `%w` preserves the public response. OpenAPI includes `4XX` and `5XX` defaults, with specific status codes taking precedence.
- Typed HEAD endpoints use the same JSON encoding and error handling as GET. The HTTP server omits the body. OpenAPI retains descriptions and headers without response bodies.

### Deprecated

- `routes.NewBlueprintLegacy()` and `routes.BlueprintLegacy` support positional path arguments. Use `routes.NewBlueprint()` for new typed endpoints or `routes.Route.Handler` for direct HTTP access.

### Fixed

- OpenAPI 3.1 schemas allow `null` for pointers without making required fields optional or changing shared definitions. Explicit `jsonschema:"nullable"` uses `anyOf` and preserves constraints added by `JSONSchemaExtend()`. `JSONSchemaProperty()` applies to fields declared by its receiver.
- OpenAPI uses the type returned by `JSONSchemaAlias()` for field nullability and component identity. The alias and its wire type can share a component name.
- Ignored and shadowed embedded fields no longer affect OpenAPI nullability or cause typed routes to reject a hidden `time.Duration`.

## v0.4.6 - 2026-11-22

### Breaking

- pgx v5.12.0 adds `Tx` to `pgx.BatchResults`. Applications with custom implementations or mocks of that upstream interface must add the method.
- pgx v5.13.0 moves file-backed TLS client certificates configured through `sslcert` and `sslkey` out of `TLSConfig.Certificates` and reloads them on each TLS client certificate request. Use `pgconn.Config.Copy` to preserve automatic reloading when copying the connection configuration.

### Added

- Added optional `auth/passkey` WebAuthn registration, username-less login and credential management, with ML-DSA-44 preferred and ES256 accepted. Credentials retain their registered algorithm; this is not a hybrid signature or a guarantee of provider-specific post-quantum support.
- Both auth HTTP adapters accept `Options.Passkeys` and expose a single `/passkey` ceremony endpoint plus `/passkeys` management routes. Successful passkey login uses the existing cookie or RBAC token response and login events; existing password APIs, JWT and session formats remain unchanged. Plain auth login events use an empty username and the verified user ID for passkey login.
- Added single-use flow stores in memory (with a capacity limit) and Redis, an application-owned credential store contract, and browser/PostgreSQL examples. Credential deletion prevents future use without revoking established sessions.

### Changed

- Lowered the minimum Go version from 1.27.3 to 1.27. Use Go 1.27.4 or newer for production builds to include the standard library security fixes available at release time.
- Updated pgx to v5.13.0, klauspost/compress to v1.20.4, kin-openapi to v0.153.0, Goose to v3.30.1, CBOR to v2.10.0, and YAML v4 to its stable v4.0.0 release.
- Goose migrations with `ENVSUB ON` support more shell expansions. Goose v3.30.1 also builds with `interpolate` v0.2.0.

### Security

- pgx v5.12.0 fixes SQL injection in simple-protocol batches and enforces `require_auth` and `channel_binding=require` during connection startup. [GHSA-j38q-h3ph-jjpq](https://github.com/jackc/pgx/security/advisories/GHSA-j38q-h3ph-jjpq), [GHSA-95fj-3fxw-g62g](https://github.com/jackc/pgx/security/advisories/GHSA-95fj-3fxw-g62g)
- pgx v5.13.0 fixes a panic in `Rows.Values` on malformed server responses. [GHSA-w9rp-vfrh-q8vv](https://github.com/jackc/pgx/security/advisories/GHSA-w9rp-vfrh-q8vv)

## v0.4.5 - 2026-10-21

### Breaking

- Minimum Go version is now Go 1.27.3. Upgrade development and CI toolchains to Go 1.27.3 or newer.

### Added

- Added `captcha` clients for Cap Standalone, Cloudflare Turnstile and Google reCAPTCHA v2/v3, with bounded verification requests and provider-specific hostname, action and score checks.
- Added `captcha/http` middleware and optional `Options.Captcha` integration in both auth HTTP handlers. CAPTCHA is disabled by default; enabling it requires a verifier and protects login before credential authentication. Rejected tokens, invalid credentials for the CAPTCHA provider and upstream failures never bypass verification. Enabled login contracts declare the required `X-Captcha-Token` header and CAPTCHA failure responses.

### Changed

- Updated Chi to v5.5.0, httprate to v0.16.1, kin-openapi to v0.151.0, klauspost/compress to v1.20.3, Goose to v3.29.0, and go-redis to v9.23.0.

## v0.4.4 - 2026-10-05

### Breaking

- Built-in memory and Redis session stores now default to 255 unexpired sessions per user. New sessions at capacity return `store.ErrSessionLimitReached`; both auth HTTP adapters expose the normal `401 unauthorized` / `invalid credentials` response. Existing sessions remain usable, including for users already above the limit. To retain unlimited sessions, use `store.NewMemoryStoreWithLimit(0)` or `redissession.NewWithLimit(client, opts, 0)`. Redis writers sharing a namespace must use the same policy; older or unlimited writers can bypass it during a mixed rollout. Stored formats are unchanged; custom `SessionStore` implementations retain their own capacity policy.
- Both auth HTTP adapters return `401 unauthorized` / `invalid credentials` for locked logins instead of `429 login_locked`. Capacity rejection uses the same response; independent request rate limits still return 429.
- RBAC HTTP login now defaults to five requests per minute per client IP prefix (IPv4 /24, IPv6 /40). Configure `Options.RateLimit` to adjust it, or set `Disabled` when the application provides its own limiter.
- `MemoryLockout.RecordFailure` returns `ErrLockoutCapacity` when a new record cannot fit after expiration cleanup. Existing unexpired records are no longer evicted. Direct callers must handle the capacity error; HTTP adapters conceal it as a normal credential rejection.
- Client IP header precedence is now `X-Forwarded-For`, `X-Real-IP`, `Forwarded`, `True-Client-IP`, then `CF-Connecting-IP`. Deployments sending competing headers can resolve a different client IP. To preserve the previous order, explicitly configure `Forwarded`, `X-Forwarded-For`, `True-Client-IP`, `CF-Connecting-IP`, `X-Real-IP` through `clientip.Options.Headers` or the corresponding HTTP options.

### Added

- `store.NewMemoryStoreWithLimit` and `redissession.NewWithLimit` accept a per-user session limit directly in application code. Zero disables the limit, positive values set the maximum, and negative values panic at construction. Capacity checks and creation are atomic; expired sessions do not consume slots.
- `MemoryLockoutOptions.CapacityPolicy` selects `AllowUntrackedKeys` (default) or `RejectNewKeys`. The former permits verification of unknown keys at capacity; the latter rejects them before verification. Both preserve active locks and the configured record limit.
- Client IP header selection is configurable through `clientip.Options.Headers`, `middleware.RateLimitKeyOptions.Headers`, and auth HTTP `ClientIPHeaders` options. Nil uses the default order, a non-nil empty list disables forwarded IP headers, and a non-empty list replaces the default selection. Login rate limits inherit the handler's header selection unless explicitly overridden.

### Changed

- Updated `gorm.io/driver/postgres` from v1.6.2 to v1.6.3.

### Security

- Capacity pressure no longer deletes active login locks or unexpired failure counts. HTTP credential, lockout, and capacity rejections share the same status, body, and headers. Timing is not equalized; strict capacity policy can reject otherwise valid credentials.
- Authentication rejects user IDs with surrounding whitespace instead of silently changing the authenticated identity. JWT session operations and token subjects follow the same rule; applications must provide non-empty IDs without surrounding whitespace.
- `gorm.Connect` hides SQL query parameter values in its default logger, including after `db.Debug()`, while preserving query diagnostics. Explicit `Config.Logger` implementations retain their own parameter policy.
- Text logging escapes non-printable characters in messages and quotes unsafe attribute keys, including group names, to prevent forged log records and fields.

## v0.4.3 - 2026-09-18

### Breaking

- `logging.Helper.Debug`, `Info`, `Warn`, `Error`, and `Enabled` now require a non-nil context as their first argument. Pass the request context, or `context.Background()` for startup logs. No parallel context-free methods are retained.
- `dbtypes.PQArray` is now a function instead of an assignable variable. Existing calls keep the same signature and pq array conversion behavior; remove assignments to `dbtypes.PQArray` or move custom conversion into application code.
- `redis.NewClient` enables context deadlines for network I/O. Operations can now time out before the configured socket timeout; supply a context deadline that covers the intended operation. Externally created clients passed to `auth/store/redissession` must enable `ContextTimeoutEnabled` for store deadlines to take effect.
- `pgx.NewPool` applies `Config.ConnectTimeout` to each connection attempt, with a five-second default for non-positive values. Set a longer timeout explicitly when needed.
- Active login lockouts retain their original expiration across failure-window resets and repeated failures. Custom `Lockout.RecordFailure` implementations must preserve and report active locks. RBAC login with empty credentials returns `429` while locked and retains its credential short-circuit.

### Added

- Blueprint handlers with injected path arguments infer missing named path parameter metadata as required strings for OpenAPI generation. Explicit metadata takes precedence; standard HTTP handlers still require explicit endpoint path parameter metadata.

### Fixed

- `logging.Helper` passes the caller's context to log filtering and output, reports the application call site, and does not append errors into the caller's attribute slice.
- `logging.Options.AddSource` now includes `source=file:line` in text output as well as source metadata in JSON output. Output is unchanged when the option is disabled.
- JSON logging only applies the configured timestamp format to root-level time-valued `time` attributes; other attributes named `time` no longer cause a panic or receive unintended formatting.
- Text logging preserves the group associated with each bound attribute when later calls to `WithGroup` add nested groups.
- `auth/store.MemoryStore` rechecks expired sessions under the write lock before deleting them, preserving concurrently replaced active sessions.
- Redis user-session cleanup preserves sessions created after its snapshot, their index entries, and the remaining index TTL.
- Redis global session cleanup preserves index entries for surviving concurrent sessions. Stale index entries remain until session listing prunes them or the index TTL expires; cleanup does not provide an atomic cutoff for concurrent logins.
- Redis session cleanup treats namespace prefixes literally, including Redis glob metacharacters, without changing stored keys.
- Postgres DSN construction accepts IPv6 hosts with or without brackets, including scoped addresses.
- Client IP extraction accepts bracketed IPv6 addresses with ports in trusted `Forwarded` headers.

## v0.4.2 - 2026-09-15

### Breaking

- Removed `middleware.NotFoundHandler`, `MethodNotAllowedResponder`, and `AllowedMethodsForRoute`. Applications own API-prefix selection and error responses: inject handlers through `routes.HandlerOptions.NotFound` and `MethodNotAllowed`. `routes.NewHandler` sets `Allow` from matching registered methods, including custom methods, before invoking the 405 handler. Direct chi integrations must own their failure handlers and allowed-method policy.
- `middleware.RequireJSONBody` rejects malformed media-type parameters with 415 instead of ignoring them. Send a valid `application/json` media type with optional valid parameters.

### Added

- `response.NotFound`, `MethodNotAllowed`, `Unauthorized`, and `InternalServerError` return optional JSON error handlers for explicit injection. Applications can replace individual handlers or add business error handlers using `WriteJSONError` without global registration.
- `routes.NewHandler` and `routes.HandlerOptions` build a complete HTTP handler from final route paths, with ordered request-wide middleware and injectable 404, 405, and authentication failure responses. Middleware also covers unmatched requests and empty route tables; 405 callbacks receive `Allow` derived from matching registered methods.
- Optional `middleware.RequestID`, `RequestIDFromContext`, `Recover`, `CORS`, and `Compress` provide request correlation, configurable panic logging and responses, explicit cross-origin permissions, and streaming gzip compression. No middleware is installed automatically.

### Fixed

- `middleware.AccessLog` records requests that exit through panic, including `http.ErrAbortHandler`, at error level with `aborted: true`. Records preserve the observed final status or use `0` when none was observed; `Skip` and `MinLevel` still apply. Normal response records and panic propagation are unchanged.
- `middleware.AccessLog` and `Recover` preserve the underlying `ReadFrom` transfer path once the response has started, including static file responses, while allowing recovery after an empty copy before headers.
- `middleware.Recover` clears the pending `Content-Length` before invoking a custom panic response so it can write a complete replacement body.
- `middleware.RequireJSONBody` accepts whitespace before media-type parameters and keeps a direct path for `application/json`.
- SPA history fallback applies only to missing paths. Filesystem permission and I/O errors use the file server's error response instead of serving the index page.

## v0.4.1 - 2026-09-15

### Breaking

- Non-empty endpoint paths and route prefixes require a single leading slash. Prefixes cannot end with a slash; surrounding whitespace is rejected. Use `Get("/users", ...)` with `MountAt(router, "/api")`, and `""` for no prefix. Invalid formatting causes Blueprint declaration/composition methods to panic and mount/export functions to return errors.
- Route composition, mounting, summary exports, and OpenAPI generation reject empty final paths. An empty endpoint requires a non-empty prefix; declare `"/"` for the HTTP root. Under `"/api"`, endpoint `""` matches `/api` and `"/"` matches `/api/`; declare both to serve both URLs.
- Prefixed mounts register on the supplied chi router and use its 404/405 handlers. Applications relying on subrouter inspection or prefix catch-all dispatch must create chi subrouters explicitly.
- `auth/http.Options.BasePath` and `auth/rbac/http.Options.BasePath` are `*string` route prefixes. Use `new("/api/auth")` for a custom prefix, `nil` for the default `"/auth"`, or `new("")` for the root. Invalid prefixes are rejected at construction. Default refresh cookie paths remain absolute.
- Injected path parameters use `Request.PathValue`, including explicitly empty values. Middleware must update them with `SetPathValue`; modifying only `chi.RouteContext` does not update injected values.
- All nil Blueprint handler functions panic with `routes: nil handler function`.
- Kit route mounts panic on duplicate method/path registrations, inconsistent names at a shared parameter branch, and catch-all conflicts in the batch or the router's `Routes()` snapshot. Remove duplicate registrations, use consistent parameter names, and separate catch-all routes from their descendants. Validation completes before the batch is registered; duplicates no longer return an error or overwrite an existing handler. Checks run only on Kit mounts and do not cover chi's hidden `Mount` forwarding aliases.

### Added

- Blueprint handler functions accept up to 15 dynamic string path parameters, including dynamic mount and include prefixes.

### Changed

- Reduced allocations in parameterized route dispatch, Blueprint inclusion, access logging, and allowed-method detection.
- Retracted `v0.4.0`; use `v0.4.1`.

### Fixed

- Dynamic string handlers bind terminal catch-all values in paths such as `/files*`, including an empty match.

## v0.4.0 - 2026-09-15

Retracted; use v0.4.1.

## v0.3.1 - 2026-09-14

### Breaking

- `routes.Response` has a new optional `Headers` field. Callers using positional composite literals must switch to keyed fields. Existing keyed literals and default behavior are unchanged.
- pgx `Rows` now requires `TypeMap() *pgtype.Map`; custom implementations and mocks must add it.
- pgx connection-string parsing now follows libpq more closely: URI query `+` is literal, repeated parameters use the last value, and keyword/value backslashes require escaping. On Unix, default credential and TLS file locations now use `$HOME`.
- pgx date/time codecs reject invalid or out-of-range values. Text `timestamptz` decoding now uses `time.Local` or the configured `ScanLocation`, which can change serialized offsets without changing the instant. Set `ScanLocation` to `time.UTC` for a fixed zone. Numeric infinities now serialize as JSON strings `"Infinity"` and `"-Infinity"` instead of zero. See the [pgx v5.11.0 migration details](https://github.com/jackc/pgx/releases/tag/v5.11.0).

### Added

- Added `routes.MountWithOptions` with an application-owned unauthorized handler. Custom authentication middleware continues to use `routes.WithAuthenticated` without adopting Kit token managers, JWT claims, or principals. Existing mount functions retain the default JSON 401 guard.
- Added `routes.Response.Headers` and `routes.Header` for OpenAPI response header contracts, with case-insensitive duplicate detection and named schema support.

### Changed

- Updated Goose from v3.27.3 to v3.28.0.
- Updated pgx from v5.10.0 to v5.11.0, including Go 1.27 `database/sql` support for directly scanning PostgreSQL arrays and ranges.

### Fixed

- GORM connection initialization now uses the caller's context for its connection check, avoids the automatic context-free ping, and closes the SQL pool on verification failure.

### Security

- pgx now rejects NUL bytes in startup parameters and improves password redaction in connection-string errors. Redaction of malformed connection strings remains best effort.

## v0.3.0 - 2026-09-13

### Breaking

- Minimum Go version is now Go 1.27.1.
- `Blueprint.Get`, `Post`, `Put`, `Patch`, `Delete`, and `Handle` now accept handler functions directly through Go 1.27 generic methods constrained by `routes.HandlerFunc`. Replace `routes.Func(fn)` with `fn`; arbitrary `http.Handler` values must be added through a lower-level `routes.Route`. The `routes.Func` and `routes.Handler` adapters were removed.
- HTTP JSON handling now uses `encoding/json/v2`. Struct field matching is case-sensitive; ordinary nil slices and maps encode as `[]` and `{}`; `response.WriteJSON` does not append a newline or escape HTML characters by default; and map key order is unspecified.
- JSON v2 also changes application-defined payloads: `omitempty` no longer omits numeric zero or `false` (use `omitzero` for those fields), byte arrays encode as base64 strings, and custom marshal methods are called consistently, including on map keys. `time.Duration` has no default JSON representation; use an explicit wire type or custom marshaler. Review request and response types against the [JSON v2 contract](https://pkg.go.dev/encoding/json/v2).
- JSON decoder error details and wrapped standard-library error types now follow JSON v2. Match `decoder.ErrInvalidJSON` and `decoder.ErrBodyTooLarge` with `errors.Is` instead of matching error text or assuming JSON v1 error types.
- `routes.Route` now includes operation, parameter, body, response, and security metadata. Callers using positional composite literals must switch to keyed fields.
- Replaced `routes.ExportOpenAPI`, `routes.OpenAPIOptions`, and `Blueprint.ExportOpenAPI` with `tools/openapi.Generate`. The output moves from OpenAPI 3.0 to 3.1.1; generation requires a title, version, explicit unique operation IDs, and at least one response per operation. Pass routes with their final mount prefixes, using `Blueprint.RoutesAt` where appropriate, and update downstream generators to support OpenAPI 3.1.

### Added

- Added explicit route contracts for operation IDs, parameters, request bodies, status-specific responses, JSON schemas, and security schemes.
- Added optional `tools/openapi.Generate` output for validated OpenAPI 3.1.1 JSON, including chi path-parameter normalization and deterministic components. Route contracts describe the API; mounting does not perform runtime schema validation.
- Added `Blueprint.RoutesAt` so mounting and OpenAPI generation can consume the same final prefixed route set.
- Added complete generated contracts for the built-in `auth/http` and `auth/rbac/http` routes.

### Changed

- Chi route regular expressions are normalized out of OpenAPI paths and are not inferred as JSON Schema `pattern` constraints. Parameter constraints must be declared explicitly in route contract schemas.
- `routes.WithPrefix` now normalizes route paths and adds dynamic prefix parameters as required string path metadata unless they are declared explicitly.

### Security

- JSON request decoding now rejects duplicate object names and invalid UTF-8 by default.
- `routes.Mount` now rejects unsupported non-empty authentication requirements instead of mounting them without an authentication guard.

### Known issues

- Go 1.27.1 HTTP/1 clients can deadlock when reading and closing the same response body concurrently during automatic draining ([Go #81404](https://github.com/golang/go/issues/81404)). EiluneKit does not itself issue HTTP client requests; applications using this pattern must account for the upstream defect.
- Go 1.27.1 JSON decoding can return an overflow error after storing infinity in the destination ([Go #81062](https://github.com/golang/go/issues/81062)). This also affects the public JSON body decoder. Discard decoded results after an error; built-in auth handlers return immediately on decoding errors.
- Go 1.27.1 JSON v1 unexpectedly invokes `MarshalText` for string-kind map keys ([Go #81355](https://github.com/golang/go/issues/81355)). This can affect application or dependency code using custom key types. JSON v2 intentionally invokes these methods.

## v0.2.9 - 2026-08-17

### Breaking

- Minimum Go version is now Go 1.25.13 to pick up standard-library fixes for GO-2026-5856, GO-2026-5972, GO-2026-6088, and GO-2026-6090.
- Updated go-redis to v9.22.0. Redis clients that leave `ReadTimeout` or `WriteTimeout` unset now use 5 seconds instead of 3 seconds; the default retry backoff changed from 8ms–512ms to 10ms–1s, and TCP keep-alive now uses a 30-second idle time, a 5-second interval, and 3 probes.
- `(*redis.Client).WaitAOF` now returns `*redis.IntSliceCmd` instead of `*redis.IntCmd`; callers that name or assume the old result type must update.

### Added

- Documented opt-in go-redis Automatic Pipelining, including its context, retry, and lifecycle constraints.

### Changed

- Redis-backed session listing now reads session hashes in one pipeline instead of issuing one network round trip per session.

### Fixed

- GORM PostgreSQL translated errors now preserve the original PostgreSQL error in the error chain.

### Security

- Updated Goose and its transitive dependencies to incorporate upstream security fixes.

## v0.2.8 - 2026-08-16

### Added

- Added `migration.RunTo` for upgrade tests and maintenance workflows that need to migrate through a historical version ceiling without exposing Goose's provider.

## v0.2.7 - 2026-08-16

### Added

- Added `postgres/migration` for explicit Goose-backed PostgreSQL migrations, session advisory locking, application-owned SQL and Go migration sources, and startup checks for pending or newer schemas.

### Fixed

- Fixed session deletion for auth routes mounted below dynamic path parameters.

## v0.2.6 - 2026-06-19

### Breaking

- Login lockout now fails fast instead of silently bypassing tracking. Empty keys return `auth.ErrLockoutKeyRequired` / `rbac.ErrLockoutKeyRequired`; nil `*auth.MemoryLockout` receivers return `auth.ErrLockoutMissing`.

### Added

- Added reusable auth login lockout primitives and optional `auth/http` failed-login lockout.

### Security

- Bounded in-memory login lockout key storage and stopped RBAC HTTP login lockout keys from retaining raw usernames.

## v0.2.5 - 2026-06-19

### Added

- Added shared `auth.Principal` context helpers for authenticated users and API tokens.
- Added `auth/rbac` for multi-user auth with user status validation, role policy hooks, default in-memory login lockout, audit hooks, and opaque API token contracts.
- Added `auth/rbac/http` JSON bearer routes for login, refresh, logout, current principal, role middleware, and scope middleware.

### Changed

- Retracted `v0.2.4`; use `v0.2.5`.

### Fixed

- Mapped JWT unauthorized errors from auth HTTP middleware to `401 Unauthorized` instead of a generic auth failure.

## v0.2.3 - 2026-06-17

### Breaking

- `routes.Func` now uses a typed handler signature set for functions with optional path parameters. Existing direct calls with `http.HandlerFunc` values continue to work, but callers that pass untyped `nil` or use `routes.Func` itself as a function value must update.

### Added

- Added `routes.Func` support for passing dynamic path values as trailing `string` handler arguments, including mounted and included route prefixes.

## v0.2.2 - 2026-06-16

### Breaking

- Minimum Go version is now Go 1.25.11 to pick up standard-library fixes for GO-2026-5037 and GO-2026-5039.

## v0.2.1 - 2026-06-12

### Breaking

- `auth.Tokens` now includes `UserID`. Callers using positional composite literals must add the new field, and code that serializes, reflects on, or otherwise depends on the exported struct shape will observe the additional user ID.
- `authhttp.Options` now includes `Events` and `Logger` for login lifecycle hooks. Callers using positional composite literals must add the new fields; keyed literals such as `authhttp.Options{LoginAuthenticator: ...}` continue to work.

### Added

- Added an auth HTTP login lifecycle hook for audit and other post-issue checks.
- Added optional auth HTTP logging for lifecycle hook failures.
- Added optional strict unknown-field rejection for JSON request body decoding.

## v0.2.0 - 2026-05-22

### Breaking

- Redis-backed auth session storage moved from `auth/store` to `auth/store/redissession`; callers now construct it with `redissession.New` and `redissession.Options`.
- Minimum Go version is now Go 1.25.10.

### Changed

- Root README auth examples now document the single-process memory store limits, static password username behavior, and required login `persistence` field.

## v0.1.9 - 2026-05-19

### Breaking

- Redis-backed auth sessions now use `sessions:` keys instead of `session:` keys. Existing refresh sessions stored with the old layout are not read by the new flow, so users may need to sign in again. Old keys expire by their existing TTL.

### Added

- Added auth session listing through `GET /auth/sessions`.
- Added stored session cleanup support for memory and Redis auth stores.
- Added OpenAPI 3.0 export for route metadata.
- Added CI checks for `go vet`, Staticcheck, race tests, and govulncheck.

### Changed

- Updated the documented Go requirement to Go 1.25.

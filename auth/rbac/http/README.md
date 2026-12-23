# auth/rbac/http

Set `Options.Passkeys` to enable WebAuthn registration, login and credential management with the existing RBAC token response and current user permissions. CAPTCHA applies only to password login. See [Passkeys](../../passkey/README.md).

`auth/rbac/http` adapts `auth/rbac.Service` to JSON bearer routes.

Use it for applications that need multiple users, role checks, scope checks, or opaque API tokens. `auth/rbac` owns the authentication flow; the application owns user storage, password hashing, role assignment, and token persistence.

`Options.Captcha` optionally protects login with `captchahttp.Options{Enabled: true, Verify: client.Verify}`. It defaults to disabled. When enabled, `X-Captcha-Token` is required; verification runs after rate limiting and Content-Type checks, before credential authentication. A missing verifier fails handler construction. Failed verification never falls back to an unprotected login and does not count as a password failure or create sessions. Refresh, logout and current-user routes remain unchanged. Enabled login contracts include the header and CAPTCHA error responses. See [CAPTCHA clients and HTTP integration](../../../captcha/README.md).

## Client session flow

Password login, refresh and logout use typed JSON binding. A missing, null or malformed body returns `400 invalid_json`.

If the request is canceled and authentication or bearer validation returns or wraps `context.Canceled`, no response is written. With a live request, a canceled child context still produces `500 auth_error` during password verification or `500 auth_event_error` in a login hook. [Failed revocations](../README.md) are logged independently.

The client sends and receives refresh tokens in JSON. The examples use the default paths and placeholder tokens.

### Login

```http
POST /auth/login HTTP/1.1
Content-Type: application/json

{"username":"alex","password":"local-demo","persistence":"session"}
```

Send `username`, `password` and `persistence`. Use `session` for `session_only: true` or `persistent` for `session_only: false`. A missing, empty or unsupported `persistence` value returns `400 invalid_persistence`.

Password login, passkey login and refresh all return `200` on success. The two RFC 3339 timestamps give the expiration times of the access and refresh tokens.

```json
{
  "access_token": "access-1",
  "refresh_token": "refresh-1",
  "access_expires_at": "2026-12-20T10:15:00Z",
  "refresh_expires_at": "2027-01-03T10:00:00Z",
  "session_only": true,
  "user": {
    "subject": "user-42",
    "username": "alex",
    "role": "operator",
    "scopes": ["vm:read"],
    "kind": "user"
  }
}
```

### Current principal

Send the access token to `/auth/me`. A successful request returns `200` and the current principal. Empty username, role and scope fields are omitted.

```http
GET /auth/me HTTP/1.1
Authorization: Bearer access-1
```

```json
{
  "user": {
    "subject": "user-42",
    "username": "alex",
    "role": "operator",
    "scopes": ["vm:read"],
    "kind": "user"
  }
}
```

### Refresh

```http
POST /auth/refresh HTTP/1.1
Content-Type: application/json

{"refresh_token":"refresh-1"}
```

On success, replace the stored token pair, expiration times and user details with the response values. The previous refresh token is now invalid. If the new refresh token is `refresh-2`, use that value for logout.

### Logout

```http
POST /auth/logout HTTP/1.1
Content-Type: application/json

{"refresh_token":"refresh-2"}
```

Successful logout returns `204` with an empty body. Discard the tokens for this session.

## Routing and OpenAPI

Mount and generate the contract from the same route values:

```go
routeList := authHandler.Routes()
if err := routes.Mount(r, "", routeList); err != nil {
	return err
}

spec, err := openapi.Generate(routeList, openapi.Options{
	Title:   "Application RBAC API",
	Version: "1.0.0",
})
if err != nil {
	return err
}
```

`Options.BasePath` is a `*string` route prefix: `nil` defaults to `"/auth"`, `new("")` selects the root, and `new("/api/auth")` selects `/api/auth`. Non-empty prefixes require a single leading slash; trailing slashes and surrounding whitespace are rejected.

## Recommended Stack

Login is rate-limited to five requests per minute per client IP prefix (IPv4 /24, IPv6 /40) by default. `Options.RateLimit` uses the same options as `auth/http`; set `Disabled` when an outer limiter owns this policy. Trusted proxies and client IP headers inherit from the handler unless overridden in the rate-limit options. Refresh and other endpoints do not use this login limiter. Password login and passkey ceremonies declare an explicit 429 in OpenAPI only when the limiter is enabled.

Credential, lockout, and capacity rejections all return the same `401 unauthorized` response with `invalid credentials`, without distinct response headers. Rate limiting independently returns `429 rate_limited`. Backend failures retain their normal error responses. Timing is not equalized, and `auth.RejectNewKeys` can reject valid credentials when full. See [lockout capacity policies](../README.md#service-setup).

Login lockout uses the client IP and a hash of the submitted username. Configure `Options.TrustedProxies` to accept forwarded client IPs and `Options.ClientIPHeaders` to select their priority. Nil uses `X-Forwarded-For`, `X-Real-IP`, `Forwarded`, `True-Client-IP`, then `CF-Connecting-IP`; `[]string{}` disables forwarded IP headers. A non-empty list replaces the defaults. Only list headers your trusted proxy sanitizes or sets. The handler copies these configuration slices at construction.

- `auth/rbac.Service` with application `UserStore` and `PasswordVerifier`
- `auth/jwt.Manager` with `auth/store/redissession` for multi-instance session state
- `auth.Lockout`; `auth/rbac.Service` defaults to in-memory lockout, so pass Redis or SQL-backed lockout for multi-instance deployments
- `auth/rbac.APITokenStore` when API tokens should authenticate through the same Bearer middleware
- `Options.RolePolicy` for role hierarchy, or the default exact-role policy for simple projects

Middleware helpers are available from `Handler.Middleware()` or `NewMiddleware`:

```go
authz := authHandler.Middleware()
r.Use(authz.RequireAuth())
r.With(authz.RequireRole("admin")).Get("/admin", adminHandler)
r.With(authz.RequireScope("vm:read")).Get("/vms", listVMs)
```

Configure role hierarchy with `Options.RolePolicy` or `NewMiddleware(service, policy)`.

Use `auth/http` instead for admin-only applications that only need one shared credential and cookie-backed refresh sessions.

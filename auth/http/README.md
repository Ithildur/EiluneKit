# auth/http

`auth/http` adapts `auth.Service` to `chi` routes, bearer middleware, cookies, and JSON responses. Import path: `github.com/Ithildur/EiluneKit/auth/http`; package name: `authhttp`.

This package is for the default session auth flow used by admin dashboards, internal control planes, and shared-secret applications. Login uses JSON credentials and refresh cookies.

Set `Options.Passkeys` to enable WebAuthn registration, login and credential management while retaining the existing cookies and login events. CAPTCHA applies only to password login. See [Passkeys](../passkey/README.md).

## CAPTCHA

`Options.Captcha` accepts `captchahttp.Options{Enabled: true, Verify: client.Verify}`. It defaults to disabled. When enabled, login requires `X-Captcha-Token` and verifies it after rate limiting and Content-Type checks, before credential authentication. Missing verification functions fail handler construction; rejected tokens, invalid provider credentials and upstream failures reject the request. CAPTCHA failures do not count as password failures or create sessions. Refresh, logout and session management are unchanged.

The enabled login contract includes the required header and CAPTCHA error responses. See [CAPTCHA clients and HTTP integration](../../captcha/README.md) for constructors, frontend submission and error semantics.

## Quick Start

```go
manager, err := authjwt.New(signingKey, authstore.NewMemoryStore())
if err != nil {
	return err
}

authHandler, err := authhttp.NewHandler(manager, authhttp.Options{
	LoginAuthenticator: authhttp.LoginAuthenticatorFunc(func(ctx context.Context, username, password string) (string, bool, error) {
		user, err := repo.FindByUsername(ctx, username)
		if err != nil {
			return "", false, err
		}
		if user == nil {
			return "", false, nil
		}

		computedHash := hashPassword(password, user.Salt)
		if !auth.VerifyCredential(user.PasswordHash, computedHash) {
			return "", false, nil
		}
		return user.ID, true, nil
	}),
})
if err != nil {
	return err
}

if err := authHandler.Register(r); err != nil {
	return err
}
```

`POST /auth/login` accepts `username`, `password`, and a required `persistence` field with `persistent` or `session`. `LoginAuthenticator` verifies the credentials; the handler returns an access token and sets refresh/CSRF cookies with matching persistence.

## Client session flow

Password login uses typed JSON binding. A missing, null or malformed body returns `400 invalid_json`.

If the request is canceled and the authentication callback returns or wraps `context.Canceled`, no response is written. With a live request, a canceled child context still produces `500 auth_error` in the authenticator or `500 auth_event_error` in the login hook. A failed login hook still triggers an attempt to revoke the issued session.

These examples use the default paths and cookie names with placeholder tokens. Static password authentication allows you to omit `username`. Use `session` for browser session cookies or `persistent` to keep cookies until the refresh token expires.

```http
POST /auth/login HTTP/1.1
Content-Type: application/json

{"username":"alex","password":"local-demo","persistence":"session"}
```

A successful login returns `200` and sets two cookies. The HttpOnly `refresh` cookie holds the refresh token. Scripts can read the `csrf` cookie, which matches `csrf_token` in the response.

```json
{
  "access_token": "access-1",
  "expires_at": "2026-12-20T10:15:00Z",
  "csrf_token": "csrf-1"
}
```

Send `Authorization: Bearer access-1` to protected endpoints. The access token expires at `expires_at`. For refresh and logout, the browser sends matching cookies automatically. Copy the current `csrf` value into `X-CSRF-Token`. Both requests have empty bodies.

```http
POST /auth/refresh HTTP/1.1
Cookie: refresh=refresh-1; csrf=csrf-1
X-CSRF-Token: csrf-1
```

A successful refresh returns `200` with the same response shape as login and rotates both cookies. Update the access token and expiry from the response. Use the new CSRF value on the next refresh or logout. A missing refresh cookie or failed CSRF check returns `401`.

```http
POST /auth/logout HTTP/1.1
Cookie: refresh=refresh-2; csrf=csrf-2
X-CSRF-Token: csrf-2
```

Successful logout returns `204`, revokes the session and clears both cookies. Discard any locally stored tokens.

### Outer route prefixes

The refresh cookie defaults to the matched authentication prefix, including outer mounts and dynamic values. For example, mount `BasePath: new("/tenants/{tenant}/auth")` under `/api`. A login at `/api/tenants/acme/auth/login` sets the refresh cookie path to `/api/tenants/acme/auth`. Login, refresh, logout and session revocation use the same rule.

Set `RefreshCookiePath` explicitly when a proxy strips a browser-visible prefix. For example, use `RefreshCookiePath: "/api/auth"` if the browser visits `/api/auth/refresh` and the application receives `/auth/refresh`. The CSRF cookie path is configured separately and defaults to `/`.

## Static Credential

For a fixed shared secret:

```go
staticAuth, err := auth.NewStaticPassword("dashboard-admin", adminPassword)
if err != nil {
	return err
}

authHandler, err := authhttp.NewHandler(manager, authhttp.Options{
	LoginAuthenticator: staticAuth,
})
if err != nil {
	return err
}
```

```go
if err := auth.ValidateStaticPassword(adminPassword); err != nil {
	return err
}
```

This is the intended path for a single-admin dashboard or internal control plane. The request `username` may be ignored; the configured user ID becomes the token subject when the password matches.

## Bearer Middleware

```go
bearer, err := authhttp.RequireBearer(manager)
if err != nil {
	return err
}
r.Use(bearer)
```

`RequireBearer` accepts any `AccessTokenValidator`. It parses the HTTP `Authorization: Bearer` header in the HTTP layer, while `jwt.Manager` only validates the raw access token.

Use `OptionalBearer` when a public route may attach user claims but must still reject malformed or invalid tokens.

```go
optionalBearer, err := authhttp.OptionalBearer(manager)
if err != nil {
	return err
}
route.Get("/feed", "List feed", feed, routes.Auth(routes.AuthOptional), routes.Use(optionalBearer))
```

## API Key Middleware

```go
nodeKey, err := authhttp.RequireAPIKey(authhttp.APIKeyValidatorFunc(func(ctx context.Context, key string) (bool, error) {
	return subtle.ConstantTimeCompare([]byte(key), []byte(nodeSecret)) == 1, nil
}), "X-Node-Secret")
if err != nil {
	return err
}
route.Get("/node/metrics", "Node metrics", metrics, routes.Auth(routes.AuthRequired), routes.Use(nodeKey))
```

An empty header name defaults to `X-API-Key`.

## Routes

Default HTTP paths:

| Route | Auth | Middleware |
|---|---|---|
| `POST /auth/login` | `public` | login rate limit, optional login lockout, body limit, JSON body |
| `POST /auth/refresh` | `required` | refresh-cookie + CSRF |
| `POST /auth/logout` | `required` | refresh-cookie + CSRF |
| `GET /auth/sessions` | `required` | `RequireBearer` |
| `DELETE /auth/sessions/current` | `required` | `RequireBearer` |
| `DELETE /auth/sessions` | `required` | `RequireBearer` |
| `DELETE /auth/sessions/{sid}` | `required` | `RequireBearer` |

`Handler.Routes()` returns route declarations with authentication middleware for mounting and OpenAPI generation.
`GET /auth/sessions` requires a manager that implements `auth.SessionLister`; `auth/jwt.Manager` supports it when the store supports session listing.
`DELETE /auth/sessions` revokes the current user's sessions and clears stored session records when the manager supports cleanup.

```go
routeList := authHandler.Routes()
if err := routes.Mount(r, "", routeList); err != nil {
	return err
}

spec, err := openapi.Generate(routeList, openapi.Options{
	Title:   "Application Auth API",
	Version: "1.0.0",
})
if err != nil {
	return err
}
```

## Options

- `LoginAuthenticator`: required credential verification entrypoint
- `BasePath`: `*string` route prefix; `nil` defaults to `"/auth"`, `new("")` selects the root, and `new("/api/auth")` selects `/api/auth`. Non-empty prefixes require a single leading slash; trailing slashes and surrounding whitespace are rejected.
- `RefreshCookiePath` is the browser-visible absolute path of the refresh cookie. It defaults to the matched authentication prefix or `/` at the root. See [outer route prefixes](#outer-route-prefixes).
- `CSRFCookiePath`: CSRF cookie path; default `/`
- `RefreshCookieName`, `CSRFCookieName` and `CSRFHeaderName` default to `refresh`, `csrf` and `X-CSRF-Token`, respectively.
- `CookieSameSite`: optional auth cookie `SameSite` override; zero keeps automatic TLS/proxy-derived behavior
- `TrustedProxies`: forwarded-header trust boundary for rate limiting and secure-cookie detection
- `ClientIPHeaders`: accepted client IP headers in priority order for login lockout and rate limiting. Nil uses `X-Forwarded-For`, `X-Real-IP`, `Forwarded`, `True-Client-IP`, then `CF-Connecting-IP`; `[]string{}` disables them. A non-empty list replaces the defaults, for example `[]string{"X-Forwarded-For"}`. `RateLimit.ClientIPHeaders` overrides this setting when non-nil. Cookie scheme detection is separate.
- `MaxBodyBytes`: request body size limit for auth endpoints
- `RateLimit` controls separate password and passkey limits. Both operations declare an explicit 429 in OpenAPI only when the built-in limiter is enabled. `RateLimitOptions.WithClientIPDefaults` returns a copy with missing IP settings filled in.
- `LoginLockout`: optional failed-login lockout. On credential failure it records the lockout key and rejects it once the threshold is reached. Successful login clears the key. Credential, lockout, and capacity rejections all return `401 unauthorized` with `invalid credentials`; independent request rate limits return 429.
- `LoginLockoutKeyFunc`: optional key function for `LoginLockout`; the default key uses the exact client IP. When `LoginLockout` is set, the key must be non-empty. Include username only when `LoginAuthenticator` treats username as meaningful.
- `Events`: auth lifecycle hooks. `Events.Login` runs after credentials are accepted and tokens are issued, but before cookies and response body are written; returning an error attempts to revoke the new refresh session and fails the login request. Hooks may be called concurrently.
- `Logger` records hook failures and failed revocations. When nil, only failed revocations during cleanup are logged through `slog.Default()`, even if the request was canceled.

Forwarded headers are trusted only when `TrustedProxies` is set. The default rate-limit key uses `RemoteAddr`.

Only accept headers that your trusted proxy sanitizes or sets. Header priority does not establish trust in a header's contents. Configuration slices are copied when the handler is constructed.

Use `auth.NewMemoryLockout` for single-process deployments:

```go
authHandler, err := authhttp.NewHandler(manager, authhttp.Options{
	LoginAuthenticator: staticAuth,
	LoginLockout: auth.NewMemoryLockout(auth.MemoryLockoutOptions{
		MaxFailures: 5,
		Window:      15 * time.Minute,
		Lockout:     15 * time.Minute,
	}),
})
```

For multi-instance deployments, pass a Redis or SQL-backed `auth.Lockout` so failed-login state is shared across processes.

`MemoryLockoutOptions.CapacityPolicy` defaults to `auth.AllowUntrackedKeys`: at capacity, an unknown key can still authenticate, but a new failure returns `auth.ErrLockoutCapacity` internally. `auth.RejectNewKeys` rejects unknown keys before verification when full. Both policies only remove expired records. Keep independent login rate limiting enabled, especially with `AllowUntrackedKeys`. An unsupported policy panics at construction.

Failed-login responses do not expose lockout or capacity details. This does not guarantee indistinguishable timing or successful-login behavior: `RejectNewKeys` can reject valid credentials before verification. Other backend errors retain their normal handling.

By default, cookie `Secure` and `SameSite` are derived from the request: TLS always enables secure cookies, and `X-Forwarded-Proto: https` only counts from trusted proxies. Set `CookieSameSite` when deployment policy needs an explicit mode, for example `http.SameSiteLaxMode` for same-site apps or `http.SameSiteNoneMode` for cross-site SPAs.

## Contracts

- `NewHandler` requires both a `TokenManager` and `Options.LoginAuthenticator`.
- Cookie sessions call `RotateRefreshTokensIf(ctx, refresh, nil)`. Custom managers must validate the token and atomically rotate the active session even when there is no additional subject check.
- `NewHandler` takes one `Options` struct; fields other than `LoginAuthenticator` fall back to defaults when left zero-valued.
- `auth.NewStaticPassword` requires a non-empty user ID without surrounding whitespace and a non-empty password. Custom login authenticators must return IDs with the same constraints.
- `auth.VerifyCredential` performs exact byte comparison and is suitable for pre-hashed or application-derived credentials.
- Use `auth/rbac` and `auth/rbac/http` when the application needs multiple users, roles, or scopes.

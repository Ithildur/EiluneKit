# EiluneKit

**Resources:** [中文](README_CN.md).

EiluneKit is a small Go toolkit for auth, HTTP services, Postgres, Redis, logging, and narrow runtime helpers. Import the packages you need; there is no central framework.

## Installation

```bash
go get github.com/Ithildur/EiluneKit@latest
```

Requires Go 1.27 or newer.

## Design

- `auth` owns shared principal helpers and transport-neutral auth flows. `auth/http` adapts the default session auth flow to HTTP; `auth/rbac` and `auth/rbac/http` handle multi-user JSON bearer auth.
- [`auth/passkey`](auth/passkey/README.md) adds optional WebAuthn registration and login with ML-DSA-44/ES256 negotiation, reusing either auth session integration.
- `http/routes` keeps route metadata next to handlers. `Route` is the data model; `Blueprint` is the recommended builder. `NewHandler` builds a complete HTTP handler with application-supplied middleware and failure responses.
- Built-in auth is optional. Applications can use their own middleware, principals, sessions, and login routes; see [application authentication](http/routes/README.md#application-authentication).
- `tools/openapi` optionally turns final route metadata into validated OpenAPI 3.1 JSON. Handlers remain ordinary `net/http` handlers without runtime schema validation.
- `http/static` mounts static files and SPA handlers from project-relative paths such as `dist` or `web/dist`.
- `postgres/migration` runs explicit Goose-backed Postgres migrations with session advisory locking and startup checks for pending or newer schemas.

## Usage

Minimal single-process auth setup without Redis or Postgres:

```go
store := authstore.NewMemoryStore()

manager, err := authjwt.New(signingKey, store)
if err != nil {
	return err
}

login, err := auth.NewStaticPassword("dashboard-admin", adminPassword)
if err != nil {
	return err
}

authHandler, err := authhttp.NewHandler(manager, authhttp.Options{
	LoginAuthenticator: login,
})
if err != nil {
	return err
}

if err := authHandler.Register(r); err != nil {
	return err
}
```

Static password auth ignores the request username and returns the configured user ID when the password matches. `POST /auth/login` still requires `persistence` with `session` or `persistent`.

This uses in-process session storage for one process; sessions are not shared across instances and do not survive process restarts.

Both built-in session stores default to 255 unexpired sessions per user. A positive limit sets the maximum and zero disables it. For negative limits, `authstore.NewMemoryStoreWithLimit` panics and `redissession.NewWithLimit` returns an error. The following example disables the limit.

```go
memoryStore := authstore.NewMemoryStoreWithLimit(0)
redisStore, err := redissession.NewWithLimit(client, redissession.Options{}, 0)
if err != nil {
	return err
}
```

Creation and capacity checks are atomic. Expired sessions do not consume slots; existing sessions are preserved and may refresh or be revoked. A full user cannot create another session: direct callers receive `authstore.ErrSessionLimitReached`, while both auth HTTP adapters return the normal `401 unauthorized` / `invalid credentials` response. No tokens or cookies are returned for the rejected login.

Memory limits apply to one store instance. Redis limits apply within the configured namespace; all writers must use the same policy. Custom `SessionStore` implementations own their capacity policy. The limit counts stored, unexpired sessions, including session-only cookies; closing a browser does not revoke server-side state. It is not a global memory quota.

Start with the package docs:

- `http/routes/README.md`: route declarations, `Blueprint`, `NewHandler`, and lower-level `Route`/`Mount`
- `http/middleware/README.md`: request IDs, recovery, CORS, compression, access logging, and limits
- [http/response/README.md](http/response/README.md): JSON error presets, overrides, and custom business handlers
- `auth/http/README.md`: single-user cookie auth endpoints and bearer middleware for `chi`
- `auth/rbac/http/README.md`: multi-user JSON bearer auth endpoints and role/scope middleware
- `postgres/README.md`: GORM and pgx connection helpers, plus explicit schema migrations
- `redis/README.md`: Redis client setup and TLS option

## Package Layout

- `auth`: shared principal helpers, transport-neutral auth service, credential interfaces, static password helpers, and login lockout primitives
- `auth/rbac`: multi-user auth service, principal loading, role policy, lockout, API token, and audit hook contracts
- `auth/http`: default session auth handlers, bearer middleware, login rate limiting, optional login lockout, and session revocation endpoints
- `auth/rbac/http`: JSON bearer auth handlers and RBAC middleware
- `auth/jwt`: access and refresh JWT issuance backed by `auth/store`
- `auth/session`: cookie and CSRF helpers
- `auth/store`: session and token state interfaces and memory store
- `auth/store/redissession`: Redis-backed auth session store
- [`captcha`](captcha/README.md): Cap, Turnstile and reCAPTCHA token verification
- `captcha/http`: optional CAPTCHA middleware and built-in login protection
- `http/decoder`: JSON request decoding helpers
- `http/middleware`: request IDs, recovery, CORS, compression, JSON-only guards, access logging, and limits
- `http/response`: JSON writers and optional error handlers
- `http/routes`: declarative routes, request and response contracts, and runtime mounting
- `http/static`: static file and SPA mounting helpers
- `postgres/dbtypes`: thin database type aliases
- `postgres/gorm`: Postgres DSN and `*gorm.DB` helpers
- `postgres/migration`: Goose-backed Postgres migration execution and schema-version checks
- `postgres/pgx`: Postgres DSN and `*pgxpool.Pool` helpers
- `redis`: Redis client helpers
- `logging`: slog-based logging helpers
- `appdir`: application home directory discovery
- `contextutil`: context and timeout helpers
- `clientip`: client IP extraction helpers
- `tools/openapi`: optional OpenAPI 3.1 generation and validation

## Documentation

- `auth/rbac/README.md`
- `auth/rbac/README_CN.md`
- `auth/http/README.md`
- `auth/http/README_CN.md`
- `auth/rbac/http/README.md`
- `auth/rbac/http/README_CN.md`
- `http/routes/README.md`
- `http/routes/README_CN.md`
- `http/middleware/README.md`
- `http/middleware/README_CN.md`
- `http/response/README.md`
- `http/response/README_CN.md`
- `postgres/README.md`
- `postgres/README_CN.md`
- `redis/README.md`
- `redis/README_CN.md`
- `SECURITY.md`
- `SECURITY_CN.md`

## Development

Run tests from the repository root:

```bash
go test ./...
```

## License

MIT. See `LICENSE`.

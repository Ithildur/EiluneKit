# auth/rbac

`auth/rbac` is the transport-neutral auth core for multi-user applications that need roles, scopes, session-backed JWTs, and opaque API tokens.

It deliberately does not own user CRUD, password hashing policy, registration, invitations, password reset, MFA, OAuth/OIDC/SSO, tenant membership, role storage, API-token storage, or audit-log storage. Those are application data and product policy.

## Recommended Stack

- `UserStore`: load users by ID and username from the application database.
- `User.ID` must be non-empty and have no surrounding whitespace. Authentication preserves the ID exactly and rejects invalid IDs instead of normalizing them.
- `PasswordVerifier`: verify the submitted password against the application's stored password hash.
- `auth/jwt.Manager`: issue and validate access/refresh tokens backed by session state.
- `auth/store/redissession`: shared Redis session storage for multi-instance deployments.
- `auth/store.MemoryStore`: in-process session storage for development or one-process internal tools.
- `auth.Lockout`: `NewService` defaults to `auth.NewMemoryLockout` for one process; pass a Redis or SQL-backed `auth.Lockout` for multi-instance deployments.
- `RolePolicy`: exact match by default; pass `RoleAllows` when roles form a hierarchy.
- `APITokenStore`: persist only token hashes, not raw API tokens.
- `Events`: write audit logs or trigger compensation hooks after auth lifecycle events.

## Service Setup

```go
manager, err := authjwt.New(signingKey, sessionStore)
if err != nil {
	return err
}

authz, err := rbac.NewService(rbac.ServiceOptions{
	Users: users,
	Passwords: rbac.PasswordVerifierFunc(func(ctx context.Context, user rbac.User, password string) (bool, error) {
		return verifyPassword(user.ID, password)
	}),
	Tokens:    manager,
	APITokens: apiTokens,
	Lockout:   auth.NewMemoryLockout(auth.MemoryLockoutOptions{}),
})
if err != nil {
	return err
}
```

For multi-instance deployments, replace the default in-memory `auth.Lockout` with a Redis or database-backed implementation so login failures are consistent across processes. `APITokenStore` should also be shared when API tokens are accepted by more than one process.

Direct `Service.Login` callers must provide a non-empty `LoginRequest.LockoutKey`. The HTTP handler derives it from the client IP and a username hash.

`auth.MemoryLockoutOptions.CapacityPolicy` defaults to `auth.AllowUntrackedKeys`, which allows verification of unknown keys even when failure storage is full. `auth.RejectNewKeys` rejects unknown keys at capacity. Both retain all unexpired records; `RecordFailure` reports `ErrLockoutCapacity` if expiration cleanup cannot free space. Existing keys continue to update normally, and successful login clears its key. Invalid policy values panic at construction.

Direct callers must apply independent request rate limits and avoid exposing `ErrLockoutCapacity` or `ErrLoginLocked` in public credential-error responses. The HTTP adapter provides both behaviors. Storage and event-hook errors remain errors; capacity rejection still emits a login-failure event.

## Principals

Successful user authentication returns an `auth.Principal` with:

- `Subject`: user ID
- `Username`: username
- `Role`: current role loaded from `UserStore`
- `Scopes`: current scopes loaded from `UserStore`
- `Kind`: `auth.PrincipalKindUser`

`AuthenticateBearer` reloads the user on every accepted access token, so disabled users, role changes, and scope changes take effect without waiting for the access token to expire.

API tokens authenticate to `auth.PrincipalKindAPIToken`. They carry their own role and scopes from `APITokenStore`.

## Boundaries

- Login returns `ok=false` for invalid credentials and disabled users.
- Store or verifier failures return `error`.
- Refresh validates the token and reloads the current user before rotation. A missing or disabled user returns `ok=false`. A failed lookup returns an error. Neither consumes the token.
- Custom `TokenManager` implementations must call `allow(subject)` synchronously once after validation in `RotateRefreshTokensIf`. Propagate rejection or error without rotating. On approval, recheck expiry and atomically rotate the matching active session.
- Logout revokes the refresh session.
- API tokens are generated once, returned as plaintext once, loaded by hash, and marked used only after the service accepts them.
- Hooks may be called concurrently and must not retain `context.Context` after returning.
- If a login or API token creation hook fails, the service attempts to revoke the session or delete the token with an independent five-second timeout. If that cleanup fails, the returned error wraps both causes and the service logs the failure at ERROR through `ServiceOptions.Logger` (default `slog.Default()`). The session or token may still be active.

Use `auth/rbac/http` when the same service should be exposed through JSON bearer HTTP routes and role/scope middleware.

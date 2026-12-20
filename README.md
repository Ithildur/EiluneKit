# EiluneKit

[中文](README_CN.md) · [Changelog](CHANGELOG.md) · [Security policy](SECURITY.md)

EiluneKit provides independent Go packages for authentication, HTTP routing, Postgres, Redis and logging. Requires Go 1.27 or newer.

## Quick start

Start in an empty directory and install the latest release for a local server with a fixed password and in-memory sessions.

```bash
go mod init example.com/dashboard
go get github.com/Ithildur/EiluneKit/auth/http@latest
```

Save the following as `main.go`.

```go
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/Ithildur/EiluneKit/auth"
	authhttp "github.com/Ithildur/EiluneKit/auth/http"
	authjwt "github.com/Ithildur/EiluneKit/auth/jwt"
	authstore "github.com/Ithildur/EiluneKit/auth/store"
	"github.com/go-chi/chi/v5"
)

func main() {
	manager, err := authjwt.New(os.Getenv("SIGNING_KEY"), authstore.NewMemoryStore())
	if err != nil {
		log.Fatal(err)
	}
	login, err := auth.NewStaticPassword("dashboard-admin", os.Getenv("ADMIN_PASSWORD"))
	if err != nil {
		log.Fatal(err)
	}
	handler, err := authhttp.NewHandler(manager, authhttp.Options{LoginAuthenticator: login})
	if err != nil {
		log.Fatal(err)
	}

	r := chi.NewRouter()
	if err := handler.Register(r); err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: "127.0.0.1:18080", Handler: r, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
```

The signing key must contain at least 32 bytes after trimming surrounding whitespace. This command generates a temporary key with OpenSSL. Use the example password only for this local demo.

```bash
go mod tidy
SIGNING_KEY="$(openssl rand -hex 32)" ADMIN_PASSWORD=local-demo go run .
```

Log in from another terminal. Static password authentication checks only the password and uses the configured user ID `dashboard-admin` on success.

```bash
curl -i http://127.0.0.1:18080/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"local-demo","persistence":"session"}'
```

A successful login returns `200`, an access token and a CSRF token, and sets two cookies. See the [cookie session flow](auth/http/README.md#client-session-flow) for refresh and logout.

## Package guides

| Package | Purpose |
|---|---|
| [`auth/http`](auth/http/README.md) | Cookie sessions, Bearer middleware and login lockout |
| [`auth/rbac`](auth/rbac/README.md) | Users, roles, scopes and API tokens |
| [`auth/rbac/http`](auth/rbac/http/README.md) | Bearer login, token rotation and authorization |
| [`auth/passkey`](auth/passkey/README.md) | WebAuthn registration, login and credential storage |
| [`captcha`](captcha/README.md) | Cap, Turnstile and reCAPTCHA verification |
| [`http/routes`](http/routes/README.md) | Typed Blueprint handlers, routing and OpenAPI 3.1 generation |
| [`http/middleware`](http/middleware/README.md) | CORS, compression, logging, recovery and request limits |
| [`http/response`](http/response/README.md) | JSON responses and error handlers |
| [`http/static`](http/static/README.md) | Static files and SPA routing |
| [`postgres`](postgres/README.md) | pgx, GORM and database migrations |
| [`redis`](redis/README.md) | Redis clients, TLS and session storage |
| [`logging`](logging/README.md) | Structured logging with slog |

Read the guides at the Git tag matching your installed release. To follow the guides on `main`, run `go get github.com/Ithildur/EiluneKit@main`.

The HTTP packages also work with [your own authentication middleware](http/routes/README.md#application-authentication). Run [`tools/openapi`](http/routes/README.md#openapi-31) separately to generate an OpenAPI contract from the same routes you mount.

## Session limits

In-memory sessions belong to one process and expire on restart. Multiple instances can share a [Redis session store](redis/README.md#session-storage). All writers in a namespace must use the same limit.

Both built-in stores default to 255 unexpired sessions per user. Set a limit with `authstore.NewMemoryStoreWithLimit` or `redissession.NewWithLimit`. Zero disables the limit. A negative value panics in the memory constructor and returns an error in the Redis constructor. Custom `SessionStore` implementations define their own policy.

Capacity checks and creation are atomic. At capacity, existing sessions can still refresh or be revoked. Creating a session returns `authstore.ErrSessionLimitReached`. Both HTTP adapters return `401 unauthorized` with `invalid credentials` and issue no tokens or cookies. Closing a browser leaves server-side sessions active, so unexpired session-only logins still count toward the limit.

## Development

Run `go test ./...` from the repository root.

## License

[MIT](LICENSE).

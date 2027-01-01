# auth/http

`auth/http` 将 `auth.Service` 适配为 `chi` 路由、Bearer 中间件、cookie 和 JSON 响应。导入路径：`github.com/Ithildur/EiluneKit/auth/http`；包名：`authhttp`。

默认 session auth flow 使用这个包，适用于 admin dashboard、internal control plane 和共享密钥应用。登录使用 JSON 凭据和 refresh cookie。

配置 `Options.Passkeys` 可启用 WebAuthn 注册、登录及凭据管理，继续使用现有 Cookie 和登录事件。CAPTCHA 仅用于密码登录。详见[通行密钥](../passkey/README_CN.md)。

## CAPTCHA

`Options.Captcha` 接受 `captchahttp.Options{Enabled: true, Verify: client.Verify}`，默认关闭。启用后，登录要求 `X-Captcha-Token`，在限流和 Content-Type 检查之后、凭据认证之前验证。缺少验证函数时 handler 构造失败；token 被拒绝、服务商凭据无效或上游故障均拒绝请求。CAPTCHA 失败不会计入密码失败次数或创建 session。刷新、退出和会话管理保持原行为。

启用后的登录契约包含必填请求头及 CAPTCHA 错误响应。构造方法、前端提交和错误语义见 [CAPTCHA 客户端与 HTTP 接入](../../captcha/README_CN.md)。

## 快速开始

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

`POST /auth/login` 接收 `username`、`password` 和必填的 `persistence` 字段，取值为 `persistent` 或 `session`。`LoginAuthenticator` 负责校验；handler 返回 access token，并按对应策略写入 refresh/CSRF cookie。

## 客户端会话流程

密码登录使用强类型 JSON 绑定。缺少请求体、提交 `null` 或 JSON 格式错误时返回 `400 invalid_json`。

请求已取消且认证回调返回 `context.Canceled` 或其包装错误时，不写入响应。如果只有子上下文被取消，认证回调失败仍返回 `500 auth_error`，登录事件失败仍返回 `500 auth_event_error`。登录事件失败时仍会尝试吊销已签发的会话。

以下示例使用默认路径和 Cookie 名称，令牌值为占位符。固定口令认证可省略 `username`。`session` 创建浏览器会话 Cookie，`persistent` 让 Cookie 保留到刷新令牌过期。

```http
POST /auth/login HTTP/1.1
Content-Type: application/json

{"username":"alex","password":"local-demo","persistence":"session"}
```

登录成功返回 `200`，同时写入两个 Cookie。`refresh` 是 HttpOnly Cookie，保存刷新令牌。`csrf` 可由脚本读取，值与响应中的 `csrf_token` 相同。

```json
{
  "access_token": "access-1",
  "expires_at": "2026-12-20T10:15:00Z",
  "csrf_token": "csrf-1"
}
```

访问受保护的接口时发送 `Authorization: Bearer access-1`。`expires_at` 是访问令牌的过期时间。刷新和退出时，浏览器自动发送匹配的 Cookie，客户端需将当前 `csrf` 值放入 `X-CSRF-Token`。两个请求都不需要请求体。

```http
POST /auth/refresh HTTP/1.1
Cookie: refresh=refresh-1; csrf=csrf-1
X-CSRF-Token: csrf-1
```

刷新成功返回 `200`，响应结构与登录相同，两个 Cookie 都会轮换。用新响应更新访问令牌和过期时间。下一次刷新或退出时使用新的 CSRF 值。缺少刷新 Cookie 或 CSRF 校验失败均返回 `401`。

```http
POST /auth/logout HTTP/1.1
Cookie: refresh=refresh-2; csrf=csrf-2
X-CSRF-Token: csrf-2
```

退出成功返回 `204`，吊销该会话并清除两个 Cookie。客户端应丢弃本地保存的令牌。

### 外层路由前缀

默认刷新 Cookie 路径取实际请求中的认证前缀，包含外层挂载和动态参数。例如，将 `BasePath: new("/tenants/{tenant}/auth")` 挂载到 `/api` 后，访问 `/api/tenants/acme/auth/login` 会得到路径为 `/api/tenants/acme/auth` 的刷新 Cookie。登录、刷新、退出和撤销会话都使用同一规则。

若反向代理移除了浏览器可见的前缀，请显式设置 `RefreshCookiePath`。例如，浏览器访问 `/api/auth/refresh` 而应用收到 `/auth/refresh` 时，设置 `RefreshCookiePath: "/api/auth"`。CSRF Cookie 路径单独配置，默认为 `/`。

## 固定口令

固定共享口令：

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

这是单管理员后台或内部控制面的预期用法。请求中的 `username` 可以被忽略；密码匹配时，配置的 user ID 会成为 token subject。

## Bearer 中间件

```go
bearer, err := authhttp.RequireBearer(manager)
if err != nil {
	return err
}
r.Use(bearer)
```

`RequireBearer` 接受任意 `AccessTokenValidator`。它会在 HTTP 层解析 `Authorization: Bearer` 请求头，而 `jwt.Manager` 只负责校验原始 access token。

公开路由需要“有 token 就挂 claims，没 token 就匿名继续”时，使用 `OptionalBearer`。它仍会拒绝格式错误或无效 token。

```go
optionalBearer, err := authhttp.OptionalBearer(manager)
if err != nil {
	return err
}
route.Get("/feed", "List feed", feed, routes.Auth(routes.AuthOptional), routes.Use(optionalBearer))
```

## API Key 中间件

```go
nodeKey, err := authhttp.RequireAPIKey(authhttp.APIKeyValidatorFunc(func(ctx context.Context, key string) (bool, error) {
	return subtle.ConstantTimeCompare([]byte(key), []byte(nodeSecret)) == 1, nil
}), "X-Node-Secret")
if err != nil {
	return err
}
route.Get("/node/metrics", "Node metrics", metrics, routes.Auth(routes.AuthRequired), routes.Use(nodeKey))
```

header 名为空时默认使用 `X-API-Key`。

## 路由

默认 HTTP 路径：

| 路由 | 认证 | 中间件 |
|---|---|---|
| `POST /auth/login` | `public` | 登录限流、可选登录锁定、请求体限制、JSON body |
| `POST /auth/refresh` | `required` | refresh-cookie + CSRF |
| `POST /auth/logout` | `required` | refresh-cookie + CSRF |
| `GET /auth/sessions` | `required` | `RequireBearer` |
| `DELETE /auth/sessions/current` | `required` | `RequireBearer` |
| `DELETE /auth/sessions` | `required` | `RequireBearer` |
| `DELETE /auth/sessions/{sid}` | `required` | `RequireBearer` |

`Handler.Routes()` 返回包含认证中间件的路由声明，用于挂载和 OpenAPI 生成。
`GET /auth/sessions` 要求 manager 实现 `auth.SessionLister`；`auth/jwt.Manager` 在 store 支持 session listing 时支持该接口。
`DELETE /auth/sessions` 会吊销当前用户的 session；manager 支持清理时也会清理已保存的 session 记录。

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

## 选项

- `LoginAuthenticator`：必需的凭据校验入口
- `BasePath`：`*string` 类型的路由前缀；`nil` 默认使用 `"/auth"`，`new("")` 选择根目录，`new("/api/auth")` 选择 `/api/auth`。非空前缀必须以单个斜线开头；尾斜线和首尾空白会被拒绝。
- `RefreshCookiePath` 为浏览器可见的刷新 Cookie 绝对路径。默认使用实际匹配的认证前缀，根路径使用 `/`。详见[外层路由前缀](#外层路由前缀)。
- `CSRFCookiePath`：CSRF cookie 路径；默认 `/`
- `RefreshCookieName`、`CSRFCookieName` 和 `CSRFHeaderName` 分别默认为 `refresh`、`csrf` 和 `X-CSRF-Token`。
- `CookieSameSite`：可选的认证 cookie `SameSite` 覆盖项；零值保持基于 TLS / 代理推导的自动行为
- `TrustedProxies`：登录限流和安全 cookie 协议判断使用的转发代理信任边界
- `ClientIPHeaders`：登录锁定和限流接受的客户端 IP 头，按优先级排列。Nil 依次使用 `X-Forwarded-For`、`X-Real-IP`、`Forwarded`、`True-Client-IP`、`CF-Connecting-IP`；`[]string{}` 禁用这些头。非空列表替换默认值，例如 `[]string{"X-Forwarded-For"}`。非 nil 的 `RateLimit.ClientIPHeaders` 覆盖此配置。Cookie 协议判断独立处理。
- `MaxBodyBytes`：认证端点请求体大小限制
- `RateLimit` 分别限制密码登录与通行密钥流程。仅启用内置限流时，两者才在 OpenAPI 中显式声明 429。`RateLimitOptions.WithClientIPDefaults` 返回补全缺省 IP 配置的副本。
- `LoginLockout`：可选的登录失败锁定。凭据失败时记录 lockout key，达到阈值后拒绝该 key；登录成功后清除该 key。凭据错误、锁定和容量拒绝均返回 `401 unauthorized`，消息为 `invalid credentials`；独立请求限流返回 429。
- `LoginLockoutKeyFunc`：可选的 `LoginLockout` key 函数；默认 key 使用精确客户端 IP。设置 `LoginLockout` 时，key 不能为空。只有 `LoginAuthenticator` 确实使用 username 时，才把 username 纳入 key。
- `Events`：认证生命周期 hook。`Events.Login` 在凭据通过且 token 已签发后、cookie 和响应体写出前执行；返回错误会尝试吊销新的 refresh session 并让登录请求失败。hook 可能并发调用。
- `Logger` 记录认证事件失败和补偿吊销失败。未配置时，仅通过 `slog.Default()` 记录补偿吊销失败。请求取消不影响这条日志。

只有设置 `TrustedProxies` 才信任转发头。默认限流 key 使用 `RemoteAddr`。

仅接受可信代理清理或设置的头。头的优先级不能证明内容可信。配置切片在构造 handler 时复制。

单进程部署可以使用 `auth.NewMemoryLockout`：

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

多实例部署应传入 Redis 或 SQL 支撑的 `auth.Lockout`，让登录失败状态在进程间共享。

`MemoryLockoutOptions.CapacityPolicy` 默认为 `auth.AllowUntrackedKeys`：表满时仍允许未知 key 验证凭据，但新增失败记录会在内部返回 `auth.ErrLockoutCapacity`。`auth.RejectNewKeys` 在表满时于验密前拒绝未知 key。两种策略都只删除过期记录。应保持独立登录限流，尤其是在使用 `AllowUntrackedKeys` 时。不支持的策略会在构造时 panic。

登录失败响应不暴露锁定或容量详情。这不保证耗时或成功登录行为不可区分：`RejectNewKeys` 可能在验密前拒绝正确凭据。其他后端错误保持正常处理。

默认情况下，cookie 的 `Secure` 和 `SameSite` 会从请求推导：TLS 总是启用 secure cookie；只有可信代理发来的 `X-Forwarded-Proto: https` 才参与判断。部署策略需要固定模式时设置 `CookieSameSite`，例如同站应用使用 `http.SameSiteLaxMode`，跨站 SPA 使用 `http.SameSiteNoneMode`。

## 契约

- `NewHandler` 需要 `TokenManager` 和 `Options.LoginAuthenticator`
- Cookie 会话调用 `RotateRefreshTokensIf(ctx, refresh, nil)`。即使没有额外的主体检查，自定义管理器也必须校验令牌并原子轮换活跃会话。
- `NewHandler` 接收一个 `Options` 结构体；除 `LoginAuthenticator` 外，其他字段为零值时都会回退到默认配置
- `auth.NewStaticPassword` 需要非空且不含首尾空白的 user ID，以及非空 password。自定义登录校验器返回的 ID 也必须满足相同约束。
- `auth.VerifyCredential` 使用精确字节比较，适合比较预先 hash 后或应用自行派生的凭据
- 应用需要多用户、角色或 scope 时，使用 `auth/rbac` 和 `auth/rbac/http`

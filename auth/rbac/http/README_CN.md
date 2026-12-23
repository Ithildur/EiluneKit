# auth/rbac/http

配置 `Options.Passkeys` 可启用 WebAuthn 注册、登录及凭据管理，继续返回现有 RBAC Token 响应并使用当前用户权限。CAPTCHA 仅用于密码登录。详见[通行密钥](../../passkey/README_CN.md)。

`auth/rbac/http` 将 `auth/rbac.Service` 适配为 JSON bearer 路由。

它用于需要多用户、角色检查、scope 检查或 opaque API token 的应用。认证流程由 `auth/rbac` 负责；用户存储、密码 hash、角色分配和 token 持久化由应用负责。

`Options.Captcha` 可通过 `captchahttp.Options{Enabled: true, Verify: client.Verify}` 保护登录，默认关闭。启用后要求 `X-Captcha-Token`；验证在限流和 Content-Type 检查之后、凭据认证之前执行。缺少验证函数时 handler 构造失败。验证失败不会降级为无保护登录，也不会计入密码失败次数或创建 session。刷新、退出和当前用户路由保持原行为。启用后的登录契约包含请求头及 CAPTCHA 错误响应。详见 [CAPTCHA 客户端与 HTTP 接入](../../../captcha/README_CN.md)。

## 客户端会话流程

密码登录、刷新和退出使用强类型 JSON 绑定。缺少请求体、提交 `null` 或 JSON 格式错误时返回 `400 invalid_json`。

请求已取消且认证或 Bearer 校验返回 `context.Canceled` 或其包装错误时，不写入响应。如果只有子上下文被取消，密码验证失败仍返回 `500 auth_error`，登录事件失败仍返回 `500 auth_event_error`。[补偿吊销失败](../README_CN.md)会单独记录日志。

客户端通过 JSON 收发刷新令牌。以下示例使用默认路径和占位令牌。

### 登录

```http
POST /auth/login HTTP/1.1
Content-Type: application/json

{"username":"alex","password":"local-demo","persistence":"session"}
```

登录必须提供 `username`、`password` 和 `persistence`。`session` 对应 `session_only: true`，`persistent` 对应 `session_only: false`。`persistence` 缺失、为空字符串或取值无效时返回 `400 invalid_persistence`。

密码登录、通行密钥登录和刷新成功均返回 `200`。两个过期时间均为 RFC 3339 时间戳，分别对应访问令牌和刷新令牌。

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

### 查询当前身份

使用访问令牌调用 `/auth/me`。成功时返回 `200` 和当前主体。用户名、角色和权限范围为空时省略对应字段。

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

### 刷新

```http
POST /auth/refresh HTTP/1.1
Content-Type: application/json

{"refresh_token":"refresh-1"}
```

刷新成功后，用响应中的新令牌对、过期时间和用户信息替换本地状态。旧刷新令牌已失效。假设此时收到的刷新令牌为 `refresh-2`，退出时应提交这个值。

### 退出

```http
POST /auth/logout HTTP/1.1
Content-Type: application/json

{"refresh_token":"refresh-2"}
```

退出成功返回 `204`，无响应体。客户端应清除该会话的令牌。

## 路由与 OpenAPI

挂载与契约生成应使用同一组路由值：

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

`Options.BasePath` 是 `*string` 类型的路由前缀：`nil` 默认使用 `"/auth"`，`new("")` 选择根目录，`new("/api/auth")` 选择 `/api/auth`。非空前缀必须以单个斜线开头；尾斜线和首尾空白会被拒绝。

## 推荐组合

登录入口默认按客户端 IP 前缀（IPv4 /24、IPv6 /40）每分钟允许五次请求。`Options.RateLimit` 复用 `auth/http` 的配置；外层限流器负责此策略时，可设置 `Disabled`。限流配置未覆盖的可信代理和客户端 IP 头从 handler 继承。刷新和其他端点不使用此登录限流器。仅启用内置限流时，密码登录与通行密钥流程才在 OpenAPI 中显式声明 429。

凭据错误、锁定和容量拒绝均返回相同的 `401 unauthorized`，消息为 `invalid credentials`，不附带可区分的响应头。独立限流返回 `429 rate_limited`。后端故障保持正常错误响应。耗时不做统一处理，`auth.RejectNewKeys` 在表满时可能拒绝正确凭据。容量策略见 [Service 配置](../README_CN.md)。

登录锁定使用客户端 IP 和提交的用户名 hash。通过 `Options.TrustedProxies` 接受转发的客户端 IP，通过 `Options.ClientIPHeaders` 选择头的优先级。Nil 依次使用 `X-Forwarded-For`、`X-Real-IP`、`Forwarded`、`True-Client-IP`、`CF-Connecting-IP`；`[]string{}` 禁用客户端 IP 转发头。非空列表替换默认值。仅列出可信代理清理或设置的头。这些配置切片在构造 handler 时复制。

- 使用应用自己的 `UserStore` 和 `PasswordVerifier` 构造 `auth/rbac.Service`
- 使用 `auth/jwt.Manager`，多实例 session 状态用 `auth/store/redissession`
- 使用 `auth.Lockout`；`auth/rbac.Service` 默认使用内存锁定，多实例部署应传入 Redis 或 SQL 实现
- 需要 API token 走同一套 Bearer middleware 时，实现 `auth/rbac.APITokenStore`
- 有角色层级时传入 `Options.RolePolicy`；简单项目可使用默认精确角色匹配

可以从 `Handler.Middleware()` 或 `NewMiddleware` 获取中间件：

```go
authz := authHandler.Middleware()
r.Use(authz.RequireAuth())
r.With(authz.RequireRole("admin")).Get("/admin", adminHandler)
r.With(authz.RequireScope("vm:read")).Get("/vms", listVMs)
```

通过 `Options.RolePolicy` 或 `NewMiddleware(service, policy)` 配置角色层级。

admin-only 应用只有一个共享凭据且需要 cookie refresh session 时，使用 `auth/http`。

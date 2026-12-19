# EiluneKit

**资源：** [English](README.md)。

EiluneKit 是一组小型 Go 工具包，覆盖认证、HTTP 服务、Postgres、Redis、日志和少量运行时辅助。按需导入包；这里没有中心化框架。

[`auth/passkey`](auth/passkey/README_CN.md) 提供可选 WebAuthn 注册与登录，协商 ML-DSA-44 / ES256，并按需复用普通 auth 或 RBAC 会话。

## 安装

```bash
go get github.com/Ithildur/EiluneKit@latest
```

需要 Go 1.27 或更高版本。

## 设计

- `auth` 提供通用 principal 辅助和与传输层无关的认证流程。`auth/http` 将默认 session auth flow 适配到 HTTP；`auth/rbac` 和 `auth/rbac/http` 处理多用户 JSON bearer 认证。
- `http/routes` 让路由元数据贴着 handler。`Route` 是数据模型；推荐用 `Blueprint` 构建。`NewHandler` 接收应用提供的中间件和失败响应，构建完整 HTTP handler。
- 内置 auth 是可选模块。应用可以使用自己的中间件、主体、会话和登录路由，见[应用认证接入](http/routes/README_CN.md#应用认证接入)。
- `tools/openapi` 可选地把最终路由元数据生成经过校验的 OpenAPI 3.1 JSON。handler 仍是普通 `net/http` handler，不做运行时 schema 校验。
- `http/static` 从项目内相对路径（例如 `dist`、`web/dist`）挂载静态文件和 SPA。
- `postgres/migration` 使用 Goose 显式执行 Postgres 迁移，并提供 session advisory lock，以及待执行迁移和超前 schema 检查。

## 使用

不使用 Redis 或 Postgres 的单进程最小认证组合：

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

固定口令认证会忽略请求中的 username；密码匹配时返回配置的 user ID。`POST /auth/login` 仍必须提供 `persistence`，取值为 `session` 或 `persistent`。

该组合使用单进程内 session store；多实例之间不共享 session，进程重启后 session 会失效。

两种内置会话存储默认每个用户最多保留 255 个未过期会话。正数指定上限，零表示不限。传入负数时，`authstore.NewMemoryStoreWithLimit` 会 panic，`redissession.NewWithLimit` 返回错误。以下示例禁用上限。

```go
memoryStore := authstore.NewMemoryStoreWithLimit(0)
redisStore, err := redissession.NewWithLimit(client, redissession.Options{}, 0)
if err != nil {
	return err
}
```

容量检查和创建原子执行。过期会话不占名额；已有会话保留，仍可刷新或吊销。用户会话已满时不能新增：直接调用返回 `authstore.ErrSessionLimitReached`，两个 auth HTTP 入口均返回普通的 `401 unauthorized` / `invalid credentials`。被拒绝的登录不会返回 token 或设置 cookie。

内存上限作用于单个 store 实例；Redis 上限作用于配置的命名空间，所有写入方必须采用相同策略。自定义 `SessionStore` 自行负责容量策略。计数包含已保存且未过期的 session-only 会话；关闭浏览器不会吊销服务端状态。这不是全局内存配额。

从包文档开始：

- `http/routes/README_CN.md`：路由声明、`Blueprint`、`NewHandler` 和更底层的 `Route`/`Mount`
- `http/middleware/README_CN.md`：请求 ID、恢复、CORS、压缩、访问日志和限制
- [http/response/README_CN.md](http/response/README_CN.md)：JSON 错误预设、覆盖和新增业务 handler
- `auth/http/README_CN.md`：面向 `chi` 的单用户 cookie 认证端点和 Bearer 中间件
- `auth/rbac/http/README_CN.md`：多用户 JSON bearer 认证端点和角色 / scope 中间件
- `postgres/README_CN.md`：GORM、pgx 连接辅助和显式 schema 迁移
- `redis/README_CN.md`：Redis client 构造与 TLS 选项

## 包布局

- `auth`：通用 principal 辅助、与传输层无关的认证 service、凭据接口、固定密码辅助和登录锁定基础能力
- `auth/rbac`：多用户认证 service、principal 加载、角色策略、登录锁定、API token 和审计 hook 契约
- `auth/http`：默认 session auth handler、Bearer 中间件、登录限流、可选登录锁定和会话吊销端点
- `auth/rbac/http`：JSON bearer 认证 handler 和 RBAC 中间件
- `auth/jwt`：由 `auth/store` 支撑的 access / refresh JWT 签发与校验
- `auth/session`：cookie 与 CSRF 辅助
- `auth/store`：session / token 状态接口与 memory store
- `auth/store/redissession`：Redis 版认证 session store
- [`captcha`](captcha/README_CN.md)：Cap、Turnstile 和 reCAPTCHA token 验证
- `captcha/http`：可选 CAPTCHA 中间件及内置登录保护
- `http/decoder`：JSON 请求解码辅助
- `http/middleware`：请求 ID、恢复、CORS、压缩、RequireJSONBody、访问日志和限制
- `http/response`：JSON 写入函数和可选错误 handler
- `http/routes`：声明式路由、请求与响应契约和运行时挂载
- `http/static`：静态文件与 SPA 挂载辅助
- `postgres/dbtypes`：薄数据库类型别名
- `postgres/gorm`：Postgres DSN 与 `*gorm.DB` 辅助
- `postgres/migration`：基于 Goose 的 Postgres 迁移执行与 schema 版本检查
- `postgres/pgx`：Postgres DSN 与 `*pgxpool.Pool` 辅助
- `redis`：Redis 客户端辅助
- `logging`：基于 `slog` 的日志辅助
- `appdir`：应用 home 目录发现
- `contextutil`：context 与超时辅助
- `clientip`：客户端 IP 提取辅助
- `tools/openapi`：可选的 OpenAPI 3.1 生成与校验

## 文档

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

## 开发

在仓库根目录运行测试：

```bash
go test ./...
```

## 许可证

MIT。见 `LICENSE`。

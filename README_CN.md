# EiluneKit

[English](README.md) · [变更记录](CHANGELOG.md) · [安全策略](SECURITY_CN.md)

EiluneKit 是一组可独立使用的 Go 工具包，提供认证、HTTP 路由、Postgres、Redis 和日志功能。需要 Go 1.27 或更高版本。

## 快速开始

在空目录中安装最新发布版，启动一个使用固定口令和内存会话的本地服务。

```bash
go mod init example.com/dashboard
go get github.com/Ithildur/EiluneKit/auth/http@latest
```

将以下代码保存为 `main.go`。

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

签名密钥去除首尾空白后至少要有 32 字节。以下命令用 OpenSSL 生成临时密钥，示例口令仅供本机演示。

```bash
go mod tidy
SIGNING_KEY="$(openssl rand -hex 32)" ADMIN_PASSWORD=local-demo go run .
```

在另一个终端登录。固定口令认证只校验密码，成功后使用配置的用户 ID `dashboard-admin`。

```bash
curl -i http://127.0.0.1:18080/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"local-demo","persistence":"session"}'
```

成功时返回 `200`、访问令牌和 CSRF 令牌，并设置两个 Cookie。刷新和退出见 [Cookie 认证](auth/http/README_CN.md#客户端会话流程)。

## 包文档

| 包 | 用途 |
|---|---|
| [`auth/http`](auth/http/README_CN.md) | Cookie 会话、Bearer 中间件和登录锁定 |
| [`auth/rbac`](auth/rbac/README_CN.md) | 用户、角色、权限范围和 API Token |
| [`auth/rbac/http`](auth/rbac/http/README_CN.md) | Bearer 登录、令牌轮换和授权 |
| [`auth/passkey`](auth/passkey/README_CN.md) | WebAuthn 注册、登录和凭据存储 |
| [`captcha`](captcha/README_CN.md) | Cap、Turnstile 和 reCAPTCHA 验证 |
| [`http/routes`](http/routes/README_CN.md) | 强类型 Blueprint、路由和 OpenAPI 3.1 生成 |
| [`http/middleware`](http/middleware/README_CN.md) | CORS、压缩、日志、异常恢复和请求限制 |
| [`http/response`](http/response/README_CN.md) | JSON 响应与错误处理 |
| [`http/static`](http/static/README_CN.md) | 静态文件和 SPA 路由 |
| [`postgres`](postgres/README_CN.md) | pgx、GORM 和数据库迁移 |
| [`redis`](redis/README_CN.md) | Redis 客户端、TLS 和会话存储 |
| [`logging`](logging/README_CN.md) | 基于 slog 的结构化日志 |

使用发布版时，请在对应的 Git tag 下查阅文档。要运行 `main` 分支的示例，可执行 `go get github.com/Ithildur/EiluneKit@main`。

HTTP 服务也可接入[应用自己的认证中间件](http/routes/README_CN.md#应用认证接入)。使用挂载时的同一组路由，单独运行 [`tools/openapi`](http/routes/README_CN.md#openapi-31) 即可生成 OpenAPI 契约。

## 会话容量

内存会话由单个进程持有，重启后失效。多实例部署可使用 [Redis 会话存储](redis/README_CN.md#会话存储)，共享命名空间的写入方必须采用相同的容量策略。

两种内置存储默认每个用户最多保留 255 个未过期会话。用 `authstore.NewMemoryStoreWithLimit` 或 `redissession.NewWithLimit` 指定上限，零表示不限。负数会使前者 panic，后者返回错误。自定义 `SessionStore` 自行决定容量策略。

容量检查与创建原子执行。达到上限时，已有会话仍可刷新或吊销，新建会话返回 `authstore.ErrSessionLimitReached`。两个内置 HTTP 适配器均返回 `401 unauthorized` 和 `invalid credentials`，不签发令牌或设置 Cookie。关闭浏览器不会吊销服务端会话，未过期的临时会话仍占用名额。

## 开发

在仓库根目录运行 `go test ./...`。

## 许可证

[MIT](LICENSE)。

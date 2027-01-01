# http/routes

`http/routes` 让路由元数据贴着 handler，并构建由 `chi` 驱动的标准 HTTP handler。

## 使用

用 `routes.Blueprint` 声明路由。蓝图方法配置整组路由，端点选项只配置当前路由。没有组配置时直接使用 `routes.NewBlueprint()` 或 `Blueprint` 零值。

```go
api := routes.NewBlueprint()
api.Tags("api")
api.Get("/users", "List users", listUsers, routes.Tags("users"))
return api.MountAt(router, "/v1")
```

`Get` 等强类型方法依次接收路径、摘要、处理函数和可选的端点选项。可以在注册端点之前或之后设置组配置。`Routes`、`RoutesAt`、挂载和导出都使用当时的配置，之前生成的副本和已挂载的处理函数保持不变。

用 `parent.Include("/api", child)` 复制子蓝图当时的路由和配置，用 `parent.Add(list...)` 复制已有的路由切片。`routes.Route` 可接收任意 `http.Handler`。子蓝图后续的修改不会传递给父蓝图。

- 父蓝图只补齐缺失的策略。`parent.Auth(routes.AuthRequired)` 保留显式的 `AuthPublic`，`routes.IncludeAuth` 则覆盖本次复制的所有路由的认证要求。
- 中间件从外到内依次为父蓝图、`IncludeMiddleware`、子蓝图、端点。同一层的 `Use` 按声明顺序执行。
- 标签按父蓝图、子蓝图、端点、`IncludeTags` 的顺序追加。

## 完整 HTTP handler

使用 `NewHandler` 构建标准 `http.Handler`，应用代码不需要创建 chi 路由器。先声明和组合路由，再将最终路径传入构造函数：

```go
root := routes.NewBlueprint()
root.Include("/api", api)

handler, err := routes.NewHandler(root.Routes(), routes.HandlerOptions{
	Middleware: []routes.Middleware{
		middleware.RequestID,
		middleware.AccessLog(middleware.AccessLogOptions{Logger: logger}),
		middleware.Recover(middleware.RecoverOptions{Logger: logger}),
		apiBoundary,
	},
	NotFound:         http.HandlerFunc(notFound),
	MethodNotAllowed: http.HandlerFunc(methodNotAllowed),
	Unauthorized:     http.HandlerFunc(unauthorized),
})
if err != nil {
	return err
}

server := &http.Server{
	Addr:              ":8080",
	Handler:           handler,
	ReadHeaderTimeout: 5 * time.Second,
}
```

`api`、`apiBoundary` 和失败响应 handler 由应用提供。构造函数创建一个扁平的 chi 路由器，复用 `MountWithOptions` 的校验、冲突检查和认证保护。无效声明按下文契约返回错误或 panic。不会自动安装任何中间件。

可选的 JSON 失败响应、覆盖预设和新增业务错误范例见 [http/response](../response/README_CN.md)。

| 配置 | 契约 |
|---|---|
| `Middleware` | 按声明顺序从外向内执行，反向退出。覆盖成功和未匹配请求，也覆盖空路由表；忽略 nil 项。 |
| `NotFound` | 接收未匹配的路径；nil 使用标准纯文本 404。 |
| `MethodNotAllowed` | 接收方法不匹配的请求；调用前根据匹配的已注册方法设置 Allow，按字母顺序排列。nil 返回无响应体的 405；不会从 GET 推断 HEAD 或 OPTIONS。 |
| `Unauthorized` | 与 `MountOptions.Unauthorized` 相同；nil 保留 JSON 401 保护。 |

在启动阶段构建 handler。后续修改传入的切片不会重新配置 handler；应用提供的 handler 和中间件本身必须支持并发请求。

请求边界策略放入 `HandlerOptions.Middleware`。仅针对 API 的策略应由应用中间件匹配 `/api` 或 `/api/` 前缀，再设置缓存响应头或应用 `LimitBody`。`Blueprint.Use` 和 `routes.IncludeMiddleware` 只包装端点，不覆盖路由匹配失败。请求体上限在读取时生效，不预读请求体，也不会自动将 404/405 替换为 413。

SPA 兜底应通过 `NotFound` 接入，不要在 API 端点旁注册全局 `/*`。应用的失败响应 handler 决定哪些路径返回 JSON 错误、静态文件或页面，使兜底不参与方法匹配和路由冲突检查。可复用中间件见 [http/middleware](../middleware/README_CN.md)。

## 路径

非空端点路径和路由前缀都以单个 `/` 开头，例如 `Get("/users", ...)` 配合 `MountAt(router, "/api")`。前缀不能以 `/` 结尾；不添加前缀时使用 `""`。两类参数都不接受首尾空白。

路径按 `prefix + path` 组合。空端点表示前缀本身，`"/"` 表示其带尾斜线的端点。组合后的路径不能为空：HTTP 根路由使用 `"/"`。

| 前缀 | 端点路径 | HTTP 路径 |
|---|---|---|
| `""` | `"/"` | `/` |
| `"/api"` | `""` | `/api` |
| `"/api"` | `"/"` | `/api/` |
| `"/api"` | `"/users"` | `/api/users` |
| `"/api"` | `"/users/"` | `/api/users/` |

`Route.Path` 使用同一套端点语法。`RoutesAt("/api")` 和 `WithPrefix("/api", ...)` 生成 `/api/users` 这样的路径，可以用空前缀直接挂载并导出文档。斜线或空白格式无效时，Blueprint 声明和组合方法会 panic，挂载和导出函数返回错误。允许声明空端点，但组合后的路径必须非空；挂载和导出也会拒绝空的最终路径。

完整的 chi 路由模式在挂载时检查；chi 的语法校验遇到 `/users/{id` 这样的错误模式会 panic。Blueprint 声明和组合方法，以及 `ExportJSON`、`ExportMarkdown` 摘要导出不校验完整路由模式。

同一前缀可以分多次挂载。Kit 按 HTTP 方法检查本批路由与目标 router 的 `Routes()` 快照；重复路由和通配符冲突会在写入本批路由前 panic，消息包含冲突路径。

- `/users/{id}/posts` 与 `/users/{name}/profile` 冲突：共享参数位置必须统一命名。
- `/files/*` 与 `/files/download`、`/files/{name}` 或 `/files/` 冲突；`/files` 可以单独注册。
- `/users/{id}` 与 `/users/me` 可以共存，静态路径优先；不同 HTTP 方法独立检查。

路径保持 chi 语法。正则和参数分隔符保留 chi 的分支规则；正则只按 chi 的锚点规则规范化，不推断不同表达式的等价性。

通过 Kit 注册应用端点才能执行这些检查。直接调用 chi 注册会绕过校验；chi 隐藏的 `Mount` 转发别名不在检测范围内。向现有子路由添加端点时，将该子路由传给 Kit。

## Blueprint

`NewBlueprint()` 的 `Get`、`Post`、`Put`、`Patch`、`Delete` 和 `Handle` 从 `func(context.Context, Req) (Resp, error)` 推导请求和响应类型。无输入时使用 `struct{}`。

```go
type itemBody struct {
	Name string `json:"name"`
}

type renameRequest struct {
	Tenant string   `path:"tenant"`
	ID     int64    `path:"id" min:"1"`
	Notify bool     `query:"notify" default:"true"`
	Trace  string   `header:"X-Trace,required"`
	Body   itemBody `body:"json"`
}

type itemResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func rename(ctx context.Context, req renameRequest) (itemResponse, error) {
	return items.Rename(ctx, req.Tenant, req.ID, req.Body.Name, req.Notify, req.Trace)
}
```

```go
api := routes.NewBlueprint()
api.Patch("/items/{id}", "Rename item", rename,
	routes.OperationID("renameItem"),
	routes.Use(middleware.LimitBody(1<<20)),
)
routeList := api.RoutesAt("/tenants/{tenant}")
handler, err := routes.NewHandler(routeList, routes.HandlerOptions{})
```

示例中 `items` 由应用提供。请求 `PATCH /tenants/acme/items/42?notify=false` 携带 `X-Trace`、`Content-Type: application/json` 和 `{"name":"kit"}` 时，处理函数收到 `ID=42`、`Tenant="acme"`、`Notify=false` 和 `Body.Name="kit"`。

- 编译器检查函数签名。注册时解析标签和默认值，非结构体请求、来源冲突、缺少标签或不支持的参数类型会 panic。只有导出字段可以声明输入绑定。每个导出字段声明一个来源，忽略字段用 `json:"-"`。
- 注册时检查请求和响应结构体中的 JSON 字段名冲突，包括嵌套结构体。为避免调用业务解码方法，带自定义解码器的类型跳过这项检查。未导出的嵌入字段需用 `json:"-"` 排除。自定义 JSON 解码方法应在请求体类型（如 `itemBody`）上实现。
- 挂载时按名称核对 `path` 标签和最终路径，名称必须唯一，字段顺序不限。端点自身的路径参数通过 `path` 绑定，通配符用 `path:"*"`。仅由中间件等组件读取的具名参数可通过 `routes.Parameters` 声明。动态前缀参数可用 `path` 绑定，未声明时自动推导为必填字符串。
- `path`、`query`、`header` 支持字符串、布尔值、十进制有符号和无符号整数（不含 `uintptr`）、有限浮点数和 `uuid.UUID`。查询参数和请求头只接收单值，缺失时使用零值或 `default`。加 `,required` 要求该参数存在，不能同时声明默认值。
- `query`、`header` 还支持上述类型的单层指针。给 `Enabled *bool` 添加 `query:"enabled"` 时，缺失得到 `nil`，`?enabled=false` 得到指向 `false` 的指针。对 `*string`，`?text=` 得到指向空字符串的指针。每个请求独立持有指针值，包括默认值。OpenAPI 使用底层类型，通过 `required` 表示是否必填。
- 数值型 `path`、`query`、`header` 参数可用 `min` 和 `max` 声明范围，包含边界。两者均可省略，也可单独或组合使用。例如 `query:"limit" min:"1" max:"100" default:"20"` 接受 1 到 100，单独的 `max:"0"` 允许有符号字段取零或负数。OpenAPI 只为声明的边界生成 `minimum`、`maximum`。
- 字段不支持范围约束、边界无法按字段类型解析、`min > max` 或显式默认值越界时，注册会 panic。范围约束不影响参数是否必填。可选参数缺失且没有默认值时保留零值。
- 请求头名称必须是合法的 HTTP token。`header:"Host"` 读取 `Request.Host`。HTTP 处理函数可以绑定 `Accept`、`Authorization` 和 `Content-Type`。可选的 OpenAPI 生成器会拒绝将这三个名称声明为请求头参数。需要生成文档时，通过 `routes.HTTP(ctx).Request.Header` 或中间件读取它们，并单独声明媒体类型或安全方案。
- JSON 请求和响应中的时长需要明确单位。注册时拒绝直接使用 `time.Duration`。可使用 `TimeoutMS int64` 这样的整数字段，或自定义 JSON 编码或解码的类型。
- 只接收 JSON 时，可直接用带 `json` 标签的结构体（如 `itemBody`）作为请求类型。同时绑定 `path`、`query` 或 `header` 参数时，将请求体放在一个带 `body:"json"` 标签的字段中。顶层 `json` 字段与其他输入来源混用会在注册时 panic。
- JSON 请求体不能为 null。默认区分字段名大小写，忽略未知字段，缺失字段取零值。用 `LimitBody` 限制请求体大小。参数或 JSON 错误默认返回 400，超出请求体大小限制返回 413，媒体类型错误返回 415。

在 Blueprint 上启用严格 JSON 绑定后，可以为个别端点关闭。

```go
api := routes.NewBlueprint()
api.StrictJSON(true)
api.Post("/items", "Create item", createItem)
api.Post("/webhook", "Receive event", receiveEvent, routes.StrictJSON(false))
```

严格模式将未知字段映射为 `InvalidJSON`，包括默认匹配规则下的大小写错误和嵌套结构体中的未知字段。缺失字段仍取零值。JSON v2 的显式规则继续生效，`case:ignore` 允许其他拼写，`json:",embed"` 的兜底 map 按值类型接收额外字段。

OpenAPI 对普通请求结构体按绑定策略描述额外字段，严格模式生成 `additionalProperties: false`。兜底 map 的值类型决定额外字段的 Schema。`case:ignore` 字段只公布标签中的标准拼写。手动解码的请求体、替换模型和自定义解码器接管的子树不继承宽松策略。自定义解码器的实际规则可通过 `JSONSchema` 声明。

### 绑定整个 JSON 请求体

带 `body` 标签的导出字段接收整个 JSON 值，字段名不会在请求体中增加一层包装。声明多个 `body` 字段会在注册时 panic。

```go
type cancelRequest struct {
	ID   int      `path:"id"`
	Body struct{} `body:"json"`
}

type removeRequest struct {
	ID   int            `path:"id"`
	Body *DeleteOptions `body:"json,optional"`
}

type actionRequest struct {
	Action string         `path:"action"`
	Body   jsontext.Value `body:"json"`
}

api.Post("/jobs/{id}/cancel", "Cancel job", cancel, routes.StrictJSON(true))
api.Delete("/items/{id}", "Delete item", remove)
api.Post("/actions/{action}", "Run action", run)
```

| 请求模型 | 无请求体 | `{}` | JSON `null` |
| --- | --- | --- | --- |
| `struct{}` 或只有参数 | 跳过绑定 | 跳过绑定 | 跳过绑定 |
| 启用严格模式的 `cancelRequest` | 400 | 接受 | 400 |
| `removeRequest` | `Body == nil` | 满足 `DeleteOptions` 的约束时为非 nil | 400 |

`body:"json"` 支持值或单层指针，`body:"json,optional"` 要求单层指针。两者与纯 JSON 请求使用相同的解码配置和错误映射。严格模式下，标记为 `body:"json"` 的 `struct{}` 字段只接受空对象。顶层数组可用切片接收。需要原始 JSON 时，使用 `encoding/json/jsontext` 包的 `jsontext.Value`，由处理函数决定如何解释。

有请求体时必须使用 `Content-Type: application/json`。只含空白字符的请求体无效。可选请求体长度未知时，读取首字节前遇到 EOF 表示无请求体。明确指定了不支持的媒体类型时，Kit 在读取前拒绝请求。未指定媒体类型时，Kit 等待首字节或 EOF。

OpenAPI 使用字段的底层类型，根据标签设置 `requestBody.required`。可选指针表示请求体是否存在，顶层 JSON `null` 始终无效。`routes.JSONBody` 只修改文档契约。

### JSON 限制与自定义解码

```go
api := routes.NewBlueprint()
api.JSONOptions(decoder.JSONOptions{
	DisallowUnknownFields: true,
	ValidateFields:        true,
	RejectNull:            true,
	MaxDepth:              12,
	MaxCollection:         100,
	MaxStringLength:       4096,
	MaxKeyLength:          128,
})
api.Post("/items", "Create item", createItem, routes.StrictJSON(false))
api.Post("/events", "Receive event", receiveEvent,
	routes.JSONOptions(decoder.JSONOptions{MaxDepth: 8}),
	routes.JSONDecoder(decodeEvent),
	routes.JSONBody(routes.SchemaOf[EventInput]("EventInput"), true),
)
```

`api.JSONOptions` 和 `routes.JSONOptions` 会替换整份 JSON 配置，包括零值。传入 `decoder.JSONOptions{}` 可清空继承的限制。后续的 `StrictJSON` 只改变未知字段策略。解码器独立继承。负数上限会在配置蓝图或注册端点时 panic，直接调用 `decoder.DecodeJSONBodyWithOptions` 时返回配置错误。

内置解码器将最外层对象或数组计为第一层。每个对象、数组独立计算成员数或元素数。字符串值与键名分别限制 JSON 反转义后的 UTF-8 字节数。`RejectNull` 对所有位置生效，包括忽略的成员和数组元素。强类型请求体本身始终禁止 null。

`ValidateFields` 在每个对象结束时检查必填成员，包括数组和映射中的对象。带 `omitempty` 或 `omitzero` 的字段以及经嵌入指针提升的字段可以省略。零、`false` 和空字符串都是已提供的值。未开启 `RejectNull` 时，指针、接口和 `jsontext.Value` 允许 null，其他字段和集合元素拒绝 null。带自定义解码方法的类型自行处理内部结构。

| 字段 | 可省略 | 仅开启 `ValidateFields` 时允许 null |
| --- | --- | --- |
| `Count int` | 否 | 否 |
| `Count int` 带 `omitzero` | 是 | 否 |
| `Name *string` | 否 | 是 |
| `Name *string` 带 `omitempty` | 是 | 是 |

首个缺失字段触发 `InvalidJSON`。在绑定错误映射器中，可通过 JSON Pointer 定位该字段，路径包含数组下标和转义后的映射键。对于 `/items/3/name`，`LastToken()` 返回 `name`。

```go
if field, ok := errors.AsType[*json.SemanticError](e); ok && errors.Is(field, decoder.ErrMissingField) {
	return routes.JSONError(400, map[string]string{"missing": string(field.JSONPointer)})
}
```

默认配置和仅拒绝未知字段时直接使用 JSON v2。启用额外限制后，Kit 在解码时检查读入的字节并保留原文供错误诊断。目标为零值且没有自定义解码方法的合法请求只需完整解析一次。调用自定义解码方法或更新非零目标前会先检查 token。

绑定失败后，Kit 只复查已收到的字节。其中的重复键或超限错误可能优先于类型不匹配或未知字段。后续上传的错误不会覆盖本次拒绝。字符串和键的解码字节数超过上限时，即使 token 尚未结束也可提前拒绝。使用 `middleware.LimitBody` 限制总字节数。

在 HTTP/1.x 长连接上，Kit 在路由匹配、认证、限流、验证码校验、媒体类型检查或强类型绑定阶段拒绝上传时，会请求启用全双工，让 `net/http` 在读完剩余请求体前发送响应。响应写入器的包装层需要支持 `EnableFullDuplex` 或通过 `Unwrap` 暴露底层写入器。HTTP/1.1 的单个分块未传完时，`net/http` 仍可能等待读取更多字节。请通过 `http.Server.ReadTimeout` 限制读取慢速上传的时间，包括返回响应后读取剩余正文的时间。

`api.JSONDecoder` 和 `routes.JSONDecoder` 接受 `func(*http.Request, any, decoder.JSONOptions) error`。Kit 先检查参数、请求体是否存在和媒体类型。解码器负责按最终配置解码恰好一个 JSON 值。目标参数是请求体指针的地址。遇到 JSON null 时，保持该指针为 nil。纯 JSON 请求类型为 `T` 或 `body` 字段类型为 `T`、`*T` 时，目标类型均为 `**T`。可选请求体缺失时，Kit 不调用解码器。调用 `decoder.DecodeJSONBodyWithOptions(r, dst, opts)` 可复用内置检查。包装错误时需保留请求取消和超限原因。

即使关闭 `ValidateFields`，OpenAPI 仍会推导必填成员。对内置解码器推导的请求模型，OpenAPI 会应用 `maxItems`、`maxProperties` 和非空约束。显式 `jsonschema:"nullable"` 与 `ValidateFields` 或 `RejectNull` 冲突时，生成失败。嵌套深度和字节上限不会转换为字符长度约束。替换解码器后，由应用使用 `JSONBody`、`JSONSchema` 或 `JSONSchemaAlias` 描述实际传输格式。文档选项不改变绑定行为。

### 强类型返回值

JSON v2 仅使用 `omitempty` 时仍输出数值零和 false。普通数值和布尔字段使用 `omitzero` 可省略这些值，并将响应字段标为可选。

用 `struct{}` 表示空输入或空输出。请求类型为 `struct{}` 时无需绑定参数。响应类型为 `struct{}` 时成功默认返回 204 空响应，其他类型默认返回 200 JSON。OpenAPI 使用相同的状态码和响应体。

```go
type deleteRequest struct {
	ID int64 `path:"id"`
}

func deleteItem(ctx context.Context, req deleteRequest) (struct{}, error) {
	return struct{}{}, items.Delete(ctx, req.ID)
}

func logout(ctx context.Context, _ struct{}) (struct{}, error) {
	return struct{}{}, sessions.Logout(ctx)
}
```

```go
api.Post("/items", "Create item", createItem, routes.SuccessStatus(http.StatusCreated))
api.Delete("/items/{id}", "Delete item", deleteItem)
api.Post("/logout", "Log out", logout)
```

注册时用 `routes.SuccessStatus` 设置默认成功状态码。例如，返回 `struct{}` 时可用 `routes.SuccessStatus(http.StatusOK)` 发送 200 和 JSON 对象 `{}`。默认响应声明冲突、状态码超出 200–299、默认使用 204 或 205 但返回类型不是 `struct{}`，或在原生 HTTP 处理函数上使用 `routes.SuccessStatus`，都会在注册时 panic。额外响应可以描述中间件的行为，不受处理函数返回类型限制。强类型路由注册和 OpenAPI 生成均拒绝为 1xx（含 `1XX`）、204、205 和 304 声明响应体。

使用 `routes.Error(status, code, message)` 指定业务错误的 HTTP 状态码和公开的 JSON 字段。

```go
if errors.Is(err, ErrItemNotFound) {
	return itemResponse{}, routes.Error(http.StatusNotFound, "item_not_found", "找不到该条目")
}
```

需要自定义 JSON 错误体时使用 `routes.JSONError`。例如，在处理函数中返回 `itemResponse{}, routes.JSONError(409, conflict{Detail: "条目重复", Result: item})`，并在端点声明 `routes.JSONResponse(409, "Conflict", routes.SchemaOf[conflict](""))`。传入的响应体会直接发送给客户端，只应包含公开数据。

两种错误用 `%w` 包装后都保留原始状态码和响应体，包装信息不会发送给客户端。默认情况下，普通错误、超出 400–599 的错误状态码和响应编码失败均返回 500 `internal_error`。

请求取消后，处理函数可直接返回 `ctx.Err()` 或用 `%w` 包装它。请求上下文和返回错误都表示 `context.Canceled` 时，Kit 不写入响应，并丢弃暂存的响应头和 Cookie。仅取消业务子上下文时，直接返回该错误仍会得到 500。显式的 `routes.Error` 或 `routes.JSONError` 优先，`context.DeadlineExceeded` 未显式映射时仍返回 500。

强类型 JSON 端点自动在 OpenAPI 中声明 `4XX` 和 `5XX`，共用 `response.ErrorResponse` 结构。上例的 404 默认由 `4XX` 覆盖。要在文档中单独列出 404，可添加 `routes.JSONResponse(http.StatusNotFound, "Item not found", routes.SchemaOf[response.ErrorResponse](""))`。具体状态码优先于范围，文档选项不改变实际响应。

对于强类型 HEAD 端点，OpenAPI 保留响应描述和响应头，省略所有响应体，包括显式声明的响应体。

### 应用错误

```go
type Problem struct {
	Code      string `json:"code"`
	RequestID string `json:"request_id"`
}

api := routes.NewBlueprint()
api.Use(middleware.RequestID)
api.ErrorSchema(routes.SchemaOf[Problem]("Problem"))
api.MapError(func(r *http.Request, err error) error {
	id := middleware.RequestIDFromContext(r.Context())
	if errors.Is(err, ErrConflict) {
		return routes.JSONError(409, Problem{"conflict", id})
	}
	return routes.JSONError(500, Problem{"internal_error", id})
})
```

端点通过 `routes.MapError` 和 `routes.ErrorSchema` 覆盖默认值。显式 HTTP 错误保留状态码和响应体。映射器接收其他业务错误，结果或错误响应编码失败时接收 `*routes.EncodingError`，可通过 `errors.AsType` 检查原因。返回 nil 或无法识别的错误时发送内置 500。若编码失败的替代响应也无法编码，Kit 直接发送固定 500。响应提交后的写入错误无法重新映射。

错误模型适用于自动声明的 `4XX`、`5XX`、400、413、415 和 500，显式声明优先。模型只影响文档。要统一错误信封，还应配置下文的绑定错误映射，以及直接写入响应的中间件和认证处理函数。

### 请求绑定错误

用 `api.MapBindingError` 为 Blueprint 设置默认映射，用 `routes.MapBindingError` 在单个强类型端点覆盖。`Include` 和 `Add` 保留路由已有的映射。返回 `routes.Error` 或 `routes.JSONError` 自定义响应，返回 `nil` 使用框架内置响应。要复用默认映射，像下面这样显式调用它。

```go
mapBindingError := func(_ *http.Request, f routes.BindingError) error {
	if f.Kind == routes.InvalidParameter && f.Source == routes.SourcePath && f.Name == "id" {
		return routes.Error(422, "invalid_id", "Invalid item ID")
	}
	return nil
}
api := routes.NewBlueprint()
api.MapBindingError(mapBindingError)
api.Patch("/tenants/{tenant}/items/{id}", "Rename item", rename,
	routes.Use(middleware.LimitBody(1<<20)),
	routes.MapBindingError(func(r *http.Request, f routes.BindingError) error {
		if f.Kind == routes.InvalidJSON {
			return routes.Error(400, "bad_payload", "Invalid request body")
		}
		return mapBindingError(r, f)
	}),
)
```

`BindingError` 实现 `error`，可用 `errors.Is` 和 `errors.AsType` 检查底层错误。`Err` 可能为 nil，也可能包含敏感输入。查询串格式错误或请求体出错时 `Name` 为空。`Source` 使用 `BindingSource`，OpenAPI 的 `Parameter.In` 使用 `ParameterLocation`。

对 `InvalidJSON` 可检查 `*jsontext.SyntacticError`、JSON v2 的 `json.ErrUnknownName`，或 `decoder` 包中的 `ErrNull`、`ErrMaxDepth`、`ErrMaxCollection`、`ErrMaxStringLength` 和 `ErrMaxKeyLength`。后五种错误也匹配 `decoder.ErrInvalidJSON`。解码前发现请求体缺失时，底层错误为 nil。`*http.MaxBytesError` 和 `decoder.ErrBodyTooLarge` 都映射为 `BodyTooLarge`。

| 错误类别 `Kind` | 来源 `Source` | 内置响应 |
|---|---|---|
| `InvalidQuery`（查询串格式错误） | `SourceQuery` | 400 `invalid_query` |
| `MissingParameter`（缺少必填参数）、`RepeatedParameter`（重复参数） | `SourceQuery`、`SourceHeader` | 400 `invalid_parameter` |
| `InvalidParameter`（转换失败或数值越界） | `SourcePath`、`SourceQuery`、`SourceHeader` | 400 `invalid_parameter` |
| `InvalidJSON`（含缺少必填请求体或顶层值为 null） | `SourceBody` | 400 `invalid_json` |
| `UnsupportedMediaType`（媒体类型不支持） | `SourceBody` | 415 `unsupported_media_type` |
| `BodyTooLarge`（请求体超限） | `SourceBody` | 413 `body_too_large` |

绑定遇到首个错误就停止，不调用业务处理函数。声明了查询参数时先解析查询串，再按结构体字段顺序绑定参数，随后检查请求体是否存在、媒体类型是否匹配，最后在配置的大小限制内解码。中间件或认证提前返回的响应不经过此回调。

每个参数转换成功后立即检查范围，越界时 `BindingError.Err` 为 `strconv.ErrRange`。上例中，`id=0` 在绑定器读取请求体前就会被拒绝，即使 JSON 格式错误也返回 `422 invalid_id`。如果去掉 `min:"1"`，零是合法整数，此时 JSON 格式错误会返回 `400 bad_payload`。映射器无法改变校验顺序。若请求已取消且解码返回取消错误，Kit 跳过映射器，不写入响应。

### 访问 HTTP 请求和响应

用 `routes.HTTP(ctx).SetStatus` 选择本次请求的最终状态码。例如，更新成功时返回 200 和更新后的条目，冲突时返回 409 和当前条目，内容未变化时返回 204 空响应。

```go
type putRequest struct {
	ID   int64    `path:"id"`
	Body itemBody `body:"json"`
}

func putItem(ctx context.Context, req putRequest) (itemResponse, error) {
	h := routes.HTTP(ctx)
	item, changed, err := items.Put(ctx, req.ID, req.Body)
	if errors.Is(err, ErrConflict) {
		h.SetStatus(http.StatusConflict)
		return item, nil
	}
	if err != nil {
		return itemResponse{}, err
	}
	if !changed {
		h.SetStatus(http.StatusNoContent)
	}
	return item, nil
}
```

示例中的 `items.Put` 在冲突时返回当前条目。如果改为返回 `routes.Error(409, ...)`，客户端会收到标准的 `code` 和 `message` 字段。OpenAPI 保留注册时的默认状态码。显式声明其他响应后，409 的业务模型优先于 `4XX` 的通用错误模型。

```go
api.Put("/items/{id}", "Update item", putItem,
	routes.OperationID("updateItem"),
	routes.JSONResponse(http.StatusConflict, "Current item", routes.SchemaOf[itemResponse]("")),
	routes.EmptyResponse(http.StatusNoContent, "No changes"),
)
```

`routes.JSONResponse` 会覆盖同一状态码的已有声明。如果多条路径都可能返回 500，声明的模型需涵盖所有可能的响应体，包括可能出现的兜底 `response.ErrorResponse`。

- `h.Request` 是经过中间件处理的请求。进入处理函数时，标签绑定已读取声明的 JSON 请求体。
- `h.SetStatus(code)` 接受 200–599，超出范围会 panic。多次调用以最后一次为准。返回的错误为 nil 时，4xx、5xx 也会发送业务 JSON。动态选择 204、205 或 304 时允许任意返回类型，直接丢弃返回值并跳过编码。HEAD 沿用 GET 的编码和错误处理逻辑，HTTP 服务器会省略响应体。
- `h.Header()` 和 `h.SetCookie(cookie)` 为所选响应暂存响应头和 Cookie，重定向和空响应也会提交。同名字段覆盖中间件的值，`Set-Cookie` 追加。重定向时需显式设置 `Location`。
- 处理函数返回错误或 JSON 编码失败时，框架丢弃暂存的响应头、Cookie 和状态码，保留中间件已设置的响应头。

`routes.HTTP(ctx)` 返回 `*routes.HTTPState`。使用处理函数收到的 `ctx` 或其派生 context，仅在处理函数执行期间同步访问。传入不含该状态的 context 会 panic。中间件和原生 HTTP 处理函数直接使用各自的 HTTP 参数。

### WebSocket

`WebSocket` 绑定 HTTP/1.1 GET 握手参数。无参数时使用 `struct{}`。

```go
type joinRequest struct {
	RoomID int64   `path:"roomID" min:"1"`
	Cursor *uint64 `query:"cursor"`
	Client string  `header:"X-Client,required"`
}

api.WebSocket("/rooms/{roomID}", "Join a room",
	func(w http.ResponseWriter, r *http.Request, req joinRequest) {
		joinRoom(w, r, req.RoomID, req.Cursor, req.Client)
	},
	routes.OperationID("joinRoom"),
)
```

路由中间件和认证先于参数绑定执行。路径、查询和请求头沿用 `Get` 的绑定规则。绑定失败时跳过处理函数，使用 `api.MapBindingError` 或 `routes.MapBindingError` 映射错误。声明请求体、配置端点 JSON 解码选项或使用 `SuccessStatus` 会在注册时 panic。

处理函数接收中间件传入的原始 HTTP 写入器和请求，普通 GET 也会进入处理函数。检查访问权限和来源后，使用所选的 WebSocket 库校验握手并升级连接。Kit 调用处理函数后不再写入响应。消息限制、取消和连接关闭由应用管理。[http.Server.Shutdown](https://pkg.go.dev/net/http#Server.Shutdown) 不会关闭或等待已接管的连接。

`ResolvedResponses` 和 OpenAPI 推导出无响应体的 101 响应及 `Connection`、`Upgrade` 和 `Sec-WebSocket-Accept` 响应头。模型绑定参数时还会声明 400 绑定错误。使用 `routes.Respond` 覆盖已有响应或描述其他握手错误。

### 原生 HTTP 处理函数

需要流式传输或直接控制响应时，在同一个蓝图中注册 `http.Handler`。

```go
api.Add(routes.Route{
	Method:  http.MethodGet,
	Path:    "/events",
	Handler: http.HandlerFunc(streamEvents),
})
```

用 `r.PathValue(name)` 读取路径参数。生成 OpenAPI 时需显式声明端点路径参数，通配符路由暂不支持生成 OpenAPI。

`Blueprint.Routes()` 和 `RoutesAt()` 返回独立的路由副本。挂载时固定强类型配置。之后对副本应用 `routes.SuccessStatus` 或 `routes.MapBindingError` 不影响原蓝图或已挂载的处理函数。应用提供的闭包和中间件仍共享其自身状态。

`Route.Responses` 只保存显式声明。使用 `responses, err := route.ResolvedResponses()` 获取完整契约副本。强类型路由会补齐未声明的成功和错误响应，HEAD 省略所有响应体。先完成配置，再将同一份路由交给挂载和 OpenAPI 生成。两者都会拒绝与默认成功状态码冲突的空响应或响应体。

在启动阶段完成 Blueprint 构建和挂载，开始服务后不再修改路由或中间件配置。同一个 Blueprint 可以挂载到不同前缀，每次挂载的参数绑定相互独立。异步任务应显式接收需要的参数值，不要在路由返回后访问 chi 的路由 context 或继续使用 `ResponseWriter`。

`AuthPublic`、`AuthOptional` 和 `AuthRequired` 会导出为路由元数据。`Mount` 也会在运行时保护 `AuthRequired` 路由，所以认证中间件必须在认证成功后调用 `routes.WithAuthenticated` 标记请求。

## 应用认证接入

认证中间件可以使用应用自己的 session 和 principal，也可以使用可选的 `auth/http`、`auth/rbac/http` 包。资源授权和会话生命周期由应用负责。

传入标准中间件，只在应用认证检查成功后标记请求：

```go
func authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := sessions.Authenticate(r)
		if err != nil {
			writeAuthError(w, r, err)
			return
		}
		ctx := withPrincipal(r.Context(), principal)
		next.ServeHTTP(w, r.WithContext(routes.WithAuthenticated(ctx)))
	})
}

api := routes.NewBlueprint()
api.Auth(routes.AuthRequired)
api.Use(authenticate)
api.Get("/account", "Current account", accountHandler)
err := routes.MountWithOptions(router, "", api.RoutesAt("/api"), routes.MountOptions{
	Unauthorized: http.HandlerFunc(writeUnauthorized),
})
```

这里的 `sessions`、`withPrincipal` 和响应 handler 由应用提供。`MountOptions.Unauthorized` 处理必需认证路由缺少认证标记的情况，不能继续执行端点，也不能覆盖认证中间件已经写出的响应。Nil 使用默认 JSON 401 响应。

`AuthPublic` 和 `AuthOptional` 不会移除已经附加的中间件。登录端点应单独挂载，或使用未附加必需认证中间件的公开 blueprint。`AuthRequired` 只证明已认证；资源授权仍由应用负责。OpenAPI security 元数据需要独立声明实际使用的 cookie/header/Bearer 方案。

## 路由切片

```go
routes.Mount(r, "/api", []routes.Route{
	{
		Method:      http.MethodGet,
		Path:        "/status",
		Summary:     "Get status",
		OperationID: "getStatus",
		Auth:        routes.AuthPublic,
		Responses: map[string]routes.Response{
			"200": {
				Description: "Status",
				Content: routes.Content{
					"application/json": routes.SchemaOf[statusResponse]("Status"),
				},
			},
		},
		Handler: http.HandlerFunc(status),
	},
})
```

## OpenAPI 3.1

可选的 `tools/openapi` 包根据最终路由元数据生成确定且经过校验的 OpenAPI 3.1 JSON，不在运行时校验 HTTP 请求或响应。

```go
spec, err := openapi.Generate(routeList, openapi.Options{
	Title:   "Updater API",
	Version: "1.0.0",
})
```

每个 operation 都需要显式指定全局唯一的 `OperationID`，并声明至少一个响应。`Blueprint` 自动从标签和函数签名推导参数、JSON 请求体、成功及错误响应。`default` 只在绑定时生效。用路由选项补充安全方案和其他响应。具名 `SchemaOf` 会生成稳定的 component。

显式名称优先。自动名称冲突时，生成器逐级添加父目录，例如 `users.id.Result` 和 `orders.id.Result`。宽松请求与禁止额外字段的模型共用结构体时，自动生成的请求组件名会加上 `.Input`。标量集合等不受策略影响的类型仍共用组件。

同一显式名称只能对应一种 Schema。生成器比较定义时忽略对象键的顺序，保留数字原文，因此 `1` 和 `1.0` 视为不同。请求和响应的约束不同时，分别使用 `routes.SchemaOf[Item]("ItemInput")` 和 `routes.SchemaOf[Item]("Item")`。包路径和类型名都相同的不同局部类型也需要单独指定名称。

自动推导的 `path`、`query` 和 `header` 参数按实际绑定类型生成 OpenAPI。即使具名 `uint64` 在 JSON 中编码为字符串，作为参数时仍是整数。`min` 和 `max` 只约束当前参数。JSON schema 自定义方法仍作用于请求体、响应体和显式声明的 schema。

JSON v2 默认将 `[N]byte` 编码为 Base64 字符串。OpenAPI 用 `type: string` 和 `contentEncoding: base64` 描述这种编码。使用自定义编解码器时，可通过 `JSONSchemaAlias()` 指定实际的 JSON 类型，或用 `JSONSchema() *jsonschema.Schema` 提供完整的 schema。要调整自动推导的 schema，可实现 `JSONSchemaExtend(*jsonschema.Schema)`。

声明独立 `$id` 的自定义 Schema 保留自己的 `$defs` 和 `$dynamicRef`。OpenAPI 加载器会按整份文档解析以 `#` 开头的 `$ref`，因此生成器在独立 Schema 内拒绝这类引用。可以内联被引用的 Schema，或不声明独立 `$id`，改用文档级组件。

字段是否必填与能否为 null 相互独立。普通 `Name *string` 必填且允许 null。加上 `omitempty` 或 `omitzero` 后字段可选。请求仍允许 null，除非策略禁止。响应中的 `omitempty` 省略 JSON null，`omitzero` 省略 nil 指针。对于带 `omitzero` 的 `**string`，外层指针非 nil 时，内层 nil 仍可编码为 null。显式 `jsonschema:"nullable"` 允许 null。如果 `JSONSchemaProperty(name string) any` 返回非 nil 值，属性的 Schema 由该值的类型决定。嵌入字段使用声明该字段的结构体上的方法。不同请求约束可能生成独立的具名组件。

请求绑定和 OpenAPI 都遵循 Go JSON v2 的字段选择规则。用 `json:",embed"` 展开具名字段。Go 1.27 忽略 `inline`，因此标有 `json:",inline"` 的具名字段仍保留嵌套结构。嵌入指针为 nil 时，其下的字段可以全部省略。要定制展开后的 Schema，在外层对象上实现 `JSONSchemaExtend`。

用 `JSONSchemaAlias() any` 声明编码后的类型，嵌套使用时也生效。别名链必须终止于具体类型。循环别名或返回无类型的 nil 会使生成失败。比如，编码为十进制字符串的数量类型可返回 `""`。自定义编码改变输出字段时，可用别名描述实际的 JSON 对象。

```go
type Quantity uint64

func (q Quantity) MarshalJSON() ([]byte, error) {
	return json.Marshal(strconv.FormatUint(uint64(q), 10))
}

func (Quantity) JSONSchemaAlias() any { return "" }
```

该方法只描述 schema 类型，不改变 JSON 编码，也不执行运行时验证。生成的 schema 应以真实编码后的 payload 校验，尤其是使用自定义 marshaler 时。

响应头通过 `routes.Response.Headers` 声明，可以使用具名 schema：

```go
routes.Respond("204", routes.Response{
	Description: "Completed",
	Headers: map[string]routes.Header{
		"X-Request-ID": {Required: true, Schema: routes.SchemaOf[string]("")},
	},
})
```

响应头名称必须是合法 HTTP token，并且忽略大小写后唯一。`Content-Type` 通过 `Response.Content` 声明，不放入 `Headers`。响应头声明只描述契约；实际 header 仍由 handler 写入。

生成的 JSON 可交给兼容 OpenAPI 3.1 的 TypeScript 类型和 client 生成器。精简路由摘要使用 `routes.ExportJSON` 或 `routes.ExportMarkdown`。

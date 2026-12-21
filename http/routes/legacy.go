package routes

import "net/http"

// BlueprintLegacy registers net/http handlers with optional positional path values.
// BlueprintLegacy 注册支持可选位置路径参数的 net/http 处理函数。
//
// Deprecated: Use Blueprint for typed endpoints or Route.Handler for direct HTTP access.
// 已弃用。强类型端点使用 Blueprint，原生 HTTP 处理函数使用 Route.Handler。
type BlueprintLegacy struct{ blueprint }

// NewBlueprintLegacy returns a blueprint for HTTP handler functions.
// NewBlueprintLegacy 创建用于 HTTP 处理函数的路由集合。
//
// Deprecated: Use NewBlueprint for typed endpoints or Route.Handler for direct HTTP access.
// 已弃用。强类型端点使用 NewBlueprint，原生 HTTP 处理函数使用 Route.Handler。
func NewBlueprintLegacy(opts ...BlueprintOption) *BlueprintLegacy {
	return &BlueprintLegacy{newBlueprint(opts)}
}

// Handle adds a route.
// Dynamic path values are passed to extra string arguments in route path order.
// Mount and include prefixes are part of that order. Up to 15 values are supported.
// Handlers with extra string arguments infer required string metadata for named path parameters.
// Explicit path parameter metadata takes precedence.
// Panics if fn is nil or path uses invalid endpoint syntax.
// Handle 添加路由。
// 动态 path 值会按路由 path 顺序传给额外的 string 参数。
// Mount 和 include 前缀也属于该顺序，最多支持 15 个值。
// 带额外 string 参数的 handler 会为具名 path 参数推导必填 string 元数据。
// 显式声明的 path 参数元数据优先。
// fn 为 nil 或 path 不符合端点路径语法时 panic。
//
// Deprecated: Use [Blueprint.Handle] for typed endpoints or [Route.Handler] for direct HTTP access.
// 已弃用。强类型端点使用 [Blueprint.Handle]，原生 HTTP 处理函数使用 [Route.Handler]。
func (b *BlueprintLegacy) Handle[H HandlerFunc](method, path, summary string, fn H, opts ...RouteOption) {
	route := Route{
		Method:  method,
		Path:    path,
		Summary: summary,
		Handler: newFuncHandler(fn),
	}
	applyOptions(&route, opts)
	if _, ok := route.Handler.(*paramHandler); ok {
		route.Parameters = withPathParameters(route.Path, route.Parameters)
	}
	b.Add(route)
}

// Get adds a GET route.
// Get 添加 GET 路由。
//
// Deprecated: Use [Blueprint.Get] for typed endpoints or [Route.Handler] for direct HTTP access.
// 已弃用。强类型端点使用 [Blueprint.Get]，原生 HTTP 处理函数使用 [Route.Handler]。
func (b *BlueprintLegacy) Get[H HandlerFunc](path, summary string, fn H, opts ...RouteOption) {
	b.Handle(http.MethodGet, path, summary, fn, opts...)
}

// Post adds a POST route.
// Post 添加 POST 路由。
//
// Deprecated: Use [Blueprint.Post] for typed endpoints or [Route.Handler] for direct HTTP access.
// 已弃用。强类型端点使用 [Blueprint.Post]，原生 HTTP 处理函数使用 [Route.Handler]。
func (b *BlueprintLegacy) Post[H HandlerFunc](path, summary string, fn H, opts ...RouteOption) {
	b.Handle(http.MethodPost, path, summary, fn, opts...)
}

// Put adds a PUT route.
// Put 添加 PUT 路由。
//
// Deprecated: Use [Blueprint.Put] for typed endpoints or [Route.Handler] for direct HTTP access.
// 已弃用。强类型端点使用 [Blueprint.Put]，原生 HTTP 处理函数使用 [Route.Handler]。
func (b *BlueprintLegacy) Put[H HandlerFunc](path, summary string, fn H, opts ...RouteOption) {
	b.Handle(http.MethodPut, path, summary, fn, opts...)
}

// Patch adds a PATCH route.
// Patch 添加 PATCH 路由。
//
// Deprecated: Use [Blueprint.Patch] for typed endpoints or [Route.Handler] for direct HTTP access.
// 已弃用。强类型端点使用 [Blueprint.Patch]，原生 HTTP 处理函数使用 [Route.Handler]。
func (b *BlueprintLegacy) Patch[H HandlerFunc](path, summary string, fn H, opts ...RouteOption) {
	b.Handle(http.MethodPatch, path, summary, fn, opts...)
}

// Delete adds a DELETE route.
// Delete 添加 DELETE 路由。
//
// Deprecated: Use [Blueprint.Delete] for typed endpoints or [Route.Handler] for direct HTTP access.
// 已弃用。强类型端点使用 [Blueprint.Delete]，原生 HTTP 处理函数使用 [Route.Handler]。
func (b *BlueprintLegacy) Delete[H HandlerFunc](path, summary string, fn H, opts ...RouteOption) {
	b.Handle(http.MethodDelete, path, summary, fn, opts...)
}

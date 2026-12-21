package routes

import (
	"slices"

	"github.com/Ithildur/EiluneKit/internal/routepath"
	"github.com/go-chi/chi/v5"
)

// Blueprint registers typed endpoints and composes routes at startup.
// Blueprint 在启动时注册强类型端点并组合路由。
type Blueprint struct{ blueprint }

type blueprint struct {
	routes   []Route
	defaults routeDefaults
}

// BlueprintOption configures defaults for routes added to a Blueprint.
// BlueprintOption 配置 Blueprint 中新增路由的默认值。
type BlueprintOption func(*routeDefaults)

type routeDefaults struct {
	tags            []string
	auth            AuthRequirement
	hasAuth         bool
	middleware      []Middleware
	mapBindingError BindingErrorMapper
}

// DefaultTags prepends tags to routes added to a Blueprint.
// DefaultTags 为 Blueprint 中新增路由预置 tags。
func DefaultTags(tags ...string) BlueprintOption {
	return func(c *routeDefaults) {
		c.tags = append(c.tags, tags...)
	}
}

// DefaultAuth sets the default auth requirement.
// AuthRequired routes require authenticated context at runtime.
// DefaultAuth 设置默认认证要求。
// AuthRequired 路由运行时要求已认证 context。
func DefaultAuth(auth AuthRequirement) BlueprintOption {
	return func(c *routeDefaults) {
		c.auth = auth
		c.hasAuth = true
	}
}

// DefaultMiddleware prepends middleware to routes added to a Blueprint.
// DefaultMiddleware 为 Blueprint 中新增路由预置最外层中间件。
func DefaultMiddleware(mw ...Middleware) BlueprintOption {
	return func(c *routeDefaults) {
		c.middleware = append(c.middleware, mw...)
	}
}

// RouteOption modifies a route before it is added.
// RouteOption 在路由加入前修改路由。
type RouteOption func(*Route)

func applyOptions(route *Route, opts []RouteOption) {
	for _, opt := range opts {
		if opt != nil {
			opt(route)
		}
	}
}

// Tags appends Route.Tags.
// Tags 追加 Route.Tags。
func Tags(tags ...string) RouteOption {
	return func(r *Route) {
		r.Tags = append(r.Tags, tags...)
	}
}

// Auth sets Route.Auth.
// AuthRequired routes require authenticated context at runtime.
// Auth 设置 Route.Auth。
// AuthRequired 路由运行时要求已认证 context。
func Auth(auth AuthRequirement) RouteOption {
	return func(r *Route) {
		r.Auth = auth
	}
}

// Use appends route middleware.
// Use 追加路由中间件。
func Use(mw ...Middleware) RouteOption {
	return func(r *Route) {
		r.Middleware = append(r.Middleware, mw...)
	}
}

// IncludeOption modifies child routes during Include.
// IncludeOption 在 Include 时修改子路由。
type IncludeOption func(*routeDefaults)

// IncludeTags appends tags to included routes.
// IncludeTags 为 include 的路由追加 tags。
func IncludeTags(tags ...string) IncludeOption {
	return func(c *routeDefaults) {
		c.tags = append(c.tags, tags...)
	}
}

// IncludeAuth sets the auth requirement on included routes.
// AuthRequired routes require authenticated context at runtime.
// IncludeAuth 为 include 的路由设置认证要求。
// AuthRequired 路由运行时要求已认证 context。
func IncludeAuth(auth AuthRequirement) IncludeOption {
	return func(c *routeDefaults) {
		c.auth = auth
		c.hasAuth = true
	}
}

// IncludeMiddleware prepends middleware to included routes.
// IncludeMiddleware 为 include 的路由预置最外层中间件。
func IncludeMiddleware(mw ...Middleware) IncludeOption {
	return func(c *routeDefaults) {
		c.middleware = append(c.middleware, mw...)
	}
}

// NewBlueprint returns an empty Blueprint.
// NewBlueprint 返回空 Blueprint。
func NewBlueprint(opts ...BlueprintOption) *Blueprint {
	return &Blueprint{newBlueprint(opts)}
}

func newBlueprint(opts []BlueprintOption) blueprint {
	var cfg routeDefaults
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return blueprint{defaults: cfg}
}

// Add adds routes.
// The blueprint keeps its own copies.
// Panics if a non-empty route path does not start with a single slash or has surrounding whitespace.
// Add 添加路由。
// Blueprint 会保留自己的副本。
// 非空路径未以单个斜线开头或含首尾空白时 panic。
func (b *blueprint) Add(routeList ...Route) {
	b.addOwned(cloneRoutes(routeList)...)
}

func (b *blueprint) addOwned(owned ...Route) {
	for i := range owned {
		if err := routepath.Validate(owned[i].Path); err != nil {
			panic("routes: " + err.Error())
		}
		owned[i] = b.withDefaults(owned[i])
	}
	b.routes = append(b.routes, owned...)
}

func (b *blueprint) withDefaults(route Route) Route {
	if len(b.defaults.tags) > 0 {
		route.Tags = slices.Concat(b.defaults.tags, route.Tags)
	}
	if b.defaults.hasAuth && route.Auth == "" {
		route.Auth = b.defaults.auth
	}
	if len(b.defaults.middleware) > 0 {
		route.Middleware = slices.Concat(b.defaults.middleware, route.Middleware)
	}
	if h, ok := route.Handler.(*modelHandler); ok && h.mapBindingError == nil {
		h.mapBindingError = b.defaults.mapBindingError
	}
	return route
}

// Include adds child routes under prefix.
// Prefix follows [WithPrefix]; invalid prefixes and empty combined paths panic.
// Include 在 prefix 下添加子路由。
// prefix 遵循 [WithPrefix] 的规则；无效前缀或组合后路径为空时 panic。
func (b *blueprint) Include(prefix string, child interface{ RoutesAt(string) []Route }, opts ...IncludeOption) {
	var cfg routeDefaults
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	routeList := child.RoutesAt(prefix)
	// Only the built-in blueprints guarantee fresh copies.
	// 只有内置蓝图保证返回独立副本。
	switch child.(type) {
	case *Blueprint, *BlueprintLegacy:
	default:
		routeList = cloneRoutes(routeList)
	}
	for i := range routeList {
		route := &routeList[i]
		route.Tags = append(route.Tags, cfg.tags...)
		if cfg.hasAuth {
			route.Auth = cfg.auth
		}
		if len(cfg.middleware) > 0 {
			route.Middleware = slices.Concat(cfg.middleware, route.Middleware)
		}
		*route = b.withDefaults(*route)
	}
	b.routes = append(b.routes, routeList...)
}

// Routes returns a copy of the routes.
// Routes 返回路由副本。
func (b *blueprint) Routes() []Route {
	return cloneRoutes(b.routes)
}

// RoutesAt returns route copies with prefix applied according to [WithPrefix].
// Use the returned routes for both mounting and API contract generation.
// Typed handlers declare prefix parameters. Other handlers default to required strings.
// RoutesAt 按 [WithPrefix] 的规则返回已添加 prefix 的路由副本。
// 将返回的路由同时用于挂载和 API 契约生成。
// 强类型处理函数需声明前缀参数，其他处理函数的前缀参数默认为必填字符串。
func (b *blueprint) RoutesAt(prefix string) []Route {
	return WithPrefix(prefix, b.routes)
}

// Mount registers the routes on router.
// Registration conflicts panic; see [MountWithOptions].
// Mount 在 router 上注册路由。
// 注册冲突会 panic；参见 [MountWithOptions]。
func (b *blueprint) Mount(router chi.Router) error {
	return b.MountAt(router, "")
}

// MountAt registers routes under prefix, following the path rules of [WithPrefix].
// Registration conflicts panic; see [MountWithOptions].
// MountAt 在 prefix 下注册路由，路径规则遵循 [WithPrefix]。
// 注册冲突会 panic；参见 [MountWithOptions]。
func (b *blueprint) MountAt(router chi.Router, prefix string) error {
	return Mount(router, prefix, b.routes)
}

// ExportJSON exports route metadata as JSON.
// ExportJSON 将路由元数据导出为 JSON。
func (b *blueprint) ExportJSON() ([]byte, error) {
	return ExportJSON(b.routes)
}

// ExportMarkdown exports route metadata as Markdown.
// ExportMarkdown 将路由元数据导出为 Markdown。
func (b *blueprint) ExportMarkdown() (string, error) {
	return ExportMarkdown(b.routes)
}

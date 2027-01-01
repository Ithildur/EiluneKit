package routes

import (
	"cmp"
	"slices"

	"github.com/Ithildur/EiluneKit/internal/routepath"
	"github.com/go-chi/chi/v5"
)

// Blueprint registers typed endpoints and composes routes at startup.
// Its zero value is ready to use. Defaults apply to the entire group when
// copying, mounting or exporting routes. Earlier copies and mounts are unchanged.
// Blueprint 在启动时注册强类型端点并组合路由。零值可用。复制、挂载或导出时，
// 当前默认配置作用于整组路由，不影响此前生成的副本和已挂载的处理函数。
type Blueprint struct {
	routes   []Route
	defaults routeDefaults
}

type routeDefaults struct {
	jsonPolicy
	tags            []string
	auth            AuthRequirement
	middleware      []Middleware
	mapBindingError BindingErrorMapper
	mapError        ErrorMapper
	errorSchema     SchemaRef
}

// NewBlueprint returns an empty Blueprint.
// NewBlueprint 返回空 Blueprint。
func NewBlueprint() *Blueprint { return new(Blueprint) }

// Tags adds group tags in declaration order, before endpoint tags.
// Tags 按声明顺序添加组标签，排在端点标签之前。
func (b *Blueprint) Tags(tags ...string) {
	b.defaults.tags = append(b.defaults.tags, tags...)
}

// Auth sets the requirement for routes without one.
// Auth 为未指定认证要求的路由设置默认值。
func (b *Blueprint) Auth(auth AuthRequirement) {
	b.defaults.auth = auth
}

// Use adds outer middleware in declaration order.
// Use 按声明顺序添加外层中间件。
func (b *Blueprint) Use(mw ...Middleware) {
	b.defaults.middleware = append(b.defaults.middleware, mw...)
}

// RouteOption modifies a route. Preserve Handler on typed routes and use [Use] for middleware.
// RouteOption 修改路由。强类型路由应保留 Handler，使用 [Use] 添加中间件。
type RouteOption func(*Route)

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

// IncludeOption modifies only the copies made by one call to [Blueprint.Include].
// IncludeOption 只修改本次 [Blueprint.Include] 生成的路由副本。
type IncludeOption func(*includeOptions)

type includeOptions struct {
	tags       []string
	auth       *AuthRequirement
	middleware []Middleware
}

// IncludeTags appends tags to included routes.
// IncludeTags 在子路由的标签之后追加标签。
func IncludeTags(tags ...string) IncludeOption {
	return func(c *includeOptions) {
		c.tags = append(c.tags, tags...)
	}
}

// IncludeAuth overrides even explicitly declared authentication requirements.
// IncludeAuth 覆盖子路由的认证要求，包括端点显式声明的值。
func IncludeAuth(auth AuthRequirement) IncludeOption {
	return func(c *includeOptions) { c.auth = &auth }
}

// IncludeMiddleware prepends middleware to included routes.
// IncludeMiddleware 在子路由的中间件外层添加中间件。
func IncludeMiddleware(mw ...Middleware) IncludeOption {
	return func(c *includeOptions) {
		c.middleware = append(c.middleware, mw...)
	}
}

// Add adds routes.
// The blueprint keeps its own copies.
// Panics if a non-empty route path does not start with a single slash or has surrounding whitespace.
// Add 添加路由。
// Blueprint 会保留自己的副本。
// 非空路径未以单个斜线开头或含首尾空白时 panic。
func (b *Blueprint) Add(routeList ...Route) {
	for i := range routeList {
		if err := routepath.Validate(routeList[i].Path); err != nil {
			panic("routes: " + err.Error())
		}
	}
	b.routes = slices.Grow(b.routes, len(routeList))
	for i := range routeList {
		b.routes = append(b.routes, routeList[i].Clone())
	}
}

func (d *routeDefaults) applyPolicy(r *Route) {
	r.Auth = cmp.Or(r.Auth, d.auth)
	h, ok := r.Handler.(typedHandler)
	if !ok {
		return
	}
	h.inheritJSON(d.jsonPolicy)
	if h.mapBindingError == nil {
		h.mapBindingError = d.mapBindingError
	}
	if h.mapError == nil {
		h.mapError = d.mapError
	}
	if h.errorSchema.Type == nil {
		h.errorSchema = d.errorSchema
	}
	r.Handler = h
}

// Include copies a child Blueprint with its current defaults under prefix.
// Invalid prefixes and empty combined paths panic as in [WithPrefix].
// Include 在 prefix 下复制子蓝图的路由，使用子蓝图此时的默认配置。
// 无效前缀或组合后路径为空时会像 [WithPrefix] 一样 panic。
func (b *Blueprint) Include(prefix string, child *Blueprint, opts ...IncludeOption) {
	var cfg includeOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	routeList := child.RoutesAt(prefix)
	for i := range routeList {
		route := &routeList[i]
		route.Tags = append(route.Tags, cfg.tags...)
		if cfg.auth != nil {
			route.Auth = *cfg.auth
		}
		if len(cfg.middleware) > 0 {
			route.Middleware = slices.Concat(cfg.middleware, route.Middleware)
		}
	}
	b.routes = append(b.routes, routeList...)
}

// Routes returns a copy of the routes.
// Routes 返回路由副本。
func (b *Blueprint) Routes() []Route {
	return cloneRoutes(b.routes, &b.defaults)
}

// RoutesAt returns route copies with prefix applied according to [WithPrefix].
// Use the returned routes for both mounting and API contract generation.
// Unbound prefix parameters default to required strings.
// RoutesAt 按 [WithPrefix] 的规则返回已添加 prefix 的路由副本。
// 将返回的路由同时用于挂载和 API 契约生成。
// 未绑定的前缀参数默认为必填字符串。
func (b *Blueprint) RoutesAt(prefix string) []Route {
	return withPrefix(prefix, b.routes, &b.defaults)
}

// Mount registers the routes on router.
// Registration conflicts panic; see [MountWithOptions].
// Mount 在 router 上注册路由。
// 注册冲突会 panic；参见 [MountWithOptions]。
func (b *Blueprint) Mount(router chi.Router) error {
	return b.MountAt(router, "")
}

// MountAt registers routes under prefix, following the path rules of [WithPrefix].
// Registration conflicts panic; see [MountWithOptions].
// MountAt 在 prefix 下注册路由，路径规则遵循 [WithPrefix]。
// 注册冲突会 panic；参见 [MountWithOptions]。
func (b *Blueprint) MountAt(router chi.Router, prefix string) error {
	return mount(router, prefix, b.routes, MountOptions{}, &b.defaults)
}

// ExportJSON exports route metadata as JSON.
// ExportJSON 将路由元数据导出为 JSON。
func (b *Blueprint) ExportJSON() ([]byte, error) {
	return exportJSON(b.routes, &b.defaults)
}

// ExportMarkdown exports route metadata as Markdown.
// ExportMarkdown 将路由元数据导出为 Markdown。
func (b *Blueprint) ExportMarkdown() (string, error) {
	return exportMarkdown(b.routes, &b.defaults)
}

// Package routes provides declarative route definitions and middleware composition.
// Package routes 提供声明式路由定义与中间件组合。
package routes

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/Ithildur/EiluneKit/internal/routepath"
	"github.com/go-chi/chi/v5"
)

// Middleware is a chi-compatible middleware.
// Middleware 是兼容 chi 的中间件。
type Middleware = func(http.Handler) http.Handler

// AuthRequirement is the exported authentication requirement for a route.
// Mount guards AuthRequired routes at runtime.
// AuthRequirement 表示导出的路由认证要求。
// Mount 会在运行时保护 AuthRequired 路由。
type AuthRequirement string

const (
	// AuthPublic means no authentication is required.
	// AuthPublic 表示不要求认证。
	AuthPublic AuthRequirement = "public"
	// AuthOptional means authentication may be supplied but is not required.
	// AuthOptional 表示可以提供认证但不强制要求。
	AuthOptional AuthRequirement = "optional"
	// AuthRequired means authentication is required.
	// AuthRequired 表示必须认证。
	AuthRequired AuthRequirement = "required"
)

// Route defines an HTTP endpoint.
// Pass routes to Mount.
// Route 定义 HTTP 端点。
// 使用 Mount 挂载路由。
type Route struct {
	Method string
	// Path starts with a single slash, or is empty to select a non-empty prefix itself.
	// A lone slash selects its trailing-slash endpoint.
	// Path 以单个斜线开头，或用空字符串选择非空前缀本身；单独的斜线选择其带尾斜线端点。
	Path        string
	Summary     string
	Tags        []string
	Auth        AuthRequirement
	Handler     http.Handler
	Middleware  []Middleware
	OperationID string
	Parameters  []Parameter
	RequestBody *RequestBody
	// Responses contains explicit declarations. Use ResolvedResponses for the full contract.
	// Responses 只包含显式声明。完整契约由 ResolvedResponses 返回。
	Responses map[string]Response
	Security  []SecurityRequirement
}

// Clone returns a copy of r.
// Clone 返回 r 的副本。
func (r Route) Clone() Route {
	return r.clone(nil)
}

func (r Route) clone(d *routeDefaults) Route {
	if d != nil {
		d.applyPolicy(&r)
	}
	if d != nil && len(d.tags) > 0 {
		r.Tags = slices.Concat(d.tags, r.Tags)
	} else {
		r.Tags = slices.Clone(r.Tags)
	}
	if d != nil && len(d.middleware) > 0 {
		r.Middleware = slices.Concat(d.middleware, r.Middleware)
	} else {
		r.Middleware = slices.Clone(r.Middleware)
	}
	r.Parameters = slices.Clone(r.Parameters)
	if r.RequestBody != nil {
		r.RequestBody = new(r.RequestBody.clone())
	}
	r.Responses = cloneResponses(r.Responses)
	r.Security = cloneSecurity(r.Security)
	return r
}

// Mount registers routes on r.
// Prefixes are expanded before registration; Mount does not create subrouters or mutate routes.
// Non-empty prefixes start with a single slash and have no trailing slash.
// Empty prefixes add nothing; the final path must not be empty.
// Conflicts within the batch or with r.Routes() panic before registration; see [MountWithOptions].
// Mount 在 r 上注册路由。
// 前缀在注册前展开；Mount 不会创建子路由或修改 routes。
// 非空 prefix 以单个斜线开头且没有尾斜线。
// 空 prefix 不添加前缀；最终路径不能为空。
// 本批路由内部或与 r.Routes() 的冲突会在注册前 panic；参见 [MountWithOptions]。
func Mount(r chi.Router, prefix string, routes []Route) error {
	return MountWithOptions(r, prefix, routes, MountOptions{})
}

// MountOptions configures the runtime authentication guard.
// MountOptions 配置运行时认证保护。
type MountOptions struct {
	// Unauthorized handles requests without an authenticated marker on required routes.
	// Nil preserves the default JSON 401 response. It cannot grant access to the endpoint.
	// Unauthorized 处理必需认证路由中缺少认证标记的请求。
	// Nil 保留默认 JSON 401 响应；该 handler 不能放行到端点。
	Unauthorized http.Handler
}

// MountWithOptions registers routes with an application-supplied authentication failure response.
// Route middleware must still mark successful authentication with WithAuthenticated.
// Registration conflicts panic, as in [Mount]. Direct chi registrations bypass this check;
// chi's hidden Mount forwarding aliases are not included in r.Routes().
// MountWithOptions 注册路由并允许应用提供认证失败响应。
// 路由中间件仍须在认证成功后调用 WithAuthenticated。
// 注册冲突与 [Mount] 一样会 panic。直接调用 chi 注册会绕过检查；
// r.Routes() 不包含 chi 隐藏的 Mount 转发别名。
func MountWithOptions(r chi.Router, prefix string, routes []Route, opts MountOptions) error {
	return mount(r, prefix, routes, opts, nil)
}

func mount(r chi.Router, prefix string, routes []Route, opts MountOptions, d *routeDefaults) error {
	if r == nil {
		return fmt.Errorf("routes: nil chi.Router")
	}

	if err := routepath.ValidatePrefix(prefix); err != nil {
		return fmt.Errorf("routes: %w", err)
	}
	probe := chi.NewRouter()
	index := newRouteIndex(probe, r.Routes())
	prepared := make([]Route, len(routes))

	for i, raw := range routes {
		if err := routepath.Validate(raw.Path); err != nil {
			return fmt.Errorf("routes: route[%d]: %w", i, err)
		}
		method, path, err := normalizeRoute(raw.Method, prefix+raw.Path)
		if err != nil {
			return fmt.Errorf("routes: route[%d]: %w", i, err)
		}
		if isNilHandler(raw.Handler) {
			return fmt.Errorf("routes: route[%d] %s %s: nil handler", i, method, path)
		}

		if d != nil {
			d.applyPolicy(&raw)
		}
		handler := raw.Handler
		if h, ok := handler.(typedHandler); ok {
			if err := h.validatePath(path, withPathParameters(prefix, raw.Parameters)); err != nil {
				return fmt.Errorf("routes: route[%d] %s %s: %w", i, method, path, err)
			}
			if err := h.validateContract(raw); err != nil {
				return fmt.Errorf("routes: route[%d] %s %s: %w", i, method, path, err)
			}
		}
		switch raw.Auth {
		case "", AuthPublic, AuthOptional:
		case AuthRequired:
			handler = requireAuthenticated(handler, opts.Unauthorized)
		default:
			return fmt.Errorf("routes: route[%d] %s %s: unsupported auth requirement %q", i, method, path, raw.Auth)
		}

		// Let chi validate its method and pattern syntax without touching the live router.
		// 让 chi 校验其方法和模式语法，避免修改实际路由器。
		probe.Method(method, path, handler)
		if err := index.add(method, path); err != nil {
			panic(fmt.Sprintf("routes: route[%d] %s %s: %v", i, method, path, err))
		}
		prepared[i] = raw
		prepared[i].Method, prepared[i].Path, prepared[i].Handler = method, path, handler
	}

	for _, rt := range prepared {
		handler := wrap(rt.Handler, rt.Middleware)
		if d != nil {
			handler = wrap(handler, d.middleware)
		}
		r.Method(rt.Method, rt.Path, handler)
	}
	return nil
}

func isNilHandler(h http.Handler) bool {
	if h == nil {
		return true
	}
	v := reflect.ValueOf(h)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func wrap(handler http.Handler, middleware []Middleware) http.Handler {
	for _, mw := range slices.Backward(middleware) {
		if mw != nil {
			handler = mw(handler)
		}
	}
	return handler
}

func normalizeRoute(methodRaw, pathRaw string) (string, string, error) {
	method := strings.ToUpper(strings.TrimSpace(methodRaw))
	if method == "" {
		return "", "", fmt.Errorf("empty method for path=%q", strings.TrimSpace(pathRaw))
	}

	path, err := routepath.Pattern(pathRaw)
	return method, path, err
}

type exportRoute struct {
	Method  string          `json:"method"`
	Path    string          `json:"path"`
	Summary string          `json:"summary"`
	Tags    []string        `json:"tags,omitempty"`
	Auth    AuthRequirement `json:"auth"`
}

// ExportJSON returns route metadata as JSON.
// ExportJSON 返回 JSON 路由元数据。
func ExportJSON(routes []Route) ([]byte, error) {
	return exportJSON(routes, &routeDefaults{})
}

func exportJSON(routes []Route, d *routeDefaults) ([]byte, error) {
	exported, err := buildExportRoutes(routes, d)
	if err != nil {
		return nil, err
	}
	return json.Marshal(exported)
}

// ExportMarkdown returns a Markdown route table.
// ExportMarkdown 返回 Markdown 路由表。
func ExportMarkdown(routes []Route) (string, error) {
	return exportMarkdown(routes, &routeDefaults{})
}

func exportMarkdown(routes []Route, d *routeDefaults) (string, error) {
	lines := []string{
		"| Method | Path | Summary | Auth | Tags |",
		"|---|---|---|---|---|",
	}

	exported, err := buildExportRoutes(routes, d)
	if err != nil {
		return "", err
	}

	for _, rt := range exported {
		tags := strings.Join(rt.Tags, ", ")
		line := fmt.Sprintf("| %s | %s | %s | %s | %s |",
			rt.Method,
			rt.Path,
			sanitizeMarkdownCell(rt.Summary),
			rt.Auth,
			sanitizeMarkdownCell(tags),
		)
		lines = append(lines, line)
	}

	return strings.Join(lines, "\n"), nil
}

// WithTags returns routes with tags appended.
// WithTags 返回追加 tags 后的路由副本。
func WithTags(routes []Route, tags ...string) []Route {
	out := cloneRoutes(routes, nil)
	if len(tags) == 0 {
		return out
	}

	for i := range out {
		out[i].Tags = append(out[i].Tags, tags...)
	}
	return out
}

// WithMiddleware returns routes with prepended middleware.
// WithMiddleware 返回预置最外层中间件后的路由副本。
func WithMiddleware(routes []Route, mws ...Middleware) []Route {
	out := cloneRoutes(routes, nil)
	if len(mws) == 0 {
		return out
	}

	for i := range out {
		out[i].Middleware = slices.Concat(mws, out[i].Middleware)
	}
	return out
}

// WithPrefix returns routes with prefix applied.
// Empty paths add no suffix; slash paths preserve their trailing slash.
// Unbound prefix parameters default to required strings.
// Existing path parameter metadata takes precedence.
// Non-empty paths and prefixes start with a single slash; prefixes have no trailing slash.
// Invalid path or prefix syntax and empty combined paths panic.
// WithPrefix 返回添加 prefix 后的路由副本。
// 空 path 不添加后缀；斜线路径保留尾斜线。
// 未绑定的前缀参数默认为必填字符串。
// 已有的 path 参数元数据优先。
// 非空路径和前缀以单个斜线开头；前缀没有尾斜线。
// 路径或前缀语法无效、组合后路径为空时 panic。
func WithPrefix(prefix string, routes []Route) []Route {
	return withPrefix(prefix, routes, nil)
}

func withPrefix(prefix string, routes []Route, d *routeDefaults) []Route {
	if err := routepath.ValidatePrefix(prefix); err != nil {
		panic("routes: " + err.Error())
	}
	out := cloneRoutes(routes, d)
	for i := range out {
		if err := routepath.Validate(out[i].Path); err != nil {
			panic("routes: " + err.Error())
		}
		path, err := routepath.Pattern(prefix + out[i].Path)
		if err != nil {
			panic("routes: " + err.Error())
		}
		out[i].Path = path
		out[i].Parameters = withPathParameters(prefix, out[i].Parameters)
	}
	return out
}

func pathParamNames(path string) []string {
	names := make([]string, 0)
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '{':
			end := routepath.ParamEnd(path, i)
			if end < 0 {
				return names
			}
			name, _, _ := strings.Cut(path[i+1:end], ":")
			if name != "" {
				names = append(names, name)
			}
			i = end
		case '*':
			if i+1 == len(path) {
				names = append(names, "*")
			}
		}
	}
	return names
}

func withPathParameters(path string, params []Parameter) []Parameter {
	names := pathParamNames(path)
	if len(names) == 0 {
		return params
	}

	declared := make(map[string]struct{}, len(params))
	for _, param := range params {
		if param.In == ParameterPath {
			declared[param.Name] = struct{}{}
		}
	}

	inferred := make([]Parameter, 0, len(names))
	for _, name := range names {
		if name == "*" {
			continue
		}
		if _, exists := declared[name]; exists {
			continue
		}
		inferred = append(inferred, Parameter{
			Name:     name,
			In:       ParameterPath,
			Required: true,
			Schema:   SchemaOf[string](""),
		})
		declared[name] = struct{}{}
	}
	return append(inferred, params...)
}

func sanitizeMarkdownCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "|", "\\|")
}

func buildExportRoutes(routes []Route, d *routeDefaults) ([]exportRoute, error) {
	exported := make([]exportRoute, 0, len(routes))
	for i, raw := range routes {
		path, err := routepath.Pattern(raw.Path)
		if err != nil {
			return nil, fmt.Errorf("routes: route[%d]: %w", i, err)
		}
		tags := slices.Concat(d.tags, raw.Tags)
		slices.Sort(tags)
		exported = append(exported, exportRoute{
			Method:  strings.ToUpper(strings.TrimSpace(raw.Method)),
			Path:    path,
			Summary: raw.Summary,
			Tags:    tags,
			Auth:    cmp.Or(raw.Auth, d.auth, AuthPublic),
		})
	}
	slices.SortStableFunc(exported, func(a, b exportRoute) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Method, b.Method))
	})
	return exported, nil
}

func cloneRoutes(routes []Route, d *routeDefaults) []Route {
	if len(routes) == 0 {
		return nil
	}

	out := make([]Route, len(routes))
	for i := range routes {
		out[i] = routes[i].clone(d)
	}
	return out
}

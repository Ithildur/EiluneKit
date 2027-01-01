package routes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/internal/httproute"
	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
)

// Error returns an error that exposes code and message to the client of a typed endpoint.
// Wrapping with %w preserves the response. Invalid statuses return an ordinary error.
// Error 返回可将 code 和 message 发送给客户端的强类型端点错误。
// 使用 %w 包装后仍保留原响应。状态码超出 400–599 时返回普通错误。
func Error(status int, code, message string) error {
	return httpError(status, message, response.ErrorResponse{Code: code, Message: message})
}

// JSONError returns an explicit 400–599 response with a public JSON body.
// Wrapping with %w preserves the response. Invalid statuses and encoding failures
// go to the error mapper and default to 500.
// JSONError 返回带公开 JSON 响应体的 400–599 错误。使用 %w 包装仍保留响应。
// 状态码无效或编码失败时交由错误映射器处理，默认返回 500。
func JSONError(status int, body any) error {
	return httpError(status, http.StatusText(status), body)
}

func httpError(status int, message string, body any) error {
	if status < 400 || status > 599 {
		return fmt.Errorf("routes: invalid HTTP error status %d", status)
	}
	return &httproute.Error{Status: status, Message: message, Body: body}
}

// SuccessStatus sets the default 2xx status for a typed JSON response.
// It panics for WebSocket or raw handlers and for non-2xx codes. Status 204 or 205 requires a struct{} result.
// SuccessStatus 设置强类型 JSON 响应的默认 2xx 状态码。
// 用于 WebSocket、原生处理函数或指定非 2xx 状态码时 panic。204 和 205 要求返回 struct{}。
func SuccessStatus(status int) RouteOption {
	return func(r *Route) {
		h := r.jsonHandler()
		if status < 200 || status > 299 {
			panic(fmt.Sprintf("routes: %s %s: invalid success status %d", r.Method, r.Path, status))
		}
		h.status = status
		r.Handler = h
	}
}

// Handle registers a JSON endpoint. Req is a JSON struct or a struct with path, query, header and body tags.
// Top-level json fields cannot be combined with other sources.
// Use body:"json" for the entire JSON value or body:"json,optional" on a pointer for an optional body.
// Use struct{} for no input. A struct{} result defaults to 204 without a body, other results to 200 JSON.
// Returning context.Canceled or wrapping it after request cancellation skips the response.
// Invalid models panic at registration. Path names are checked at mount.
// Handle 注册 JSON 端点。Req 可以是纯 JSON 结构体，也可以用 path、query、header 和 body 声明输入。
// 顶层 json 字段不能与其他来源混用。
// 用 body:"json" 绑定完整 JSON 值，用指针字段上的 body:"json,optional" 绑定可选请求体。
// 无输入时使用 struct{}。返回类型为 struct{} 时默认发送 204 空响应，其他类型默认返回 200 JSON。
// 请求已取消且处理函数返回 context.Canceled 或其包装错误时，不写入响应。
// 无效模型在注册时 panic，路径参数名在挂载时检查。
func (b *Blueprint) Handle[Req, Resp any](method, path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	if fn == nil {
		panic("routes: nil handler function")
	}
	result := reflect.TypeFor[Resp]()
	route := Route{Method: method, Path: path, Summary: summary}
	handler := typedHandler{responseType: result, status: http.StatusOK}
	if result == reflect.TypeFor[struct{}]() {
		handler.status = http.StatusNoContent
	}
	b.register(route, handler, opts, func(w http.ResponseWriter, r *http.Request, req Req, cfg typedOptions) error {
		ctx := &handlerContext{Context: r.Context(), Request: r, status: cfg.status}
		out, err := fn(ctx, req)
		if err != nil {
			if httproute.RequestCanceled(ctx, err) {
				return nil
			}
			if cfg.mapError == nil {
				return err
			}
			if _, explicit := errors.AsType[*httproute.Error](err); explicit {
				return err
			}
			return cmp.Or(cfg.mapError(r, err), err)
		}
		cfg.writeJSON(w, r, ctx.status, out, ctx.header)
		return nil
	})
}

// WebSocket binds path, query and header parameters before an HTTP/1.1 GET handshake.
// The handler validates the handshake, upgrades the connection and owns its lifetime.
// Use struct{} for no parameters. Request bodies, JSON decoder options and [SuccessStatus] panic at registration.
// WebSocket 在 HTTP/1.1 GET 握手前绑定路径、查询和请求头参数。
// 处理函数负责校验握手、升级连接并管理连接生命周期。
// 无参数时使用 struct{}。声明请求体、配置 JSON 解码选项或使用 [SuccessStatus] 会在注册时 panic。
func (b *Blueprint) WebSocket[Req any](path, summary string, fn func(http.ResponseWriter, *http.Request, Req), opts ...RouteOption) {
	if fn == nil {
		panic("routes: nil handler function")
	}
	route := Route{Method: http.MethodGet, Path: path, Summary: summary}
	handler := typedHandler{status: http.StatusSwitchingProtocols}
	b.register(route, handler, opts, func(w http.ResponseWriter, r *http.Request, req Req, _ typedOptions) error {
		fn(w, r, req)
		return nil
	})
}

func (b *Blueprint) register[Req any](
	route Route, handler typedHandler, opts []RouteOption,
	serve func(http.ResponseWriter, *http.Request, Req, typedOptions) error,
) {
	var defaults Req
	input, err := compileBinder(&route, reflect.ValueOf(&defaults).Elem())
	if err != nil {
		panic(fmt.Sprintf("routes: %s %s: %v", route.Method, route.Path, err))
	}
	if handler.responseType != nil {
		if err := checkJSONModel(handler.responseType, jsonmodel.HasEncoder); err != nil {
			panic(fmt.Sprintf("routes: %s %s: response: %v", route.Method, route.Path, err))
		}
	}
	handler.input = input
	handler.serve = func(w http.ResponseWriter, r *http.Request, cfg typedOptions) error {
		req := defaults
		if failure := input.bind(r, &req, cfg.jsonPolicy); failure != nil {
			if httproute.RequestCanceled(r.Context(), failure.Err) {
				return nil
			}
			if r.ProtoMajor == 1 && !r.Close && httproute.HasBody(r) {
				// Let net/http send the rejection before draining a stalled upload.
				// Writers without full-duplex support keep their normal behavior.
				// 允许 net/http 在排空停滞的上传前发送错误。不支持全双工的写入器保持原有行为。
				_ = http.NewResponseController(w).EnableFullDuplex()
			}
			return failure.mapError(r, cfg.mapBindingError)
		}
		return serve(w, r, req, cfg)
	}
	route.Handler = handler
	route.Responses = make(map[string]Response)
	for _, opt := range opts {
		if opt != nil {
			opt(&route)
		}
	}
	if err := route.typed().validateContract(route); err != nil {
		panic(fmt.Sprintf("routes: %s %s: %v", route.Method, route.Path, err))
	}
	b.Add(route)
}

func (r Route) typed() typedHandler {
	h, ok := r.Handler.(typedHandler)
	if !ok {
		panic("routes: expected a typed endpoint")
	}
	return h
}

func (r Route) jsonHandler() typedHandler {
	h := r.typed()
	if h.isWebSocket() {
		panic("routes: expected a typed JSON endpoint")
	}
	return h
}

func (h typedHandler) isWebSocket() bool {
	return h.status == http.StatusSwitchingProtocols
}

func (h typedHandler) validateContract(r Route) error {
	if h.isWebSocket() {
		if !strings.EqualFold(strings.TrimSpace(r.Method), http.MethodGet) {
			return errors.New("WebSocket handshake requires GET")
		}
		if r.RequestBody != nil || h.input.body != nil {
			return errors.New("WebSocket handshake cannot declare a request body")
		}
	} else if httproute.StatusForbidsBody(h.status) && h.responseType != reflect.TypeFor[struct{}]() {
		return fmt.Errorf("status %d requires a struct{} result", h.status)
	}
	for code, resp := range r.Responses {
		if len(resp.Content) != 0 && httproute.ResponseKeyForbidsBody(code) {
			return fmt.Errorf("status %s cannot have a response body", code)
		}
	}
	if resp, ok := r.Responses[strconv.Itoa(h.status)]; ok && len(resp.Content) == 0 &&
		!r.isHead() && !httproute.StatusForbidsBody(h.status) {
		return fmt.Errorf("status %d requires a response body", h.status)
	}
	return nil
}

func (r Route) isHead() bool {
	return strings.EqualFold(strings.TrimSpace(r.Method), http.MethodHead)
}

// ResolvedResponses returns an independent response contract, including the
// inferred success and error responses. Typed HEAD responses omit all bodies.
// ResolvedResponses 返回独立的响应契约，包含推导的成功和错误响应。
// 强类型 HEAD 响应省略所有响应体。
func (r Route) ResolvedResponses() (map[string]Response, error) {
	h, typed := r.Handler.(typedHandler)
	if !typed {
		return cloneResponses(r.Responses), nil
	}
	if err := h.validateContract(r); err != nil {
		return nil, err
	}
	out := cloneResponses(r.Responses)
	if out == nil {
		out = make(map[string]Response)
	}
	h.addErrorResponses(out)
	code := strconv.Itoa(h.status)
	if _, ok := out[code]; !ok {
		out[code] = h.successResponse()
	}
	if r.isHead() {
		for code, resp := range out {
			resp.Content = nil
			out[code] = resp
		}
	}
	return out, nil
}

func (h typedHandler) successResponse() Response {
	if h.isWebSocket() {
		required := Header{Required: true, Schema: SchemaOf[string]("")}
		return Response{
			Description: "WebSocket upgrade",
			Headers: map[string]Header{
				"Connection":           required,
				"Upgrade":              required,
				"Sec-WebSocket-Accept": required,
			},
		}
	}
	resp := Response{Description: cmp.Or(http.StatusText(h.status), "Success")}
	if !httproute.StatusForbidsBody(h.status) {
		resp.Content = Content{jsonMediaType: {Type: h.responseType}}
	}
	return resp
}

func (h typedHandler) addErrorResponses(out map[string]Response) {
	schema := cmp.Or(h.errorSchema, SchemaOf[response.ErrorResponse](""))
	add := func(code, description string) {
		if _, declared := out[code]; !declared {
			out[code] = Response{Description: description, Content: Content{jsonMediaType: schema}}
		}
	}
	status := func(code int) { add(strconv.Itoa(code), http.StatusText(code)) }
	if h.input.body != nil || len(h.input.params) != 0 {
		status(http.StatusBadRequest)
	}
	if h.isWebSocket() {
		return
	}
	add("4XX", "Client error")
	add("5XX", "Server error")
	status(http.StatusInternalServerError)
	if h.input.body != nil {
		status(http.StatusRequestEntityTooLarge)
		status(http.StatusUnsupportedMediaType)
	}
}

// Get registers a typed GET endpoint.
// Get 注册强类型 GET 端点。
func (b *Blueprint) Get[Req, Resp any](path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	b.Handle(http.MethodGet, path, summary, fn, opts...)
}

// Post registers a typed POST endpoint.
// Post 注册强类型 POST 端点。
func (b *Blueprint) Post[Req, Resp any](path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	b.Handle(http.MethodPost, path, summary, fn, opts...)
}

// Put registers a typed PUT endpoint.
// Put 注册强类型 PUT 端点。
func (b *Blueprint) Put[Req, Resp any](path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	b.Handle(http.MethodPut, path, summary, fn, opts...)
}

// Patch registers a typed PATCH endpoint.
// Patch 注册强类型 PATCH 端点。
func (b *Blueprint) Patch[Req, Resp any](path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	b.Handle(http.MethodPatch, path, summary, fn, opts...)
}

// Delete registers a typed DELETE endpoint.
// Delete 注册强类型 DELETE 端点。
func (b *Blueprint) Delete[Req, Resp any](path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	b.Handle(http.MethodDelete, path, summary, fn, opts...)
}

// Options replace the value in Route.Handler, so mounted copies keep their configuration.
// 选项替换 Route.Handler 中的值，已挂载的副本保留原配置。
type typedHandler struct {
	typedOptions
	errorSchema  SchemaRef
	input        *binder
	serve        func(http.ResponseWriter, *http.Request, typedOptions) error
	responseType reflect.Type
}

type typedOptions struct {
	jsonPolicy
	status          int
	mapError        ErrorMapper
	mapBindingError BindingErrorMapper
}

func (h typedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h.serve(w, r, h.typedOptions); err != nil {
		if e, ok := errors.AsType[*httproute.Error](err); ok {
			h.writeJSON(w, r, e.Status, e.Body, nil)
		} else {
			httproute.WriteInternalError(w)
		}
	}
}

func (h typedHandler) validatePath(path string, params []Parameter) error {
	names := pathParamNames(path)
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			return fmt.Errorf("duplicate path param %q", name)
		}
		seen[name] = true
	}
	for _, field := range h.input.params {
		if field.In != ParameterPath {
			continue
		}
		if !seen[field.Name] {
			return fmt.Errorf("model path parameter %q is absent from the route", field.Name)
		}
		delete(seen, field.Name)
	}
	// Middleware may consume parameters declared outside the request model.
	// 中间件可使用请求模型之外显式声明的参数。
	for _, param := range params {
		if param.In == ParameterPath {
			delete(seen, param.Name)
		}
	}
	for name := range seen {
		return fmt.Errorf("undeclared path parameter %q", name)
	}
	return nil
}

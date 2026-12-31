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

// SuccessStatus sets the default 2xx status for a typed response.
// It panics for raw handlers or non-2xx codes. Status 204 or 205 requires a struct{} result.
// SuccessStatus 设置强类型响应的默认 2xx 状态码。
// 用于原生处理函数或指定非 2xx 状态码时 panic。204 和 205 要求返回 struct{}。
func SuccessStatus(status int) RouteOption {
	return func(r *Route) {
		h := r.typed()
		if status < 200 || status > 299 {
			panic(fmt.Sprintf("routes: %s %s: invalid success status %d", r.Method, r.Path, status))
		}
		h.status = status
		r.Handler = h
	}
}

// Handle registers a JSON endpoint. Req is a struct with path, query, header or json tags.
// Use struct{} for no input. A struct{} result defaults to 204 without a body, other results to 200 JSON.
// Returning context.Canceled or wrapping it after request cancellation skips the response.
// Invalid models panic at registration. Path names are checked at mount.
// Handle 注册 JSON 端点。Req 是带 path、query、header 或 json 标签的结构体。
// 无输入时使用 struct{}。返回类型为 struct{} 时默认发送 204 空响应，其他类型默认返回 200 JSON。
// 请求已取消且处理函数返回 context.Canceled 或其包装错误时，不写入响应。
// 无效模型在注册时 panic，路径参数名在挂载时检查。
func (b *Blueprint) Handle[Req, Resp any](method, path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	if fn == nil {
		panic("routes: nil handler function")
	}
	route := Route{Method: method, Path: path, Summary: summary, Responses: make(map[string]Response)}
	var defaults Req
	input, err := compileBinder(&route, reflect.ValueOf(&defaults).Elem())
	if err != nil {
		panic(fmt.Sprintf("routes: %s %s: %v", method, path, err))
	}
	result := reflect.TypeFor[Resp]()
	if err := checkJSONModel(result, jsonmodel.HasEncoder); err != nil {
		panic(fmt.Sprintf("routes: %s %s: response: %v", method, path, err))
	}
	handler := typedHandler{
		paths: input.paths, responseType: result, status: http.StatusOK,
		hasParams: len(input.params) != 0,
	}
	if input.bodyPtrType != nil {
		handler.bodyType = input.bodyPtrType.Elem()
	}
	if result == reflect.TypeFor[struct{}]() {
		handler.status = http.StatusNoContent
	}
	handler.serve = func(w http.ResponseWriter, r *http.Request, cfg typedOptions) error {
		req, failure := input.bind(r, defaults, cfg.jsonPolicy)
		if failure != nil {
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
	}
	route.Handler = handler
	for _, opt := range opts {
		if opt != nil {
			opt(&route)
		}
	}
	if err := route.typed().validateResponses(route); err != nil {
		panic(fmt.Sprintf("routes: %s %s: %v", method, path, err))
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

func (h typedHandler) validateResponses(r Route) error {
	if httproute.StatusForbidsBody(h.status) && h.responseType != reflect.TypeFor[struct{}]() {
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
	if err := h.validateResponses(r); err != nil {
		return nil, err
	}
	out := cloneResponses(r.Responses)
	if out == nil {
		out = make(map[string]Response)
	}
	h.addErrorResponses(out)
	code := strconv.Itoa(h.status)
	if _, ok := out[code]; !ok {
		resp := Response{Description: cmp.Or(http.StatusText(h.status), "Success")}
		if !httproute.StatusForbidsBody(h.status) {
			resp.Content = Content{jsonMediaType: {Type: h.responseType}}
		}
		out[code] = resp
	}
	if r.isHead() {
		for code, resp := range out {
			resp.Content = nil
			out[code] = resp
		}
	}
	return out, nil
}

func (h typedHandler) addErrorResponses(out map[string]Response) {
	schema := cmp.Or(h.errorSchema, SchemaOf[response.ErrorResponse](""))
	add := func(code, description string) {
		if _, declared := out[code]; !declared {
			out[code] = Response{Description: description, Content: Content{jsonMediaType: schema}}
		}
	}
	add("4XX", "Client error")
	add("5XX", "Server error")
	status := func(code int) { add(strconv.Itoa(code), http.StatusText(code)) }
	status(http.StatusInternalServerError)
	if h.bodyType != nil || h.hasParams {
		status(http.StatusBadRequest)
	}
	if h.bodyType != nil {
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
	hasParams    bool
	paths        []string
	serve        func(http.ResponseWriter, *http.Request, typedOptions) error
	bodyType     reflect.Type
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
	for _, name := range h.paths {
		if !seen[name] {
			return fmt.Errorf("model path parameter %q is absent from the route", name)
		}
		delete(seen, name)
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

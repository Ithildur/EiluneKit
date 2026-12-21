package routes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/internal/httproute"
)

type httpError struct {
	status  int
	code    string
	message string
}

func (e *httpError) Error() string { return e.message }

// Error returns an error that exposes code and message to the client of a typed endpoint.
// Wrapping with %w preserves the response. Statuses outside 400–599 produce an internal error.
// Error 返回可将 code 和 message 发送给客户端的强类型端点错误。
// 使用 %w 包装后仍保留原响应。状态码超出 400–599 时按内部错误处理。
func Error(status int, code, message string) error {
	if status < 400 || status > 599 {
		return fmt.Errorf("routes: invalid HTTP error status %d", status)
	}
	return &httpError{status: status, code: code, message: message}
}

func writeHandlerError(w http.ResponseWriter, err error) {
	if e, ok := errors.AsType[*httpError](err); ok {
		response.WriteJSONError(w, e.status, e.code, e.message)
		return
	}
	response.WriteJSONError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}

// Status sets a typed endpoint's success status in HTTP and OpenAPI.
// Registration panics for non-2xx statuses, legacy handlers, or a result other than struct{} for 204 or 205.
// Status 设置强类型端点的 HTTP 和 OpenAPI 成功状态码。
// 状态码超出 2xx、用于旧版处理函数或 204、205 的返回类型不是 struct{} 时，注册会 panic。
func Status(status int) RouteOption {
	return func(r *Route) {
		h, ok := r.Handler.(*modelHandler)
		if !ok {
			panic("routes: Status requires a typed endpoint")
		}
		if status < 200 || status > 299 {
			panic(fmt.Sprintf("routes: %s %s: invalid success status %d", r.Method, r.Path, status))
		}
		h.status = status
		// During registration, finalize only after all response options have run.
		// 注册期间要等所有响应选项生效后再生成契约。
		if h.responseType != nil {
			h.finalizeResponses(r)
		}
	}
}

// Handle registers a JSON endpoint. Req is a struct with path, query, header or json tags.
// Use struct{} for no input. A struct{} result defaults to 204 without a body, other results to 200 JSON.
// Invalid models panic at registration. Path names are checked at mount.
// Handle 注册 JSON 端点。Req 是带 path、query、header 或 json 标签的结构体。
// 无输入时使用 struct{}。返回类型为 struct{} 时默认发送 204 空响应，其他类型默认返回 200 JSON。
// 无效模型在注册时 panic，路径参数名在挂载时检查。
func (b *Blueprint) Handle[Req, Resp any](method, path, summary string, fn func(context.Context, Req) (Resp, error), opts ...RouteOption) {
	if fn == nil {
		panic("routes: nil handler function")
	}
	route := Route{Method: method, Path: path, Summary: summary}
	var defaults Req
	input, err := compileInput(&route, reflect.ValueOf(&defaults).Elem())
	if err != nil {
		panic(fmt.Sprintf("routes: %s %s: %v", method, path, err))
	}
	result := reflect.TypeFor[Resp]()
	if err := checkJSONModel(result, httproute.HasJSONEncoder); err != nil {
		panic(fmt.Sprintf("routes: %s %s: response: %v", method, path, err))
	}
	route.addErrorResponses(&input)
	empty := result == reflect.TypeFor[struct{}]()
	handler := &modelHandler{paths: input.paths, status: http.StatusOK}
	if empty {
		handler.status = http.StatusNoContent
	}
	// Options may clone the route. The shared function must use the serving copy's options.
	// 路由选项可能复制路由，共享函数必须使用当前副本的配置。
	handler.serve = func(w http.ResponseWriter, r *http.Request, cfg modelOptions) error {
		req, failure := input.bind(r, defaults)
		if failure != nil {
			return failure.responseError(r, cfg.mapBindingError)
		}
		ctx := &handlerContext{Context: r.Context(), Request: r, status: cfg.status, emptyResult: empty}
		out, err := fn(ctx, req)
		if err != nil {
			return err
		}
		if len(ctx.header) != 0 {
			w = &successWriter{ResponseWriter: w, header: ctx.header}
		}
		if withoutBody(ctx.status) {
			w.WriteHeader(ctx.status)
			return nil
		}
		response.WriteJSON(w, ctx.status, out)
		return nil
	}
	route.Handler = handler
	applyOptions(&route, opts)
	owned := route.Clone()
	if h, ok := owned.Handler.(*modelHandler); ok {
		handler = h
	}
	handler.responseType = result
	handler.finalizeResponses(&owned)
	b.addOwned(owned)
}

func (h *modelHandler) finalizeResponses(r *Route) {
	status := h.status
	if withoutBody(status) && h.responseType != reflect.TypeFor[struct{}]() {
		panic(fmt.Sprintf("routes: %s %s: status %d requires a struct{} result", r.Method, r.Path, status))
	}
	// Middleware can send additional responses independently of the handler result.
	// 中间件可以独立于处理函数的返回值发送其他响应。
	for _, code := range []string{"204", "205"} {
		if len(r.Responses[code].Content) != 0 {
			panic(fmt.Sprintf("routes: %s %s: status %s cannot have a response body", r.Method, r.Path, code))
		}
	}
	// net/http omits the body for every HEAD response, including errors.
	// net/http 省略所有 HEAD 响应的响应体，包括错误响应。
	head := strings.EqualFold(strings.TrimSpace(r.Method), http.MethodHead)
	if head {
		for code, resp := range r.Responses {
			resp.Content = nil
			r.Responses[code] = resp
		}
	}
	if prev := h.inferredStatus; prev != 0 {
		// Callers can also edit Responses directly on a route copy.
		// 调用方也可以直接修改路由副本的 Responses。
		code := strconv.Itoa(prev)
		old, inferred := r.Responses[code], h.successResponse(prev, head)
		if old.Description == inferred.Description && len(old.Headers) == 0 && maps.Equal(old.Content, inferred.Content) {
			delete(r.Responses, code)
		}
		h.inferredStatus = 0
	}
	code := strconv.Itoa(status)
	if declared, ok := r.Responses[code]; ok {
		if !head && !withoutBody(status) && len(declared.Content) == 0 {
			panic(fmt.Sprintf("routes: %s %s: status %d requires a response body", r.Method, r.Path, status))
		}
		return
	}
	Respond(code, h.successResponse(status, head))(r)
	h.inferredStatus = status
}

func (h *modelHandler) successResponse(status int, head bool) Response {
	resp := Response{Description: cmp.Or(http.StatusText(status), "Success")}
	if !head && !withoutBody(status) {
		resp.Content = Content{jsonMediaType: {Type: h.responseType}}
	}
	return resp
}

func (r *Route) addErrorResponses(input *inputPlan) {
	schema := SchemaOf[response.ErrorResponse]("")
	content := Content{jsonMediaType: schema}
	Respond("4XX", Response{Description: "Client error", Content: content})(r)
	Respond("5XX", Response{Description: "Server error", Content: content})(r)
	add := func(status int) {
		JSONResponse(status, http.StatusText(status), schema)(r)
	}
	add(http.StatusInternalServerError)
	if input.bodyPtr != nil || len(input.fields) != 0 {
		add(http.StatusBadRequest)
	}
	if input.bodyPtr != nil {
		add(http.StatusRequestEntityTooLarge)
		add(http.StatusUnsupportedMediaType)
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

type modelHandler struct {
	modelOptions
	paths          []string
	serve          func(http.ResponseWriter, *http.Request, modelOptions) error
	responseType   reflect.Type
	inferredStatus int
}

type modelOptions struct {
	status          int
	mapBindingError BindingErrorMapper
}

func (h *modelHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h.serve(w, r, h.modelOptions); err != nil {
		writeHandlerError(w, err)
	}
}

func (h *modelHandler) bindPath(path string) (http.HandlerFunc, error) {
	names := pathParamNames(path)
	if len(h.paths) != len(names) {
		return nil, fmt.Errorf("model expects path parameters %q, route has %q", h.paths, names)
	}
	if err := checkPathParams(names, h.paths); err != nil {
		return nil, err
	}
	return h.ServeHTTP, nil
}

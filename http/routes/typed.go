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
	if err := checkJSONModel(reflect.TypeFor[Resp](), httproute.HasJSONEncoder); err != nil {
		panic(fmt.Sprintf("routes: %s %s: response: %v", method, path, err))
	}
	route.addErrorResponses(&input)
	handler := &modelHandler{paths: input.paths}
	route.Handler = handler
	applyOptions(&route, opts)
	// Options may supply response maps shared by several endpoints.
	// 选项提供的响应映射可能由多个端点共享。
	owned := route.Clone()
	status, emptyResult := owned.finalizeResponses(handler.status, SchemaOf[Resp](""))

	handler.HandlerFunc = func(w http.ResponseWriter, r *http.Request) {
		req := defaults
		if len(input.fields) != 0 && !input.readParams(w, r, reflect.ValueOf(&req).Elem()) {
			return
		}
		if input.bodyPtr != nil {
			var ok bool
			req, ok = input.readJSON(w, r, req)
			if !ok {
				return
			}
		}
		ctx := &handlerContext{Context: r.Context(), Request: r, status: status, emptyResult: emptyResult}
		out, err := fn(ctx, req)
		if err != nil {
			writeHandlerError(w, err)
			return
		}
		if len(ctx.header) != 0 {
			w = &successWriter{ResponseWriter: w, header: ctx.header}
		}
		if withoutBody(ctx.status) {
			w.WriteHeader(ctx.status)
			return
		}
		response.WriteJSON(w, ctx.status, out)
	}
	b.addOwned(owned)
}

func (r *Route) finalizeResponses(status int, result SchemaRef) (int, bool) {
	empty := result.Type == reflect.TypeFor[struct{}]()
	if status == 0 && empty {
		status = http.StatusNoContent
	}
	status = cmp.Or(status, http.StatusOK)
	if withoutBody(status) && !empty {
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
	noBody := head || withoutBody(status)
	declared, explicit := r.Responses[strconv.Itoa(status)]
	description := cmp.Or(http.StatusText(status), "Success")
	switch {
	case explicit && !noBody && len(declared.Content) == 0:
		panic(fmt.Sprintf("routes: %s %s: status %d requires a response body", r.Method, r.Path, status))
	case !explicit && noBody:
		EmptyResponse(status, description)(r)
	case !explicit:
		JSONResponse(status, description, result)(r)
	}
	return status, empty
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
	http.HandlerFunc
	paths  []string
	status int
}

func (h *modelHandler) bindPath(path string) (http.HandlerFunc, error) {
	names := pathParamNames(path)
	if len(h.paths) != len(names) {
		return nil, fmt.Errorf("model expects path parameters %q, route has %q", h.paths, names)
	}
	if err := checkPathParams(names, h.paths); err != nil {
		return nil, err
	}
	return h.HandlerFunc, nil
}

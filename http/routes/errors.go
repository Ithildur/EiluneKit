package routes

import (
	"errors"
	"net/http"

	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/internal/httproute"
)

// ErrorMapper maps ordinary handler errors and [EncodingError] to [Error] or [JSONError].
// Returning nil or any other error produces the built-in 500 response.
// ErrorMapper 将普通处理函数错误和 [EncodingError] 映射为 [Error] 或 [JSONError]。
// 返回 nil 或其他错误时发送内置 500 响应。
type ErrorMapper func(*http.Request, error) error

// EncodingError wraps a failure to encode a typed result or an error response.
// EncodingError 包装强类型结果或错误响应的编码错误。
type EncodingError struct {
	Err error
}

func (e *EncodingError) Error() string { return "routes: encode JSON response: " + e.Err.Error() }
func (e *EncodingError) Unwrap() error { return e.Err }

// DefaultErrorMapper applies to typed routes without their own mapper.
// DefaultErrorMapper 为未指定错误映射的强类型路由设置默认值。
func DefaultErrorMapper(fn ErrorMapper) BlueprintOption {
	return func(c *routeDefaults) { c.mapError = fn }
}

// MapError overrides the error mapper on one typed endpoint. A nil mapper inherits the default.
// MapError 覆盖强类型端点的错误映射。传入 nil 时继承默认映射。
func MapError(fn ErrorMapper) RouteOption {
	return func(r *Route) {
		h := r.typed()
		h.mapError = fn
		r.Handler = h
	}
}

func (cfg typedOptions) writeJSON(w http.ResponseWriter, r *http.Request, status int, body any, pending http.Header) {
	err := httproute.WriteJSON(w, status, body, pending)
	if err == nil {
		return
	}
	if cfg.mapError != nil {
		mapped := cfg.mapError(r, &EncodingError{Err: err})
		if e, ok := errors.AsType[*httproute.Error](mapped); ok {
			// The public writer falls back directly if this body also fails.
			// 兜底响应再次编码失败时，公共写入函数直接发送固定响应。
			response.WriteJSON(w, e.Status, e.Body)
			return
		}
	}
	httproute.WriteInternalError(w)
}

// DefaultErrorSchema sets the schema of automatically declared typed error responses.
// It does not change runtime responses.
// DefaultErrorSchema 设置强类型路由自动声明的错误响应模型，不改变实际响应。
func DefaultErrorSchema(schema SchemaRef) BlueprintOption {
	return func(c *routeDefaults) {
		if schema.Type == nil {
			panic("routes: error schema type is required")
		}
		c.errorSchema = schema
	}
}

// ErrorSchema overrides the automatic error schema. Explicit responses take precedence.
// ErrorSchema 覆盖自动声明的错误模型。显式声明的响应优先。
func ErrorSchema(schema SchemaRef) RouteOption {
	return func(r *Route) {
		h := r.typed()
		if schema.Type == nil {
			panic("routes: error schema type is required")
		}
		h.errorSchema = schema
		r.Handler = h
	}
}

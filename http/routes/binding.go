package routes

import "net/http"

// BindingErrorKind identifies why request binding failed.
// BindingErrorKind 标识请求绑定失败的原因。
type BindingErrorKind string

const (
	InvalidQuery         BindingErrorKind = "invalid_query"
	MissingParameter     BindingErrorKind = "missing_parameter"
	RepeatedParameter    BindingErrorKind = "repeated_parameter"
	InvalidParameter     BindingErrorKind = "invalid_parameter"
	InvalidJSON          BindingErrorKind = "invalid_json"
	BodyTooLarge         BindingErrorKind = "body_too_large"
	UnsupportedMediaType BindingErrorKind = "unsupported_media_type"
)

// BindingSource identifies the part of the request that failed to bind.
// BindingSource 标识绑定失败的请求来源。
type BindingSource string

const (
	SourcePath   BindingSource = "path"
	SourceQuery  BindingSource = "query"
	SourceHeader BindingSource = "header"
	SourceBody   BindingSource = "body"
)

// BindingError describes the first failure while binding a typed request.
// Name is empty for a malformed query string or a body error.
// Err is the underlying error, if any, and may contain client input.
// BindingError 描述强类型请求绑定时的首个错误。
// 查询串格式错误或请求体出错时 Name 为空。Err 为底层错误，可能为 nil，也可能包含客户端输入。
type BindingError struct {
	Kind   BindingErrorKind
	Source BindingSource
	Name   string
	Err    error
}

func (e BindingError) Error() string {
	if e.Name == "" {
		return string(e.Kind)
	}
	return string(e.Kind) + ": " + string(e.Source) + " " + e.Name
}

func (e BindingError) Unwrap() error { return e.Err }

// BindingErrorMapper returns [Error] or [JSONError] to customize the response, or nil for
// the built-in response. Other errors produce a 500. The endpoint never runs.
// BindingErrorMapper 返回 [Error] 或 [JSONError] 自定义响应，返回 nil 保留内置响应，其他错误返回 500。
// 绑定失败时不调用端点处理函数。
type BindingErrorMapper func(*http.Request, BindingError) error

// DefaultBindingErrorMapper applies to typed routes without their own mapper.
// DefaultBindingErrorMapper 为未单独配置的强类型路由设置默认绑定错误映射。
func DefaultBindingErrorMapper(fn BindingErrorMapper) BlueprintOption {
	return func(c *routeDefaults) { c.mapBindingError = fn }
}

// MapBindingError overrides the Blueprint default for one typed endpoint.
// A nil mapper allows inheritance when adding the route. It panics for raw HTTP handlers.
// MapBindingError 为单个强类型端点覆盖 Blueprint 默认的绑定错误映射。
// 传入 nil 时允许在添加路由时继承默认策略。用于原生 HTTP 处理函数时 panic。
func MapBindingError(fn BindingErrorMapper) RouteOption {
	return func(r *Route) {
		h := r.typed()
		h.mapBindingError = fn
		r.Handler = h
	}
}

func (e BindingError) mapError(r *http.Request, mapper BindingErrorMapper) error {
	if mapper != nil {
		if err := mapper(r, e); err != nil {
			return err
		}
	}
	switch e.Kind {
	case InvalidQuery:
		return Error(400, "invalid_query", "invalid query string")
	case MissingParameter, RepeatedParameter, InvalidParameter:
		return Error(400, "invalid_parameter", "invalid "+string(e.Source)+" parameter: "+e.Name)
	case InvalidJSON:
		return Error(400, "invalid_json", "invalid json")
	case BodyTooLarge:
		return Error(413, "body_too_large", "request body too large")
	case UnsupportedMediaType:
		return Error(415, "unsupported_media_type", "content-type must be application/json")
	}
	panic("routes: unknown binding failure kind")
}

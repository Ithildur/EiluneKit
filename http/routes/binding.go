package routes

import "net/http"

// BindingFailureKind identifies why request binding failed.
// BindingFailureKind 标识请求绑定失败的原因。
type BindingFailureKind string

const (
	InvalidQuery         BindingFailureKind = "invalid_query"
	MissingParameter     BindingFailureKind = "missing_parameter"
	RepeatedParameter    BindingFailureKind = "repeated_parameter"
	InvalidParameter     BindingFailureKind = "invalid_parameter"
	InvalidJSON          BindingFailureKind = "invalid_json"
	BodyTooLarge         BindingFailureKind = "body_too_large"
	UnsupportedMediaType BindingFailureKind = "unsupported_media_type"
)

// BindingJSON identifies a JSON body in [BindingFailure]. It is not a valid [Parameter.In] value.
// BindingJSON 表示 [BindingFailure] 的来源是 JSON 请求体，不能用于 [Parameter.In]。
const BindingJSON ParameterLocation = "json"

// BindingFailure describes the first failure while binding a typed request.
// Name is empty for a malformed query string or a body error.
// Err is the underlying error, if any, and may contain client input.
// BindingFailure 描述强类型请求绑定时的首个错误。
// 查询串格式错误或请求体出错时 Name 为空。Err 为底层错误，可能为 nil，也可能包含客户端输入。
type BindingFailure struct {
	Kind   BindingFailureKind
	Source ParameterLocation
	Name   string
	Err    error
}

// BindingErrorMapper returns an [Error] to customize the response, or nil for
// the built-in response. Other errors produce a 500. The endpoint never runs.
// BindingErrorMapper 返回 [Error] 自定义响应，返回 nil 保留内置响应，其他错误返回 500。
// 绑定失败时不调用端点处理函数。
type BindingErrorMapper func(*http.Request, BindingFailure) error

// DefaultBindingErrorMapper applies to typed routes without their own mapper.
// DefaultBindingErrorMapper 为未单独配置的强类型路由设置默认绑定错误映射。
func DefaultBindingErrorMapper(fn BindingErrorMapper) BlueprintOption {
	return func(c *routeDefaults) { c.mapBindingError = fn }
}

// MapBindingError overrides the Blueprint default for one typed endpoint.
// A nil mapper inherits the default. Registration panics for legacy endpoints.
// MapBindingError 为单个强类型端点覆盖 Blueprint 默认的绑定错误映射。
// 传入 nil 时继承默认策略。用于旧版端点时会在注册时 panic。
func MapBindingError(fn BindingErrorMapper) RouteOption {
	return func(r *Route) {
		h, ok := r.Handler.(*modelHandler)
		if !ok {
			panic("routes: MapBindingError requires a typed endpoint")
		}
		h.mapBindingError = fn
	}
}

func (f BindingFailure) responseError(r *http.Request, mapper BindingErrorMapper) error {
	if mapper != nil {
		if err := mapper(r, f); err != nil {
			return err
		}
	}
	switch f.Kind {
	case InvalidQuery:
		return Error(400, "invalid_query", "invalid query string")
	case MissingParameter, RepeatedParameter, InvalidParameter:
		return Error(400, "invalid_parameter", "invalid "+string(f.Source)+" parameter: "+f.Name)
	case InvalidJSON:
		return Error(400, "invalid_json", "invalid json")
	case BodyTooLarge:
		return Error(413, "body_too_large", "request body too large")
	case UnsupportedMediaType:
		return Error(415, "unsupported_media_type", "content-type must be application/json")
	}
	panic("routes: unknown binding failure kind")
}

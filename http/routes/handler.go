package routes

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/Ithildur/EiluneKit/internal/routepath"
)

// HandlerFunc is the set of handler signatures accepted by BlueprintLegacy methods.
// Up to 15 extra strings receive dynamic path values in final route order.
// HandlerFunc 是 BlueprintLegacy 方法接受的 handler 签名集合。
// 最多 15 个额外 string 参数按最终路由顺序接收动态 path 值。
//
// Deprecated: Use a typed [Blueprint] handler or an [http.Handler] with [Route.Handler].
// 已弃用。使用 [Blueprint] 的强类型处理函数，或将 [http.Handler] 赋给 [Route.Handler]。
type HandlerFunc interface {
	~func(http.ResponseWriter, *http.Request) |
		~func(http.ResponseWriter, *http.Request, string) |
		~func(http.ResponseWriter, *http.Request, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string, string, string) |
		~func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string, string, string, string)
}

// paramHandler is a declaration; binding creates an independent request handler.
// paramHandler 是声明；绑定会创建独立的请求 handler。
type paramHandler struct {
	fn reflect.Value
}

func newFuncHandler[H HandlerFunc](fn H) http.Handler {
	if fn == nil {
		panic("routes: nil handler function")
	}
	v := reflect.ValueOf(fn)
	if v.Type().NumIn() == 2 {
		return convertFunc[http.HandlerFunc](v)
	}
	return &paramHandler{fn: v}
}

// Normalize named function types once, before serving requests.
// 在处理请求前一次性归一化命名函数类型。
func convertFunc[F HandlerFunc](v reflect.Value) F {
	return v.Convert(reflect.TypeFor[F]()).Interface().(F)
}

func (*paramHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "route path params are not bound", http.StatusInternalServerError)
}

func (h *paramHandler) bindPath(path string) (http.HandlerFunc, error) {
	names := pathParamNames(path)
	count := h.fn.Type().NumIn() - 2
	if len(names) != count {
		return nil, fmt.Errorf("handler expects %d path params, route has %d", count, len(names))
	}
	if err := checkPathParams(names, nil); err != nil {
		return nil, err
	}
	switch count {
	case 1:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]))
		}, nil
	case 2:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]))
		}, nil
	case 3:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]))
		}, nil
	case 4:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]))
		}, nil
	case 5:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]))
		}, nil
	case 6:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]))
		}, nil
	case 7:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]))
		}, nil
	case 8:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]))
		}, nil
	case 9:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]))
		}, nil
	case 10:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]), r.PathValue(names[9]))
		}, nil
	case 11:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]), r.PathValue(names[9]), r.PathValue(names[10]))
		}, nil
	case 12:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]), r.PathValue(names[9]), r.PathValue(names[10]), r.PathValue(names[11]))
		}, nil
	case 13:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]), r.PathValue(names[9]), r.PathValue(names[10]), r.PathValue(names[11]), r.PathValue(names[12]))
		}, nil
	case 14:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]), r.PathValue(names[9]), r.PathValue(names[10]), r.PathValue(names[11]), r.PathValue(names[12]), r.PathValue(names[13]))
		}, nil
	case 15:
		f := convertFunc[func(http.ResponseWriter, *http.Request, string, string, string, string, string, string, string, string, string, string, string, string, string, string, string)](h.fn)
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r, r.PathValue(names[0]), r.PathValue(names[1]), r.PathValue(names[2]), r.PathValue(names[3]), r.PathValue(names[4]), r.PathValue(names[5]), r.PathValue(names[6]), r.PathValue(names[7]), r.PathValue(names[8]), r.PathValue(names[9]), r.PathValue(names[10]), r.PathValue(names[11]), r.PathValue(names[12]), r.PathValue(names[13]), r.PathValue(names[14]))
		}, nil
	default:
		panic("routes: unsupported handler signature")
	}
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

func checkPathParams(names, required []string) error {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			return fmt.Errorf("duplicate path param %q", name)
		}
		seen[name] = true
	}
	for _, name := range required {
		if !seen[name] {
			return fmt.Errorf("model path parameter %q is absent from the route", name)
		}
	}
	return nil
}

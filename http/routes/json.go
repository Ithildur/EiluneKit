package routes

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
)

type jsonPolicy struct {
	options    *decoder.JSONOptions
	strictJSON *bool
	decode     decoder.JSONDecoder
}

func (h *typedHandler) inheritJSON(parent jsonPolicy) {
	if h.bodyType == nil {
		return
	}
	if h.options == nil {
		h.options = parent.options
		if h.strictJSON == nil {
			h.strictJSON = parent.strictJSON
		}
	}
	if h.decode == nil {
		h.decode = parent.decode
	}
	if h.decode == nil && h.options != nil && h.options.ValidateFields {
		jsonmodel.InputFor(reflect.PointerTo(h.bodyType))
	}
}

func (p *jsonPolicy) setOptions(opts decoder.JSONOptions) {
	if err := opts.Validate(); err != nil {
		panic(err)
	}
	p.options, p.strictJSON = &opts, nil
}

func (p jsonPolicy) resolved() (opts decoder.JSONOptions) {
	if p.options != nil {
		opts = *p.options
	}
	if p.strictJSON != nil {
		opts.DisallowUnknownFields = *p.strictJSON
	}
	return opts
}

func (p jsonPolicy) decodeBody(r *http.Request, dst any) error {
	opts := p.resolved()
	if p.decode != nil {
		return p.decode(r, dst, opts)
	}
	return decoder.DecodeJSONBodyWithOptions(r, dst, opts)
}

// DefaultJSONOptions replaces the inherited JSON options. Negative limits panic.
// DefaultJSONOptions 整体替换继承的 JSON 配置。上限为负时 panic。
func DefaultJSONOptions(opts decoder.JSONOptions) BlueprintOption {
	return func(c *routeDefaults) { c.setOptions(opts) }
}

// JSONOptions replaces all options for a typed JSON endpoint, including zero values.
// JSONOptions 整体替换强类型 JSON 端点的解码配置，零值也生效。
func JSONOptions(opts decoder.JSONOptions) RouteOption {
	return func(r *Route) {
		h := r.jsonHandler()
		h.setOptions(opts)
		r.Handler = h
	}
}

// DefaultJSONDecoder sets the body decoder for typed routes without one.
// DefaultJSONDecoder 为未指定解码器的强类型路由设置请求体解码器。
func DefaultJSONDecoder(fn decoder.JSONDecoder) BlueprintOption {
	return func(c *routeDefaults) { c.decode = fn }
}

// JSONDecoder overrides body decoding for a typed JSON endpoint. A nil decoder inherits the default.
// JSONDecoder 覆盖强类型 JSON 端点的请求体解码器。传入 nil 时继承默认解码器。
func JSONDecoder(fn decoder.JSONDecoder) RouteOption {
	return func(r *Route) {
		h := r.jsonHandler()
		h.decode = fn
		r.Handler = h
	}
}

// DefaultStrictJSON sets the unknown-field policy for typed routes without one.
// By default, JSON binding ignores unknown fields.
// DefaultStrictJSON 为未指定策略的强类型路由设置未知字段处理方式。默认忽略未知字段。
func DefaultStrictJSON(enabled bool) BlueprintOption {
	return func(c *routeDefaults) { c.strictJSON = &enabled }
}

// StrictJSON overrides the Blueprint policy for one typed JSON route.
// When enabled, unknown JSON fields cause [InvalidJSON]. It panics for WebSocket or raw handlers.
// StrictJSON 覆盖单个强类型 JSON 路由的蓝图策略。启用后未知字段导致 [InvalidJSON]。
// 用于 WebSocket 或原生 HTTP 处理函数时 panic。
func StrictJSON(enabled bool) RouteOption {
	return func(r *Route) {
		h := r.jsonHandler()
		h.strictJSON = &enabled
		r.Handler = h
	}
}

// JSONBinding reports the built-in decoder's options for the bound body type.
// JSONBinding 返回内置解码器对实际绑定的请求体类型使用的配置。
func (h typedHandler) JSONBinding(t reflect.Type) (decoder.JSONOptions, bool) {
	if h.decode != nil || h.bodyType == nil || h.bodyType != t {
		return decoder.JSONOptions{}, false
	}
	return h.resolved(), true
}

func (b *binder) compileBody(req reflect.Value, fields []reflect.StructField) (reflect.Type, error) {
	body := req.Type()
	if len(b.params) != 0 {
		if jsonmodel.HasDecoder(body) {
			return nil, errors.New("custom request decoding requires a JSON-only model")
		}
		// Only mixed requests need a separate body type and a field mapping.
		// 只有混合来源的请求需要单独的请求体类型和字段映射。
		b.bodyFields = make([]int, len(fields))
		for i, f := range fields {
			b.bodyFields[i] = f.Index[0]
		}
		body = reflect.StructOf(fields)
	}
	return body, checkJSONModel(body, jsonmodel.HasDecoder)
}

// Check each reachable JSON type once, stopping at custom codecs.
// 每个可达的 JSON 类型只检查一次，遇到自定义编解码器时停止。
func checkJSONModel(root reflect.Type, custom func(reflect.Type) bool) error {
	duration := reflect.TypeFor[time.Duration]()
	seen := make(map[reflect.Type]bool)
	var visit func(reflect.Type) error
	visit = func(t reflect.Type) error {
		if t == duration {
			return errors.New("time.Duration has no default JSON representation, use an integer with explicit units or a custom codec")
		}
		if seen[t] {
			return nil
		}
		seen[t] = true
		if custom(t) {
			return nil
		}
		switch t.Kind() {
		case reflect.Map:
			if err := visit(t.Key()); err != nil {
				return err
			}
			return visit(t.Elem())
		case reflect.Pointer, reflect.Array, reflect.Slice:
			return visit(t.Elem())
		case reflect.Struct:
			// Probe field names with JSON v2 only when it won't call a custom decoder.
			// 仅在不会调用自定义解码器时，用 JSON v2 检查字段名。
			if !jsonmodel.HasDecoder(t) {
				if err := json.Unmarshal([]byte("{}"), reflect.New(t).Interface()); err != nil {
					return err
				}
			}
			fields, _ := jsonmodel.Fields(t)
			for _, f := range fields {
				if err := visit(f.Type); err != nil {
					return fmt.Errorf("%s.%s: %w", t, f.GoName, err)
				}
			}
		}
		return nil
	}
	return visit(root)
}

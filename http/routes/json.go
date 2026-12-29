package routes

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/Ithildur/EiluneKit/internal/httproute"
)

// DefaultStrictJSON sets the unknown-field policy for typed routes without one.
// By default, JSON binding ignores unknown fields.
// DefaultStrictJSON 为未指定策略的强类型路由设置未知字段处理方式。默认忽略未知字段。
func DefaultStrictJSON(enabled bool) BlueprintOption {
	return func(c *routeDefaults) { c.strictJSON = &enabled }
}

// StrictJSON overrides the Blueprint policy for one typed route.
// When enabled, unknown JSON fields cause [InvalidJSON]. It panics for raw handlers.
// StrictJSON 覆盖单个强类型路由的蓝图策略。启用后未知字段导致 [InvalidJSON]。
// 用于原生 HTTP 处理函数时 panic。
func StrictJSON(enabled bool) RouteOption {
	return func(r *Route) {
		h := r.typed()
		h.strictJSON = &enabled
		r.Handler = h
	}
}

func (h typedOptions) rejectUnknown() bool {
	return h.strictJSON != nil && *h.strictJSON
}

// OpenAPI follows the binder only for its own body type.
// OpenAPI 仅对绑定器实际解码的请求体类型使用绑定策略。
func (h typedHandler) AllowsUnknownJSONFields(t reflect.Type) bool {
	return h.bodyType != nil && h.bodyType == t && !h.rejectUnknown()
}

func (b *binder) compileBody(req reflect.Value, fields []reflect.StructField) (reflect.Type, error) {
	body := req.Type()
	if len(b.params) != 0 {
		if httproute.HasJSONDecoder(req.Addr().Interface()) {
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
	return body, checkJSONModel(body, httproute.HasJSONDecoder)
}

// Check each reachable JSON type once, stopping at custom codecs.
// 每个可达的 JSON 类型只检查一次，遇到自定义编解码器时停止。
func checkJSONModel(root reflect.Type, custom func(any) bool) error {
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
		ptr := reflect.Zero(reflect.PointerTo(t)).Interface()
		if custom(ptr) {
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
			if !httproute.HasJSONDecoder(ptr) {
				if err := json.Unmarshal([]byte("{}"), reflect.New(t).Interface()); err != nil {
					return err
				}
			}
			for _, f := range httproute.JSONFields(t) {
				if err := visit(f.Type); err != nil {
					return fmt.Errorf("%s.%s: %w", t, f.GoName, err)
				}
			}
		}
		return nil
	}
	return visit(root)
}

package routes

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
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
	if h.input.body == nil {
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
		jsonmodel.InputFor(h.input.body.ptrType)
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

// Decode into **T to distinguish JSON null from a zero value.
// 解码到 **T，以区分 JSON null 和零值。
func (p jsonPolicy) decodeBody(r *http.Request, dst any) *BindingError {
	if p.decode == nil {
		p.decode = decoder.DecodeJSONBodyWithOptions
	}
	if err := p.decode(r, dst, p.resolved()); err != nil || reflect.ValueOf(dst).Elem().IsNil() {
		return bodyError(err)
	}
	return nil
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
	if h.decode != nil || h.input.body == nil || h.input.body.ptrType.Elem() != t {
		return decoder.JSONOptions{}, false
	}
	return h.resolved(), true
}

type prefixedBody struct {
	io.ReadCloser
	first     [1]byte
	pending   bool
	remaining int
}

// Only an optional body with unknown length needs a one-byte presence check.
// 仅在可选请求体长度未知时读取一个字节，判断是否有正文。
func probeBody(r *http.Request) (bool, error) {
	body := &prefixedBody{ReadCloser: r.Body}
	for {
		n, err := r.Body.Read(body.first[:])
		if err != nil && err != io.EOF {
			return false, err
		}
		if n != 0 {
			body.pending = true
			r.Body = body
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
	}
}

func (b *prefixedBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	// An HTTP/1 chunk may stall until the read buffer fills. Split reads at
	// the decoder's original boundaries, including when the probe ended a chunk.
	// HTTP/1 分块可能等到读满缓冲区才返回。保留解码器原来的读取边界，
	// 包括首字节恰好单独占一个分块的情况。
	if b.pending {
		b.pending = false
		b.remaining = len(p) - 1
		p[0] = b.first[0]
		return 1, nil
	}
	size := len(p)
	if b.remaining > 0 {
		p = p[:min(size, b.remaining)]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining = 0
	if n == len(p) {
		b.remaining = size - n
	}
	return n, err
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

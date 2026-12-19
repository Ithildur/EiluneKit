package routes

import (
	"encoding"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/Ithildur/EiluneKit/internal/httproute"
)

func (p *inputPlan) compileBody(req reflect.Value, fields []reflect.StructField) (reflect.Type, error) {
	body := req.Type()
	if len(p.fields) != 0 {
		if customJSONDecoder(req.Addr().Interface()) {
			return nil, errors.New("custom request decoding requires a JSON-only model")
		}
		// Only mixed requests need a separate body type and a field mapping.
		// 只有混合来源的请求需要单独的请求体类型和字段映射。
		p.bodyFields = make([]int, len(fields))
		for i, f := range fields {
			p.bodyFields[i] = f.Index[0]
		}
		body = reflect.StructOf(fields)
	}
	return body, checkJSONModel(body, customJSONDecoder)
}

func customJSONDecoder(ptr any) bool {
	switch ptr.(type) {
	case json.Unmarshaler, json.UnmarshalerFrom, encoding.TextUnmarshaler:
		return true
	}
	return false
}

func customJSONEncoder(ptr any) bool {
	switch ptr.(type) {
	case json.Marshaler, json.MarshalerTo, encoding.TextMarshaler, encoding.TextAppender:
		return true
	}
	return false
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
			if !customJSONDecoder(ptr) {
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

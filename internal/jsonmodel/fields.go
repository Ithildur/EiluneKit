// Package jsonmodel resolves Go fields and methods used by JSON v2.
// Package jsonmodel 解析 JSON v2 使用的 Go 字段和方法。
package jsonmodel

import (
	"cmp"
	"encoding"
	"encoding/json/v2"
	"reflect"
	"slices"
	"strings"
)

// HasEncoder reports whether *T provides a custom JSON v2 encoder.
// HasEncoder 判断 *T 是否提供自定义 JSON v2 编码方法。
func HasEncoder(t reflect.Type) bool {
	switch reflect.Zero(reflect.PointerTo(t)).Interface().(type) {
	case json.Marshaler, json.MarshalerTo, encoding.TextMarshaler, encoding.TextAppender:
		return true
	}
	return false
}

// HasDecoder reports whether *T provides a custom JSON v2 decoder.
// HasDecoder 判断 *T 是否提供自定义 JSON v2 解码方法。
func HasDecoder(t reflect.Type) bool {
	switch reflect.Zero(reflect.PointerTo(t)).Interface().(type) {
	case json.Unmarshaler, json.UnmarshalerFrom, encoding.TextUnmarshaler:
		return true
	}
	return false
}

// CheckFields lets JSON v2 validate a struct's tags without calling a custom decoder.
// CheckFields 使用 JSON v2 检查结构体标签，跳过自定义解码器。
func CheckFields(t reflect.Type) error {
	if HasDecoder(t) {
		return nil
	}
	return json.Unmarshal([]byte("{}"), reflect.New(t).Interface())
}

// Field identifies a member of a JSON object.
// Field 表示 JSON 对象的成员。
type Field struct {
	Name   string
	GoName string
	Type   reflect.Type
	Owner  reflect.Type
	Tag
	Parent         *Field
	ThroughPointer bool

	tagged bool
	depth  int
}

// Tag keeps the original field tags and the JSON v2 options used by Kit.
// Tag 保留原始字段标签和 Kit 使用的 JSON v2 选项。
type Tag struct {
	reflect.StructTag
	OmitEmpty         bool
	OmitZero          bool
	Stringify         bool
	HasUnknownOptions bool
	embed             bool
	ignoreCase        bool
}

func parseField(f reflect.StructField) (Field, bool) {
	raw := f.Tag.Get("json")
	if raw == "-" || !f.IsExported() && !f.Anonymous {
		return Field{}, false
	}
	name, options, _ := strings.Cut(raw, ",")
	field := Field{
		Name: cmp.Or(name, f.Name), GoName: f.Name, Type: f.Type, StructTag: f.Tag,
		tagged: name != "", embed: f.Anonymous && name == "",
	}
	for option := range strings.SplitSeq(options, ",") {
		switch option {
		case "embed":
			field.embed = true
		case "omitempty":
			field.OmitEmpty = true
		case "omitzero":
			field.OmitZero = true
		case "case:ignore":
			field.ignoreCase = true
		case "string":
			field.Stringify = true
		case "", "case:strict":
		default:
			field.HasUnknownOptions = true
		}
	}
	return field, true
}

// FallbackType is the value type of an embedded map or raw JSON fallback.
// FallbackType 返回嵌入映射或原始 JSON 兜底字段接收的值类型。
func (f Field) FallbackType() reflect.Type {
	t := f.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Map {
		return t.Elem()
	}
	return reflect.TypeFor[any]()
}

// Fields returns the visible JSON members and reports whether any fields
// were embedded. Shallower fields win, then explicit names. Equal contenders cancel.
// Fields 返回可见 JSON 成员，并报告是否有嵌入。浅层优先，同层显式命名优先，仍有歧义则忽略。
func Fields(t reflect.Type) ([]Field, bool) {
	var fields []Field
	var embedded bool
	index := make(map[string]int)
	var collect func(reflect.Type, *Field)
	collect = func(t reflect.Type, parent *Field) {
		depth := 0
		for p := parent; p != nil; p = p.Parent {
			if p.Owner == t {
				return
			}
			depth++
		}
		throughPointer := parent != nil && (parent.ThroughPointer || parent.Type.Kind() == reflect.Pointer)
		for f := range t.Fields() {
			field, ok := parseField(f)
			if !ok {
				continue
			}
			field.Owner, field.Parent = t, parent
			field.depth, field.ThroughPointer = depth, throughPointer
			if field.embed {
				embedded = true
				child := f.Type
				if child.Kind() == reflect.Pointer {
					child = child.Elem()
				}
				if child.Kind() == reflect.Struct {
					collect(child, new(field))
					continue
				}
				// Embedded maps and jsontext.Value compete for the same unnamed fallback.
				// 嵌入的 map 和 jsontext.Value 共用一个无名字段，按深度决定优先级。
				field.Name = ""
			}

			i, found := index[field.Name]
			if !found {
				index[field.Name] = len(fields)
				fields = append(fields, field)
				continue
			}
			prev := &fields[i]
			if field.depth < prev.depth || (field.depth == prev.depth && field.tagged && !prev.tagged) {
				*prev = field
			} else if field.depth == prev.depth && field.tagged == prev.tagged {
				prev.Type = nil
			}
		}
	}
	collect(t, nil)
	return slices.DeleteFunc(fields, func(f Field) bool { return f.Type == nil }), embedded
}

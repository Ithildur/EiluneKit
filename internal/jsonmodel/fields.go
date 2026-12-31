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

// Field identifies a member of a JSON object.
// Field 表示 JSON 对象的成员。
type Field struct {
	Name           string
	GoName         string
	Type           reflect.Type
	Owner          reflect.Type
	Tag            reflect.StructTag
	Parent         *Field
	ThroughPointer bool

	depth  int
	tagged bool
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

// Omission returns the omitempty and omitzero flags of a JSON field.
// Omission 返回 JSON 字段的 omitempty 和 omitzero 标记。
func Omission(tag reflect.StructTag) (empty, zero bool) {
	_, flags, _ := strings.Cut(tag.Get("json"), ",")
	for flag := range strings.SplitSeq(flags, ",") {
		switch flag {
		case "omitempty":
			empty = true
		case "omitzero":
			zero = true
		}
	}
	return empty, zero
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
			tag := f.Tag.Get("json")
			if tag == "-" || (!f.IsExported() && !f.Anonymous) {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			field := Field{
				Name: cmp.Or(name, f.Name), GoName: f.Name, Type: f.Type, Owner: t, Tag: f.Tag,
				depth: depth, tagged: name != "", Parent: parent, ThroughPointer: throughPointer,
			}
			if (f.Anonymous && name == "") || tag == ",embed" {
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

package httproute

import (
	"cmp"
	"encoding"
	"encoding/json/v2"
	"reflect"
	"slices"
	"strings"
)

// HasJSONEncoder checks the pointer method set used by JSON v2.
// HasJSONEncoder 检查 JSON v2 编码时使用的指针方法集。
func HasJSONEncoder(ptr any) bool {
	switch ptr.(type) {
	case json.Marshaler, json.MarshalerTo, encoding.TextMarshaler, encoding.TextAppender:
		return true
	}
	return false
}

// HasJSONDecoder checks the pointer method set used by JSON v2.
// HasJSONDecoder 检查 JSON v2 解码时使用的指针方法集。
func HasJSONDecoder(ptr any) bool {
	switch ptr.(type) {
	case json.Unmarshaler, json.UnmarshalerFrom, encoding.TextUnmarshaler:
		return true
	}
	return false
}

// JSONField identifies a member of a JSON object.
// JSONField 表示 JSON 对象的成员。
type JSONField struct {
	Name   string
	GoName string
	Type   reflect.Type
	Owner  reflect.Type
	Tag    reflect.StructTag

	depth  int
	tagged bool
}

// JSONFields resolves embedded fields by JSON name. Shallower fields win,
// then explicitly named fields. Equal contenders cancel each other out.
// JSONFields 按 JSON 名称解析嵌入字段。浅层优先，同层显式命名优先，仍有歧义则忽略。
func JSONFields(t reflect.Type) []JSONField {
	var fields []JSONField
	index := make(map[string]int)
	var collect func(reflect.Type, []reflect.Type)
	collect = func(t reflect.Type, parents []reflect.Type) {
		if slices.Contains(parents, t) {
			return
		}
		parents = append(parents, t)
		for f := range t.Fields() {
			tag := f.Tag.Get("json")
			if tag == "-" || (!f.IsExported() && !f.Anonymous) {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			field := JSONField{
				Name: cmp.Or(name, f.Name), GoName: f.Name, Type: f.Type, Owner: t, Tag: f.Tag,
				depth: len(parents), tagged: name != "",
			}
			if (f.Anonymous && name == "") || tag == ",embed" {
				child := f.Type
				if child.Kind() == reflect.Pointer {
					child = child.Elem()
				}
				if child.Kind() == reflect.Struct {
					collect(child, parents)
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
	return slices.DeleteFunc(fields, func(f JSONField) bool { return f.Type == nil })
}

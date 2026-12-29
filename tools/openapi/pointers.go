package openapi

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Ithildur/EiluneKit/internal/httproute"
	"github.com/invopop/jsonschema"
)

type schemaAlias interface{ JSONSchemaAlias() any }
type propertyAlias interface{ JSONSchemaProperty(string) any }
type schemaProvider interface{ JSONSchema() *jsonschema.Schema }
type schemaExtender interface{ JSONSchemaExtend(*jsonschema.Schema) }

// A schema alias describes the JSON value. A pointer to it can still encode as null.
// Schema 别名描述 JSON 值，指向它的指针仍可编码为 null。
func wireType(t reflect.Type) (reflect.Type, bool) {
	var aliases []reflect.Type
	nullable := false
	for {
		nullable = nullable || t.Kind() == reflect.Pointer
		t = indirectType(t)
		if !t.Implements(reflect.TypeFor[schemaAlias]()) {
			return t, nullable
		}
		if slices.Contains(aliases, t) {
			panic(fmt.Errorf("cyclic JSONSchemaAlias for %s", t))
		}
		aliases = append(aliases, t)
		alias := reflect.Zero(t).Interface().(schemaAlias)
		next := reflect.TypeOf(alias.JSONSchemaAlias())
		if next == nil {
			panic(fmt.Errorf("JSONSchemaAlias for %s returned nil", t))
		}
		t = next
	}
}

func propertyType(f httproute.JSONField) reflect.Type {
	if f.Owner.Implements(reflect.TypeFor[propertyAlias]()) {
		alias := reflect.Zero(f.Owner).Interface().(propertyAlias)
		if v := alias.JSONSchemaProperty(f.Name); v != nil {
			return reflect.TypeOf(v)
		}
	}
	return f.Type
}

// Normalize the reflector's nullable union in place and return its value schema.
// JSONSchemaExtend may have added other constraints to the same node.
// 原地转换生成器创建的 nullable 联合类型，返回其中的值 schema。
// JSONSchemaExtend 可能在同一节点上添加了其他约束。
func normalizeNullable(s *jsonschema.Schema, tag reflect.StructTag) *jsonschema.Schema {
	if len(s.OneOf) != 2 || s.OneOf[1].Type != "null" ||
		!slices.Contains(strings.Split(tag.Get("jsonschema"), ","), "nullable") {
		return nil
	}
	if len(s.AnyOf) != 0 {
		s.AllOf = append(s.AllOf, &jsonschema.Schema{AnyOf: s.AnyOf})
	}
	s.AnyOf, s.OneOf = s.OneOf, nil
	return s.AnyOf[0]
}

// Apply JSON v2 field semantics without making shared definitions nullable.
// 按 JSON v2 处理字段语义，指针允许 null 的约束只作用于引用处。
func applyJSONFields(t reflect.Type, root *jsonschema.Schema) {
	resolve := func(s *jsonschema.Schema) *jsonschema.Schema {
		if name, ok := strings.CutPrefix(s.Ref, "#/$defs/"); ok {
			return root.Definitions[name]
		}
		return s
	}
	seen := make(map[*jsonschema.Schema]bool)
	var visit func(reflect.Type, *jsonschema.Schema, reflect.StructTag) *jsonschema.Schema
	visit = func(t reflect.Type, ref *jsonschema.Schema, tag reflect.StructTag) *jsonschema.Schema {
		if ref == nil || ref == jsonschema.FalseSchema {
			return ref
		}
		t, pointer := wireType(t)
		s := ref
		if value := normalizeNullable(ref, tag); value != nil {
			s = value
		} else if pointer {
			ref = &jsonschema.Schema{AnyOf: []*jsonschema.Schema{ref, {Type: "null"}}}
		}
		if t.Implements(reflect.TypeFor[schemaProvider]()) {
			return ref
		}
		s = resolve(s)
		if s == nil || seen[s] {
			return ref
		}
		seen[s] = true
		switch t.Kind() {
		case reflect.Array, reflect.Slice:
			s.Items = visit(t.Elem(), s.Items, "")
		case reflect.Map:
			s.AdditionalProperties = visit(t.Elem(), s.AdditionalProperties, "")
			for pattern, item := range s.PatternProperties {
				s.PatternProperties[pattern] = visit(t.Elem(), item, "")
			}
		case reflect.Struct:
			if s.Properties == nil {
				return ref
			}
			for _, f := range httproute.JSONFields(t) {
				// JSON v2 embeds a fallback map's entries in its parent object.
				// JSON v2 将兜底 map 的键值直接嵌入父对象。
				if f.Name == "" && f.Tag.Get("json") == ",embed" {
					field, ok := s.Properties.Delete(f.GoName)
					if !ok {
						continue
					}
					s.Required = slices.DeleteFunc(s.Required, func(name string) bool { return name == f.GoName })
					field = resolve(visit(indirectType(f.Type), field, ""))
					if field != nil && (s.AdditionalProperties == nil || s.AdditionalProperties == jsonschema.FalseSchema) {
						s.AdditionalProperties = field.AdditionalProperties
					}
					continue
				}
				if field, ok := s.Properties.Get(f.Name); ok {
					s.Properties.Set(f.Name, visit(propertyType(f), field, f.Tag))
				}
			}
		}
		return ref
	}
	visit(t, root, "")
}

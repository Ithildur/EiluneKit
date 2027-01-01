package openapi

import (
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
	"github.com/invopop/jsonschema"
)

type schemaAlias interface{ JSONSchemaAlias() any }
type propertyAlias interface{ JSONSchemaProperty(string) any }
type schemaProvider interface{ JSONSchema() *jsonschema.Schema }
type schemaExtender interface{ JSONSchemaExtend(*jsonschema.Schema) }

// Raw JSON can contain any JSON value, including nested containers.
// 原始 JSON 可以包含任意 JSON 值，包括嵌套容器。
func untypedJSON(t reflect.Type) bool {
	return t.Kind() == reflect.Interface || t == reflect.TypeFor[jsontext.Value]()
}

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

// JSON v2 never omits a plain number or boolean with omitempty alone.
// JSON v2 仅使用 omitempty 时不会省略普通数值或布尔值。
func alwaysEncoded(f jsonmodel.Field) bool {
	empty, zero := jsonmodel.Omission(f.Tag)
	if !empty || zero {
		return false
	}
	k := f.Type.Kind()
	if k != reflect.Bool && (k < reflect.Int || k > reflect.Float64) {
		return false
	}
	return !jsonmodel.HasEncoder(f.Type)
}

type valueShape struct {
	wire                  reflect.Type
	nullable, excludeNull bool
}

func (p schemaPolicy) shape(t reflect.Type, tag reflect.StructTag) valueShape {
	empty, zero := jsonmodel.Omission(tag)
	if !p.input && zero && t.Kind() == reflect.Pointer {
		// Only the outer pointer is tested for zero.
		// 只有最外层指针参与零值检查。
		t = t.Elem()
	}
	wire, pointer := wireType(t)
	omitNull := !p.input && empty
	return valueShape{wire: wire, nullable: pointer && !omitNull && !p.rejectNull, excludeNull: omitNull && untypedJSON(wire)}
}

func (p schemaPolicy) limitCollection(s *jsonschema.Schema) {
	if p.maxCollection == 0 {
		return
	}
	maximum := uint64(p.maxCollection)
	if s.Type == "array" && (s.MaxItems == nil || maximum < *s.MaxItems) {
		s.MaxItems = &maximum
	}
	if s.Type == "object" && (s.MaxProperties == nil || maximum < *s.MaxProperties) {
		s.MaxProperties = &maximum
	}
}

// Untyped values and unknown members can contain further objects and arrays.
// 无类型值和未知成员内部也可以包含对象和数组。
func (p schemaPolicy) anyValue(defs jsonschema.Definitions) *jsonschema.Schema {
	if !p.rejectNull && p.maxCollection == 0 {
		return nil
	}
	name := "JSONValue"
	if p.rejectNull {
		name += ".NonNull"
	}
	if p.maxCollection > 0 {
		name += fmt.Sprintf(".Max%d", p.maxCollection)
	}
	if defs[name] != nil {
		panic(fmt.Errorf("schema component %q conflicts with the JSON value schema", name))
	}
	ref := &jsonschema.Schema{Ref: "#/$defs/" + name}
	types := []string{"object", "array", "string", "number", "boolean"}
	if !p.rejectNull {
		types = append(types, "null")
	}
	s := &jsonschema.Schema{Items: ref, AdditionalProperties: ref, Extras: map[string]any{"type": types}}
	if p.maxCollection > 0 {
		s.MaxItems = new(uint64(p.maxCollection))
		s.MaxProperties = s.MaxItems
	}
	defs[name] = s
	return ref
}

// Apply JSON v2 field semantics without making shared definitions nullable.
// 按 JSON v2 处理字段语义，指针允许 null 的约束只作用于引用处。
func (b *builder) applyJSONFields(t reflect.Type, root *jsonschema.Schema, p schemaKey) {
	var dynamic *jsonschema.Schema
	anyValue := func() *jsonschema.Schema {
		if dynamic == nil {
			dynamic = p.anyValue(root.Definitions)
		}
		return dynamic
	}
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
		shape := p.shape(t, tag)
		s := ref
		if value := normalizeNullable(ref, tag); value != nil {
			if p.rejectNull {
				panic(fmt.Errorf("jsonschema nullable conflicts with RejectNull for field %q", tag.Get("json")))
			}
			if p.validateFields && !jsonmodel.AllowsNull(t) {
				panic(fmt.Errorf("jsonschema nullable conflicts with ValidateFields for field %q", tag.Get("json")))
			}
			s = value
		} else if shape.nullable {
			ref = &jsonschema.Schema{AnyOf: []*jsonschema.Schema{ref, {Type: "null"}}}
		}
		t = shape.wire
		if t.Implements(reflect.TypeFor[schemaProvider]()) {
			return ref
		}
		s = resolve(s)
		if s == nil || seen[s] {
			return ref
		}
		seen[s] = true
		p.limitCollection(s)
		if untypedJSON(t) {
			if value := anyValue(); value != nil {
				s.AllOf = append(s.AllOf, value)
			} else if shape.excludeNull && s == ref {
				s.AllOf = append(s.AllOf, &jsonschema.Schema{Not: &jsonschema.Schema{Type: "null"}})
			}
			return ref
		}
		switch t.Kind() {
		case reflect.Array, reflect.Slice:
			s.Items = visit(t.Elem(), s.Items, "")
		case reflect.Map:
			// invopop/jsonschema#203: the default signed-key pattern excludes negative keys.
			// invopop/jsonschema#203：有符号整数键的默认正则遗漏了负数。
			if item := s.PatternProperties[`^[0-9]+$`]; item != nil && len(s.PatternProperties) == 1 &&
				s.AdditionalProperties == jsonschema.FalseSchema && reflect.Zero(t.Key()).CanInt() {
				s.PatternProperties = map[string]*jsonschema.Schema{`^-?[0-9]+$`: item}
			}
			s.AdditionalProperties = visit(t.Elem(), s.AdditionalProperties, "")
			for pattern, item := range s.PatternProperties {
				s.PatternProperties[pattern] = visit(t.Elem(), item, "")
			}
		case reflect.Struct:
			if s.Properties == nil {
				return ref
			}
			for _, f := range b.models[t].fields {
				if f.Name == "" {
					s.AdditionalProperties = visit(f.Type, s.AdditionalProperties, "")
					continue
				}
				if field, ok := s.Properties.Get(f.Name); ok {
					s.Properties.Set(f.Name, visit(f.Type, field, f.Tag))
					if f.ThroughPointer {
						s.Required = slices.DeleteFunc(s.Required, func(name string) bool { return name == f.Name })
					} else if !p.input && f.alwaysEncoded && !slices.Contains(s.Required, f.Name) {
						s.Required = append(s.Required, f.Name)
					}
				}
			}
		}
		if s.Type == "object" && s.AdditionalProperties == nil {
			s.AdditionalProperties = anyValue()
		}
		return ref
	}
	visit(t, root, "")
}

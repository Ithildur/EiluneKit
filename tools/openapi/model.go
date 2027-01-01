package openapi

import (
	"fmt"
	"maps"
	"reflect"
	"strings"
	"uuid"

	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
	"github.com/invopop/jsonschema"
)

// Select fields once, before assigning names or reflecting the model.
// 在组件命名和反射之前统一选出实际可见的字段。
type schemaModel struct {
	fields        []schemaField
	projectFields bool
}

type schemaField struct {
	jsonmodel.Field
	alwaysEncoded bool
}

func (b *builder) model(t reflect.Type) schemaModel {
	if m, ok := b.models[t]; ok {
		return m
	}
	if !jsonmodel.HasEncoder(t) {
		if err := jsonmodel.CheckFields(t); err != nil {
			panic(err)
		}
	}
	fields, embedded := jsonmodel.Fields(t)
	m := schemaModel{fields: make([]schemaField, 0, len(fields)), projectFields: embedded}
members:
	for _, f := range fields {
		for p := &f; p != nil; p = p.Parent {
			if tag, _, _ := strings.Cut(p.Tag.Get("jsonschema"), ","); tag == "-" {
				continue members
			}
		}
		field := schemaField{Field: f}
		field.Type = propertyType(f)
		field.alwaysEncoded = !f.ThroughPointer && alwaysEncoded(f)
		m.projectFields = m.projectFields || f.Name == "-" || f.HasUnknownOptions
		m.fields = append(m.fields, field)
	}
	b.models[t] = m
	return m
}

func propertyType(f jsonmodel.Field) reflect.Type {
	// A fallback describes each extra value, never a nested map.
	// 无名字段描述每个额外属性的值，JSON 中没有独立的 map 层。
	if f.Name == "" {
		return f.FallbackType()
	}
	if alias, ok := reflect.TypeAssert[propertyAlias](reflect.Zero(f.Owner)); ok {
		if v := alias.JSONSchemaProperty(f.Name); v != nil {
			return reflect.TypeOf(v)
		}
	}
	return f.Type
}

// Reflect inline properties before their containing object's schema hook runs.
// Reserve named definitions first so recursive fields can refer to their ancestors.
// 先生成内联属性，再调用外层对象的 Schema 钩子。预先登记具名定义供递归字段引用。
func (b *builder) reflectModel(r jsonschema.Reflector, wire reflect.Type) *jsonschema.Schema {
	defs := make(jsonschema.Definitions)
	r.Mapper = func(t reflect.Type) *jsonschema.Schema {
		if t == reflect.TypeFor[uuid.UUID]() {
			return &jsonschema.Schema{Type: "string", Format: "uuid"}
		}
		name := r.Namer(t)
		if name != "" {
			if _, found := defs[name]; found {
				return &jsonschema.Schema{Ref: "#/$defs/" + name}
			}
			defs[name] = nil
		}

		var s *jsonschema.Schema
		switch {
		case b.models[t].projectFields:
			s = b.models[t].reflectObject(r, defs)
		case base64Array(t):
			s = &jsonschema.Schema{Type: "string", ContentEncoding: "base64"}
		default:
			if name == "" {
				return nil
			}
			return reflectNamed(r, defs, t, name)
		}
		if ext, ok := reflect.TypeAssert[schemaExtender](reflect.Zero(t)); ok {
			ext.JSONSchemaExtend(s)
		}
		if name == "" {
			return s
		}
		defs[name] = s
		return &jsonschema.Schema{Ref: "#/$defs/" + name}
	}
	schema := r.ReflectFromType(wire)
	maps.Copy(defs, schema.Definitions)
	schema.Definitions = defs
	return schema
}

// The native reflector owns this definition. Its children must use the
// same name registry as fields projected from embedded objects.
// 当前定义由反射库生成。子字段与展开的嵌入字段共用组件名称和定义。
func reflectNamed(r jsonschema.Reflector, defs jsonschema.Definitions, t reflect.Type, name string) *jsonschema.Schema {
	mapChild := r.Mapper
	r.Mapper = func(child reflect.Type) *jsonschema.Schema {
		if child == t {
			return nil
		}
		return mapChild(child)
	}
	s := r.ReflectFromType(t)
	// The reflector may inline a named scalar.
	// 反射库可能直接内联具名标量。
	delete(defs, name)
	maps.Copy(defs, s.Definitions)
	s.Definitions, s.Version = nil, ""
	return s
}

func base64Array(t reflect.Type) bool {
	if t.Kind() != reflect.Array || t.Elem() != reflect.TypeFor[byte]() || t.Implements(reflect.TypeFor[schemaProvider]()) {
		return false
	}
	return !jsonmodel.HasEncoder(t) && !jsonmodel.HasDecoder(t)
}

// Give the reflector only the winning fields. Reflecting the original embeds
// first would let a shadowed field overwrite the property selected by JSON v2.
// 只将最终可见字段交给反射器。直接反射原始嵌入会让被遮蔽字段覆盖 JSON v2 选中的属性。
func (m schemaModel) reflectObject(r jsonschema.Reflector, defs jsonschema.Definitions) *jsonschema.Schema {
	fields := make([]reflect.StructField, 0, len(m.fields))
	var fallback reflect.Type
	for _, f := range m.fields {
		if f.Name == "" {
			fallback = f.Type
			continue
		}
		field := reflect.StructField{Name: f.Name, Type: f.Type, Tag: f.StructTag}
		if f.Name == "-" || f.HasUnknownOptions {
			// Use only JSON v2 options that affect the schema. The reflector
			// otherwise flattens "inline" and skips literal "-" keys.
			// 仅传递影响 Schema 的 JSON v2 选项，避免反射库展开 inline 或跳过字面量 "-"。
			var opts string
			if f.OmitEmpty {
				opts += ",omitempty"
			}
			if f.OmitZero {
				opts += ",omitzero"
			}
			if f.Stringify {
				opts += ",string"
			}
			field.Tag = reflect.StructTag(fmt.Sprintf("json:%q %s", opts, f.StructTag))
		}
		fields = append(fields, field)
	}
	s := reflectFields(r, defs, fields)
	for _, f := range m.fields {
		if docs, ok := reflect.TypeAssert[interface{ GetFieldDocString(string) string }](reflect.Zero(f.Owner)); ok {
			if field, found := s.Properties.Get(f.Name); found {
				field.Description = docs.GetFieldDocString(f.GoName)
			}
		}
	}
	if fallback != nil {
		extra := reflectFields(r, defs, []reflect.StructField{{Name: "Value", Type: fallback}})
		s.AdditionalProperties, _ = extra.Properties.Get("Value")
	}
	return s
}

// An anonymous carrier keeps the fields in one reflection, even when two
// Go fields have the same name but distinct JSON tags.
// 匿名容器让所有属性在一次反射中处理，也能容纳 Go 名称相同、JSON 标签不同的字段。
func reflectFields(r jsonschema.Reflector, defs jsonschema.Definitions, fields []reflect.StructField) *jsonschema.Schema {
	object := reflect.TypeFor[struct{ _ schemaModel }]()
	r.AdditionalFields = func(t reflect.Type) []reflect.StructField {
		if t == object {
			return fields
		}
		return nil
	}
	s := r.ReflectFromType(object)
	maps.Copy(defs, s.Definitions)
	s.Definitions, s.Version = nil, ""
	return s
}

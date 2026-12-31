package jsonmodel

import (
	"encoding/json/jsontext"
	"reflect"
	"strings"
	"sync"
	"unicode"
)

// Input describes a destination and whether decoding can invoke application code.
// Input 描述解码目标以及解码时是否会调用应用代码。
type Input struct {
	Root   *Value
	Custom bool
}

// Value describes one JSON value. Elem covers array items, map values and
// additional members bound to an embedded map.
// Value 描述单个 JSON 值。Elem 用于数组元素、映射值和绑定到嵌入映射的额外成员。
type Value struct {
	Kind     byte
	NonNull  bool
	Elem     *Value
	Required []string
	fields   map[string]member
	folded   map[string]member
}

type member struct {
	value    *Value
	required int
}

var inputs sync.Map // reflect.Type -> *Input

// InputFor returns the immutable input rules for a destination type.
// InputFor 返回目标类型的只读输入规则。
func InputFor(t reflect.Type) *Input {
	if v, ok := inputs.Load(t); ok {
		return v.(*Input)
	}
	m := new(Input)
	m.Root = m.compile(t, make(map[reflect.Type]*Value))
	v, _ := inputs.LoadOrStore(t, m)
	return v.(*Input)
}

// AllowsNull reports whether field validation permits an explicit JSON null.
// AllowsNull 判断字段校验是否允许显式传入 JSON null。
func AllowsNull(t reflect.Type) bool {
	return t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface || t == reflect.TypeFor[jsontext.Value]()
}

func (in *Input) compile(t reflect.Type, seen map[reflect.Type]*Value) *Value {
	if m, ok := seen[t]; ok {
		return m
	}
	m := &Value{NonNull: !AllowsNull(t)}
	seen[t] = m
	for pointers := map[reflect.Type]bool{}; t.Kind() == reflect.Pointer && !pointers[t]; t = t.Elem() {
		pointers[t] = true
	}
	// jsontext.Value only copies bytes and can safely be discarded.
	// jsontext.Value 只复制字节，可安全丢弃。
	if t == reflect.TypeFor[jsontext.Value]() {
		return m
	}
	if HasDecoder(t) {
		in.Custom = true
		return m
	}
	switch t.Kind() {
	case reflect.Array, reflect.Slice:
		m.Kind = '['
		m.Elem = in.compile(t.Elem(), seen)
	case reflect.Map:
		in.compile(t.Key(), seen)
		m.Kind = '{'
		m.Elem = in.compile(t.Elem(), seen)
	case reflect.Struct:
		m.Kind = '{'
		fields, _ := Fields(t)
		m.fields = make(map[string]member, len(fields))
		for _, f := range fields {
			if f.Name == "" {
				m.Elem = in.compile(f.FallbackType(), seen)
				continue
			}
			field := member{value: in.compile(f.Type, seen), required: -1}
			if empty, zero := Omission(f.Tag); !empty && !zero && !f.ThroughPointer {
				field.required = len(m.Required)
				m.Required = append(m.Required, f.Name)
			}
			m.fields[f.Name] = field
			if strings.Contains(f.Tag.Get("json"), ",case:ignore") {
				if m.folded == nil {
					m.folded = make(map[string]member)
				}
				m.folded[foldName(f.Name)] = field
			}
		}
	}
	return m
}

// Lookup returns the member's rules and index in Required, or -1 for optional or unknown names.
// Lookup 返回成员规则和在 Required 中的索引。可选字段和未知字段的索引为 -1。
func (m *Value) Lookup(name []byte) (*Value, int) {
	f, ok := m.fields[string(name)]
	if !ok && m.folded != nil {
		f, ok = m.folded[foldName(string(name))]
	}
	if !ok {
		return m.Elem, -1
	}
	return f.value, f.required
}

// JSON v2 case:ignore matches Unicode simple folds and ignores '-' and '_'.
// JSON v2 的 case:ignore 使用 Unicode 简单大小写折叠并忽略 '-' 和 '_'。
func foldName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' {
			return -1
		}
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}

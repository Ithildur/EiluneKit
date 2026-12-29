package openapi

import (
	"fmt"
	"reflect"
	"strings"
	"unicode"

	"github.com/Ithildur/EiluneKit/internal/httproute"
	"github.com/getkin/kin-openapi/openapi3"
)

type component struct {
	typ   reflect.Type
	loose bool
}

// Assign public names before reflection. The reflector also resolves nested
// types by name, and schema hooks can reference these names directly.
// 反射前分配公开名称。反射器按名称解析嵌套类型，自定义 Schema 也能直接引用这些名称。
type schemaNames map[component]string

func (b *builder) prepareSchemas() error {
	reserved := make(map[string]reflect.Type)
	var refs []schemaKey
	for i, route := range b.routes {
		refs = b.appendRouteSchemas(refs[:0], i)
		for _, ref := range refs {
			if err := b.names.collect(ref, reserved); err != nil {
				return routeError(i, route, err)
			}
		}
	}
	return b.names.resolve(reserved)
}

func (n schemaNames) collect(ref schemaKey, reserved map[string]reflect.Type) (err error) {
	if ref.Type == nil {
		return fmt.Errorf("schema type is required")
	}
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("reflect type %s: %v", ref.Type, v)
		}
	}()
	key := n.visit(ref.Type, ref.loose)
	if ref.Name == "" {
		return nil
	}
	if strings.TrimSpace(ref.Name) != ref.Name {
		return fmt.Errorf("schema name %q contains surrounding whitespace", ref.Name)
	}
	if err := openapi3.ValidateIdentifier(ref.Name); err != nil {
		return fmt.Errorf("invalid schema name %q: %w", ref.Name, err)
	}
	if existing := reserved[ref.Name]; existing != nil && existing != key.typ {
		return fmt.Errorf("schema component %q refers to both %s and %s", ref.Name, existing, key.typ)
	}
	reserved[ref.Name] = key.typ
	key.typ = indirectType(ref.Type)
	if existing := n[key]; existing != "" && existing != ref.Name {
		return fmt.Errorf("type %s uses both schema names %q and %q", key.typ, existing, ref.Name)
	}
	n[key] = ref.Name
	return nil
}

func (n schemaNames) name(t reflect.Type, loose bool) string {
	t, _ = wireType(t)
	if loose {
		if name := n[component{t, true}]; name != "" {
			return name
		}
	}
	return n[component{typ: t}]
}

func hasDecoder(t reflect.Type) bool {
	return httproute.HasJSONDecoder(reflect.Zero(reflect.PointerTo(indirectType(t))).Interface())
}

// Only objects and collections containing them need distinct request schemas.
// 只有对象和包含对象的集合才需要区分请求 Schema。
func (n schemaNames) visit(t reflect.Type, loose bool) component {
	loose = loose && !hasDecoder(t)
	t, _ = wireType(t)
	custom := t.Implements(reflect.TypeFor[schemaProvider]())
	key := component{typ: t, loose: loose && !custom}
	if _, ok := n[key]; ok {
		return key
	}
	if custom {
		n[key] = ""
		return key
	}
	switch t.Kind() {
	case reflect.Struct:
		n[key] = ""
		for _, f := range httproute.JSONFields(t) {
			if f.Tag.Get("jsonschema") != "-" {
				n.visit(propertyType(f), key.loose)
			}
		}
	case reflect.Array, reflect.Slice, reflect.Map:
		n[key] = ""
		child := n.visit(t.Elem(), key.loose)
		if key.loose && !child.loose {
			delete(n, key)
			key.loose = false
			if _, ok := n[key]; !ok {
				n[key] = ""
			}
		}
	default:
		key.loose = false
	}
	return key
}

func (n schemaNames) resolve(reserved map[string]reflect.Type) error {
	paths := make(map[component]string)
	for key, explicit := range n {
		if explicit != "" || key.typ.Name() == "" {
			continue
		}
		parent, base, _ := strings.CutLast("/"+key.typ.PkgPath(), "/")
		name := key.typ.Name()
		if base != "" {
			name = base + "." + name
		}
		if _, closed := n[component{typ: key.typ}]; key.loose && closed {
			name += ".Input"
		}
		n[key] = sanitizeComponentName(name)
		paths[key] = parent
	}
	// Expand all collisions together so route order cannot choose a winner.
	// 同一轮扩展所有冲突名称，避免路由顺序影响结果。
	for {
		counts := make(map[string]int, len(paths))
		for key := range paths {
			counts[n[key]]++
		}
		changed := false
		var unresolved string
		for key, path := range paths {
			name := n[key]
			if counts[name] == 1 && reserved[name] == nil {
				continue
			}
			if path == "" {
				unresolved = name
				continue
			}
			parent, base, _ := strings.CutLast(path, "/")
			paths[key] = parent
			n[key] = sanitizeComponentName(base) + "." + name
			changed = true
		}
		if !changed {
			if unresolved != "" {
				return fmt.Errorf("cannot disambiguate schema component %q, specify an explicit schema name", unresolved)
			}
			return nil
		}
	}
}

func sanitizeComponentName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, name)
}

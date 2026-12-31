package openapi

import (
	"fmt"
	"reflect"
	"strings"
	"unicode"

	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
	"github.com/getkin/kin-openapi/openapi3"
)

type component struct {
	typ reflect.Type
	schemaPolicy
}

// Assign public names before reflection. The reflector also resolves nested
// types by name, and schema hooks can reference these names directly.
// 反射前分配公开名称。反射器按名称解析嵌套类型，自定义 Schema 也能直接引用这些名称。
type schemaNames map[component]string

func (b *builder) prepareSchemas() error {
	reserved := make(map[string]reflect.Type)
	shared := make(map[component]bool)
	var refs []schemaKey
	for i, route := range b.routes {
		refs = b.appendRouteSchemas(refs[:0], i)
		for _, ref := range refs {
			if err := b.collectSchema(ref, reserved, shared); err != nil {
				return routeError(i, route, err)
			}
		}
	}
	if err := b.names.resolve(reserved); err != nil {
		return err
	}
	for key := range shared {
		b.names[key] = b.names[component{typ: key.typ}]
	}
	return nil
}

func (b *builder) collectSchema(ref schemaKey, reserved map[string]reflect.Type, shared map[component]bool) (err error) {
	if ref.Type == nil {
		return fmt.Errorf("schema type is required")
	}
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("reflect type %s: %v", ref.Type, v)
		}
	}()
	key := b.visitSchema(ref.Type, ref.schemaPolicy, shared)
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
	if existing := b.names[key]; existing != "" && existing != ref.Name {
		return fmt.Errorf("type %s uses both schema names %q and %q", key.typ, existing, ref.Name)
	}
	b.names[key] = ref.Name
	return nil
}

func (n schemaNames) name(t reflect.Type, policy schemaPolicy) string {
	t, _ = wireType(t)
	if t.Implements(reflect.TypeFor[schemaProvider]()) {
		policy = schemaPolicy{}
	}
	return n[component{t, policy}]
}

func hasDecoder(t reflect.Type) bool {
	return jsonmodel.HasDecoder(indirectType(t))
}

// Keep the shared name when no field or nested reference depends on the request policy.
// 字段和嵌套引用均不受请求策略影响时复用组件名。
func (b *builder) visitSchema(t reflect.Type, policy schemaPolicy, shared map[component]bool) component {
	n := b.names
	policy.loose = policy.loose && !hasDecoder(t)
	t, _ = wireType(t)
	custom := t.Implements(reflect.TypeFor[schemaProvider]())
	if custom {
		policy = schemaPolicy{}
	}
	key := component{t, policy}
	if shared[key] {
		return component{typ: t}
	}
	if _, ok := n[key]; ok {
		return key
	}
	if custom {
		n[key] = ""
		return key
	}
	if untypedJSON(t) {
		key.input = policy.rejectNull || policy.maxCollection > 0
		return key
	}
	var affected bool
	switch t.Kind() {
	case reflect.Struct:
		n[key] = ""
		affected = policy.loose || policy.maxCollection > 0
		for _, f := range b.model(t).fields {
			child := b.visitSchema(f.Type, policy, shared)
			if policy.input && !affected {
				affected = child.input || f.alwaysEncoded ||
					policy.shape(f.Type, f.Tag) != (schemaPolicy{}).shape(f.Type, f.Tag)
			}
		}
	case reflect.Array, reflect.Slice, reflect.Map:
		n[key] = ""
		child := b.visitSchema(t.Elem(), policy, shared)
		_, pointer := wireType(t.Elem())
		affected = child.input || policy.maxCollection > 0 || policy.rejectNull && pointer
	default:
		return component{typ: t}
	}
	if policy.input && !affected {
		// Remember the collapsed key so siblings and other routes skip the same subtree.
		// 记录已合并的键，避免兄弟字段和其他路由重复遍历同一子树。
		shared[key] = true
		delete(n, key)
		key = component{typ: t}
		if _, ok := n[key]; !ok {
			n[key] = ""
		}
	}
	return key
}

func (n schemaNames) resolve(reserved map[string]reflect.Type) error {
	paths := make(map[component]string)
	variants := make(map[reflect.Type]int)
	for key := range n {
		variants[key.typ]++
	}
	for key, explicit := range n {
		if explicit != "" || key.typ.Name() == "" {
			continue
		}
		parent, base, _ := strings.CutLast("/"+key.typ.PkgPath(), "/")
		name := key.typ.Name()
		if base != "" {
			name = base + "." + name
		}
		if key.input && variants[key.typ] > 1 {
			name += ".Input"
			if !key.loose {
				name += ".Closed"
			}
			if key.rejectNull {
				name += ".NonNull"
			}
			if key.maxCollection > 0 {
				name += fmt.Sprintf(".Max%d", key.maxCollection)
			}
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

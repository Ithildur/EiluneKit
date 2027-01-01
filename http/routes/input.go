package routes

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"uuid"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/internal/httproute"
	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
)

type binder struct {
	params   []parameterBinding
	hasQuery bool
	body     *bodyBinding
}

type bodyBinding struct {
	// A nil index binds the request itself.
	// 索引为 nil 时直接绑定请求结构体。
	index    []int
	ptrType  reflect.Type
	optional bool
}

type parameterBinding struct {
	Parameter
	index   int
	pointer bool
	bits    int
}

func compileBinder(route *Route, defaults reflect.Value) (*binder, error) {
	t := defaults.Type()
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("request %s must be a struct", t)
	}
	plan := new(binder)
	seen := make(map[[2]string]bool)
	var jsonField string
	for i := range t.NumField() {
		f := t.Field(i)
		source, tag, err := inputTag(f)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		switch source {
		case "":
			continue
		case "json":
			jsonField = f.Name
		case "body":
			if plan.body != nil {
				return nil, fmt.Errorf("%s.%s: duplicate body field", t, f.Name)
			}
			plan.body, err = compileBody(f, tag)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", t, f.Name, err)
			}
		default:
			p, err := compileParameter(f, ParameterLocation(source), tag, defaults)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", t, f.Name, err)
			}
			key := [2]string{source, p.Name}
			if seen[key] {
				return nil, fmt.Errorf("duplicate %s parameter %q", source, p.Name)
			}
			seen[key] = true
			if plan.params == nil {
				plan.params = make([]parameterBinding, 0, t.NumField())
			}
			plan.params = append(plan.params, p)
			plan.hasQuery = plan.hasQuery || p.In == ParameterQuery
			if p.In != ParameterPath || p.Name != "*" {
				route.Parameters = append(route.Parameters, p.Parameter)
			}
		}
	}
	if jsonField != "" {
		if len(plan.params) != 0 || plan.body != nil {
			return nil, fmt.Errorf("%s.%s: move JSON fields into a single body:\"json\" field when binding other inputs", t, jsonField)
		}
		plan.body = &bodyBinding{ptrType: reflect.PointerTo(t)}
	}
	if body := plan.body; body != nil {
		typ := body.ptrType.Elem()
		if err := checkJSONModel(typ, jsonmodel.HasDecoder); err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		JSONBody(SchemaRef{Type: typ}, !body.optional)(route)
	}
	return plan, nil
}

func inputTag(f reflect.StructField) (source, tag string, err error) {
	for _, key := range []string{"path", "query", "header", "body", "json"} {
		value, ok := f.Tag.Lookup(key)
		if !ok || key == "json" && value == "-" {
			continue
		}
		if !f.IsExported() {
			return "", "", errors.New("input fields must be exported")
		}
		if source != "" {
			return "", "", errors.New("multiple input sources")
		}
		source, tag = key, value
	}
	if source == "" && f.Tag.Get("json") != "-" {
		if f.IsExported() {
			return "", "", errors.New("missing path, query, header, body or json tag")
		}
		if f.Anonymous {
			return "", "", errors.New("unexported embedded fields must be excluded with json:\"-\"")
		}
	}
	switch source {
	case "", "body", "json":
		for _, key := range []string{"min", "max", "default"} {
			if _, ok := f.Tag.Lookup(key); ok {
				return "", "", fmt.Errorf("%s requires a path, query or header parameter", key)
			}
		}
	}
	return source, tag, nil
}

func compileBody(f reflect.StructField, tag string) (*bodyBinding, error) {
	if tag != "json" && tag != "json,optional" {
		return nil, fmt.Errorf("invalid body tag %q", tag)
	}
	optional := tag == "json,optional"
	t := f.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
		if t.Kind() == reflect.Pointer {
			return nil, errors.New("body accepts at most one pointer")
		}
	} else if optional {
		return nil, errors.New("optional body requires a pointer")
	}
	return &bodyBinding{ptrType: reflect.PointerTo(t), index: f.Index, optional: optional}, nil
}

// Parameter binding ignores methods on named types, including JSON schema hooks.
// 参数绑定忽略具名类型的方法，包括自定义 JSON schema 方法。
var scalarTypes = map[reflect.Kind]reflect.Type{
	reflect.Bool: reflect.TypeFor[bool](), reflect.String: reflect.TypeFor[string](),
	reflect.Int: reflect.TypeFor[int](), reflect.Uint: reflect.TypeFor[uint](),
	reflect.Int8: reflect.TypeFor[int8](), reflect.Uint8: reflect.TypeFor[uint8](),
	reflect.Int16: reflect.TypeFor[int16](), reflect.Uint16: reflect.TypeFor[uint16](),
	reflect.Int32: reflect.TypeFor[int32](), reflect.Uint32: reflect.TypeFor[uint32](),
	reflect.Int64: reflect.TypeFor[int64](), reflect.Uint64: reflect.TypeFor[uint64](),
	reflect.Float32: reflect.TypeFor[float32](), reflect.Float64: reflect.TypeFor[float64](),
}

func compileParameter(field reflect.StructField, in ParameterLocation, rawTag string, defaults reflect.Value) (parameterBinding, error) {
	name, option, hasOption := strings.Cut(rawTag, ",")
	if name == "" || strings.TrimSpace(name) != name || hasOption && option != "required" {
		return parameterBinding{}, fmt.Errorf("invalid %s tag %q", in, rawTag)
	}
	if in == ParameterHeader {
		if !httproute.ValidHeaderName(name) {
			return parameterBinding{}, fmt.Errorf("invalid header name %q", name)
		}
		name = http.CanonicalHeaderKey(name)
	}
	f := parameterBinding{index: field.Index[0], In: in, Name: name, Required: in == ParameterPath || option == "required"}
	typ := field.Type
	if typ.Kind() == reflect.Pointer && in != ParameterPath {
		f.pointer = true
		typ = typ.Elem()
	}
	t := scalarTypes[typ.Kind()]
	switch {
	case typ == reflect.TypeFor[uuid.UUID]():
		t = typ
	case t == nil:
		return f, fmt.Errorf("unsupported %s type %s", f.In, field.Type)
	case t.Kind() != reflect.String && t.Kind() != reflect.Bool:
		f.bits = t.Bits()
	}
	f.Schema.Type = t
	for _, tag := range []string{"min", "max"} {
		raw, ok := field.Tag.Lookup(tag)
		if !ok {
			continue
		}
		if f.bits == 0 {
			return f, fmt.Errorf("%s requires a numeric parameter", tag)
		}
		v := reflect.New(t).Elem()
		if err := parseScalar(v, raw, f.bits); err != nil {
			return f, fmt.Errorf("invalid %s %q: %w", tag, raw, err)
		}
		if f.bounds == nil {
			f.bounds = &parameterBounds{}
		}
		if tag == "min" {
			f.bounds.min = v
			continue
		}
		if f.bounds.min.IsValid() && lessThan(v, f.bounds.min) {
			return f, errors.New("min exceeds max")
		}
		f.bounds.max = v
	}
	if value, ok := field.Tag.Lookup("default"); ok {
		if f.Required {
			return f, errors.New("required parameter cannot have a default")
		}
		if err := f.bindValue(defaults.Field(f.index), value); err != nil {
			return f, fmt.Errorf("invalid default %q: %w", value, err)
		}
	}
	return f, nil
}

func (b *binder) bind[T any](r *http.Request, req *T, policy jsonPolicy) *BindingError {
	dst := reflect.ValueOf(req).Elem()
	body := b.body
	if err := b.bindParameters(r, dst); err != nil || body == nil {
		return err
	}
	if ok, err := body.prepare(r); err != nil || !ok {
		return err
	}
	if body.index != nil {
		return body.bindField(r, dst.FieldByIndex(body.index), policy)
	}
	var value *T
	if err := policy.decodeBody(r, &value); err != nil {
		return err
	}
	*req = *value
	return nil
}

func (b *binder) bindParameters(r *http.Request, dst reflect.Value) *BindingError {
	var query url.Values
	if b.hasQuery {
		var err error
		query, err = url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return &BindingError{Kind: InvalidQuery, Source: SourceQuery, Err: err}
		}
	}
	for i := range b.params {
		field := &b.params[i]
		if failure := field.read(r, query, dst.Field(field.index)); failure != nil {
			return failure
		}
	}
	return nil
}

func (f *parameterBinding) failure(kind BindingErrorKind, err error) *BindingError {
	return &BindingError{Kind: kind, Source: BindingSource(f.In), Name: f.Name, Err: err}
}

func (f *parameterBinding) read(r *http.Request, query url.Values, dst reflect.Value) *BindingError {
	var values []string
	switch f.In {
	case ParameterPath:
		values = []string{r.PathValue(f.Name)}
	case ParameterQuery:
		values = query[f.Name]
	case ParameterHeader:
		if f.Name != "Host" {
			values = r.Header.Values(f.Name)
		} else if r.Host != "" {
			values = []string{r.Host}
		}
	}
	switch len(values) {
	case 0:
		if f.Required {
			return f.failure(MissingParameter, nil)
		}
		if f.pointer && !dst.IsNil() {
			// The request is a shallow copy of the registered defaults.
			// 请求是注册时默认值的浅拷贝，指针值需要独立存储。
			value := reflect.New(dst.Type().Elem())
			value.Elem().Set(dst.Elem())
			dst.Set(value)
		}
	case 1:
		if err := f.bindValue(dst, values[0]); err != nil {
			return f.failure(InvalidParameter, err)
		}
	default:
		return f.failure(RepeatedParameter, nil)
	}
	return nil
}

func (b *bodyBinding) prepare(r *http.Request) (bool, *BindingError) {
	if !httproute.HasBody(r) {
		if b.optional {
			return false, nil
		}
		return false, &BindingError{Kind: InvalidJSON, Source: SourceBody}
	}
	media := r.Header.Get("Content-Type")
	isJSON := decoder.IsJSON(media)
	if b.optional && r.ContentLength <= 0 && (isJSON || media == "") {
		present, err := probeBody(r)
		if err != nil {
			return false, bodyError(err)
		}
		if !present {
			return false, nil
		}
	}
	if !isJSON {
		return false, &BindingError{Kind: UnsupportedMediaType, Source: SourceBody}
	}
	return true, nil
}

func (b *bodyBinding) bindField(r *http.Request, dst reflect.Value, policy jsonPolicy) *BindingError {
	value := reflect.New(b.ptrType)
	if err := policy.decodeBody(r, value.Interface()); err != nil {
		return err
	}
	body := value.Elem()
	if dst.Kind() != reflect.Pointer {
		body = body.Elem()
	}
	dst.Set(body)
	return nil
}

func bodyError(err error) *BindingError {
	kind := InvalidJSON
	if err == nil {
		err = decoder.ErrNull
	} else if _, ok := errors.AsType[*http.MaxBytesError](err); ok || errors.Is(err, decoder.ErrBodyTooLarge) {
		kind = BodyTooLarge
	}
	return &BindingError{Kind: kind, Source: SourceBody, Err: err}
}

func (f *parameterBinding) bindValue(dst reflect.Value, raw string) error {
	if f.pointer {
		dst.Set(reflect.New(dst.Type().Elem()))
		dst = dst.Elem()
	}
	if err := parseScalar(dst, raw, f.bits); err != nil {
		return err
	}
	if f.bounds != nil && !f.bounds.contains(dst) {
		return strconv.ErrRange
	}
	return nil
}

func (b *parameterBounds) contains(v reflect.Value) bool {
	return (!b.min.IsValid() || !lessThan(v, b.min)) && (!b.max.IsValid() || !lessThan(b.max, v))
}

func lessThan(a, b reflect.Value) bool {
	switch {
	case a.CanInt():
		return a.Int() < b.Int()
	case a.CanUint():
		return a.Uint() < b.Uint()
	default:
		return a.Float() < b.Float()
	}
}

func parseScalar(dst reflect.Value, raw string, bits int) error {
	switch dst.Kind() {
	case reflect.String:
		dst.SetString(raw)
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		dst.SetBool(b)
		return err
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, bits)
		dst.SetInt(n)
		return err
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, bits)
		dst.SetUint(n)
		return err
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(raw, bits)
		if err != nil {
			return err
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return strconv.ErrRange
		}
		dst.SetFloat(n)
		return nil
	case reflect.Array:
		// UUID is the only supported array. Copy directly to avoid boxing it.
		// 只支持 UUID 数组，直接复制字节以避免装箱。
		id, err := uuid.Parse(raw)
		copy(dst.Bytes(), id[:])
		return err
	default:
		panic("routes: unsupported parameter type")
	}
}

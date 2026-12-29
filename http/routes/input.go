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
)

type binder struct {
	params      []parameterBinding
	paths       []string
	hasQuery    bool
	bodyPtrType reflect.Type
	bodyFields  []int
}

type parameterBinding struct {
	index    int
	source   BindingSource
	name     string
	required bool
	pointer  bool
	bits     int
	bounds   *parameterBounds
}

func compileBinder(route *Route, defaults reflect.Value) (binder, error) {
	t := defaults.Type()
	var plan binder
	if t.Kind() != reflect.Struct {
		return plan, fmt.Errorf("request %s must be a struct", t)
	}
	seen := make(map[string]bool)
	var body []reflect.StructField
	for i := range t.NumField() {
		f := t.Field(i)
		jsonTag, hasJSON := f.Tag.Lookup("json")
		inBody := hasJSON && jsonTag != "-"
		param, err := parameterTag(f, inBody)
		if err != nil {
			return plan, fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		if !f.IsExported() {
			if param.In != "" || inBody {
				return plan, fmt.Errorf("%s.%s: input fields must be exported", t, f.Name)
			}
			if f.Anonymous && jsonTag != "-" {
				return plan, fmt.Errorf("%s.%s: unexported embedded fields must be excluded with json:\"-\"", t, f.Name)
			}
			continue
		}
		if param.In == "" {
			if !hasJSON {
				return plan, fmt.Errorf("%s.%s requires a path, query, header or json tag", t, f.Name)
			}
			if inBody {
				body = append(body, f)
			}
			continue
		}
		key := string(param.In) + ":" + param.Name
		if seen[key] {
			return plan, fmt.Errorf("duplicate %s parameter %q", param.In, param.Name)
		}
		seen[key] = true
		field, err := compileParameter(f, &param)
		if err != nil {
			return plan, fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		if value, ok := f.Tag.Lookup("default"); ok {
			if param.Required {
				return plan, fmt.Errorf("%s.%s: required parameter cannot have a default", t, f.Name)
			}
			if err := field.bindValue(defaults.Field(i), value); err != nil {
				return plan, fmt.Errorf("%s.%s: invalid default %q: %w", t, f.Name, value, err)
			}
		}
		plan.params = append(plan.params, field)
		switch param.In {
		case ParameterPath:
			plan.paths = append(plan.paths, param.Name)
			if param.Name == "*" {
				continue
			}
		case ParameterQuery:
			plan.hasQuery = true
		}
		route.Parameters = append(route.Parameters, param)
	}
	if len(body) > 0 {
		bodyType, err := plan.compileBody(defaults, body)
		if err != nil {
			return plan, fmt.Errorf("%s: %w", t, err)
		}
		plan.bodyPtrType = reflect.PointerTo(bodyType)
		JSONBody(SchemaRef{Type: bodyType}, true)(route)
	}
	return plan, nil
}

func parameterTag(f reflect.StructField, inBody bool) (Parameter, error) {
	var param Parameter
	for _, source := range []ParameterLocation{ParameterPath, ParameterQuery, ParameterHeader} {
		tag, ok := f.Tag.Lookup(string(source))
		if !ok {
			continue
		}
		if inBody || param.In != "" {
			return param, errors.New("multiple input sources")
		}
		name, option, hasOption := strings.Cut(tag, ",")
		if name == "" || strings.TrimSpace(name) != name || hasOption && option != "required" {
			return param, fmt.Errorf("invalid %s tag %q", source, tag)
		}
		if source == ParameterHeader {
			if !httproute.ValidHeaderName(name) {
				return param, fmt.Errorf("invalid header name %q", name)
			}
			name = http.CanonicalHeaderKey(name)
			switch name {
			case "Accept", "Authorization", "Content-Type":
				return param, fmt.Errorf("read the OpenAPI reserved header %s from routes.HTTP(ctx).Request.Header", name)
			}
		}
		param = Parameter{Name: name, In: source, Required: source == ParameterPath || option == "required"}
	}
	if param.In == "" {
		for _, tag := range []string{"min", "max", "default"} {
			if _, ok := f.Tag.Lookup(tag); ok {
				return param, fmt.Errorf("%s requires a path, query or header parameter", tag)
			}
		}
	}
	return param, nil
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

func compileParameter(field reflect.StructField, param *Parameter) (parameterBinding, error) {
	f := parameterBinding{index: field.Index[0], source: BindingSource(param.In), name: param.Name, required: param.Required}
	typ := field.Type
	if typ.Kind() == reflect.Pointer && param.In != ParameterPath {
		f.pointer = true
		typ = typ.Elem()
	}
	t := scalarTypes[typ.Kind()]
	switch {
	case typ == reflect.TypeFor[uuid.UUID]():
		t = typ
	case t == nil:
		return f, fmt.Errorf("unsupported %s type %s", f.source, field.Type)
	case t.Kind() != reflect.String && t.Kind() != reflect.Bool:
		f.bits = t.Bits()
	}
	param.Schema.Type = t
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
	param.bounds = f.bounds
	return f, nil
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
	for _, field := range b.params {
		if failure := field.read(r, query, dst.Field(field.index)); failure != nil {
			return failure
		}
	}
	return nil
}

func (f *parameterBinding) failure(kind BindingErrorKind, err error) *BindingError {
	return &BindingError{Kind: kind, Source: f.source, Name: f.name, Err: err}
}

func (f *parameterBinding) read(r *http.Request, query url.Values, dst reflect.Value) *BindingError {
	var values []string
	switch f.source {
	case SourcePath:
		values = []string{r.PathValue(f.name)}
	case SourceQuery:
		values = query[f.name]
	case SourceHeader:
		if f.name != "Host" {
			values = r.Header.Values(f.name)
		} else if r.Host != "" {
			values = []string{r.Host}
		}
	}
	switch len(values) {
	case 0:
		if f.required {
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

func (b *binder) bind[T any](r *http.Request, req T, cfg typedOptions) (T, *BindingError) {
	if len(b.params) != 0 {
		if failure := b.bindParameters(r, reflect.ValueOf(&req).Elem()); failure != nil {
			return req, failure
		}
	}
	if b.bodyPtrType == nil {
		return req, nil
	}
	if !httproute.HasBody(r) {
		return req, &BindingError{Kind: InvalidJSON, Source: SourceBody}
	}
	if !decoder.IsJSON(r.Header.Get("Content-Type")) {
		return req, &BindingError{Kind: UnsupportedMediaType, Source: SourceBody}
	}
	// Decode through a pointer so JSON null cannot become a zero-valued request.
	// 通过指针解码，避免把 JSON null 当成零值请求。
	opts := decoder.JSONOptions{DisallowUnknownFields: cfg.rejectUnknown()}
	if b.bodyFields == nil {
		var body *T
		if err := decoder.DecodeJSONBodyWithOptions(r, &body, opts); err != nil || body == nil {
			return req, bodyError(err)
		}
		return *body, nil
	}
	value := reflect.New(b.bodyPtrType)
	if err := decoder.DecodeJSONBodyWithOptions(r, value.Interface(), opts); err != nil || value.Elem().IsNil() {
		return req, bodyError(err)
	}
	body := value.Elem().Elem()
	dst := reflect.ValueOf(&req).Elem()
	for i, index := range b.bodyFields {
		dst.Field(index).Set(body.Field(i))
	}
	return req, nil
}

func bodyError(err error) *BindingError {
	kind := InvalidJSON
	if errors.Is(err, decoder.ErrBodyTooLarge) {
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

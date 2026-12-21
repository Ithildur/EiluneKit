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

type inputPlan struct {
	fields     []inputField
	paths      []string
	query      bool
	bodyPtr    reflect.Type
	bodyFields []int
}

type inputField struct {
	index    int
	source   ParameterLocation
	name     string
	required bool
	bits     int
}

func compileInput(route *Route, defaults reflect.Value) (inputPlan, error) {
	t := defaults.Type()
	var plan inputPlan
	if t.Kind() != reflect.Struct {
		return plan, fmt.Errorf("request %s must be a struct", t)
	}
	seen := make(map[string]bool)
	var body []reflect.StructField
	for i := range t.NumField() {
		f := t.Field(i)
		jsonTag, hasJSON := f.Tag.Lookup("json")
		inBody := hasJSON && jsonTag != "-"
		param, err := inputParameter(f, inBody)
		if err != nil {
			return plan, fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		value, hasDefault := f.Tag.Lookup("default")
		if !f.IsExported() {
			if param.In != "" || hasDefault || inBody {
				return plan, fmt.Errorf("%s.%s: input fields must be exported", t, f.Name)
			}
			if f.Anonymous && jsonTag != "-" {
				return plan, fmt.Errorf("%s.%s: unexported embedded fields must be excluded with json:\"-\"", t, f.Name)
			}
			continue
		}
		if param.In == "" {
			if hasDefault {
				return plan, fmt.Errorf("%s.%s: default requires an optional query or header parameter", t, f.Name)
			}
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
		field := inputField{index: i, source: param.In, name: param.Name, required: param.Required}
		switch f.Type.Kind() {
		case reflect.String, reflect.Bool:
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
			field.bits = f.Type.Bits()
		default:
			if f.Type != reflect.TypeFor[uuid.UUID]() {
				return plan, fmt.Errorf("%s.%s: unsupported %s type %s", t, f.Name, param.In, f.Type)
			}
		}
		if hasDefault {
			if param.Required {
				return plan, fmt.Errorf("%s.%s: required parameter cannot have a default", t, f.Name)
			}
			if err := field.parse(defaults.Field(i), value); err != nil {
				return plan, fmt.Errorf("%s.%s: invalid default %q: %w", t, f.Name, value, err)
			}
		}
		plan.fields = append(plan.fields, field)
		switch param.In {
		case ParameterPath:
			plan.paths = append(plan.paths, param.Name)
			if param.Name == "*" {
				continue
			}
		case ParameterQuery:
			plan.query = true
		}
		route.Parameters = append(route.Parameters, param)
	}
	if len(body) > 0 {
		bodyType, err := plan.compileBody(defaults, body)
		if err != nil {
			return plan, fmt.Errorf("%s: %w", t, err)
		}
		plan.bodyPtr = reflect.PointerTo(bodyType)
		JSONBody(SchemaRef{Type: bodyType}, true)(route)
	}
	return plan, nil
}

func inputParameter(f reflect.StructField, inBody bool) (Parameter, error) {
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
		param = Parameter{Name: name, In: source, Required: source == ParameterPath || option == "required", Schema: SchemaRef{Type: f.Type}}
	}
	return param, nil
}

func (p *inputPlan) readParams(r *http.Request, dst reflect.Value) *BindingFailure {
	var query url.Values
	if p.query {
		var err error
		query, err = url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return &BindingFailure{Kind: InvalidQuery, Source: ParameterQuery, Err: err}
		}
	}
	for _, field := range p.fields {
		if failure := field.read(r, query, dst.Field(field.index)); failure != nil {
			return failure
		}
	}
	return nil
}

func (f *inputField) failure(kind BindingFailureKind, err error) *BindingFailure {
	return &BindingFailure{Kind: kind, Source: f.source, Name: f.name, Err: err}
}

func (f *inputField) read(r *http.Request, query url.Values, dst reflect.Value) *BindingFailure {
	var values []string
	switch f.source {
	case ParameterPath:
		values = []string{r.PathValue(f.name)}
	case ParameterQuery:
		values = query[f.name]
	case ParameterHeader:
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
	case 1:
		if err := f.parse(dst, values[0]); err != nil {
			return f.failure(InvalidParameter, err)
		}
	default:
		return f.failure(RepeatedParameter, nil)
	}
	return nil
}

func (p *inputPlan) bind[T any](r *http.Request, req T) (T, *BindingFailure) {
	if len(p.fields) != 0 {
		if failure := p.readParams(r, reflect.ValueOf(&req).Elem()); failure != nil {
			return req, failure
		}
	}
	if p.bodyPtr == nil {
		return req, nil
	}
	if !httproute.HasBody(r) {
		return req, &BindingFailure{Kind: InvalidJSON, Source: BindingJSON}
	}
	if !decoder.IsJSON(r.Header.Get("Content-Type")) {
		return req, &BindingFailure{Kind: UnsupportedMediaType, Source: BindingJSON}
	}
	// Decode through a pointer so JSON null cannot become a zero-valued request.
	// 通过指针解码，避免把 JSON null 当成零值请求。
	if p.bodyFields == nil {
		var body *T
		if err := decoder.DecodeJSONBody(r, &body); err != nil || body == nil {
			return req, bodyFailure(err)
		}
		return *body, nil
	}
	value := reflect.New(p.bodyPtr)
	if err := decoder.DecodeJSONBody(r, value.Interface()); err != nil || value.Elem().IsNil() {
		return req, bodyFailure(err)
	}
	body := value.Elem().Elem()
	dst := reflect.ValueOf(&req).Elem()
	for i, index := range p.bodyFields {
		dst.Field(index).Set(body.Field(i))
	}
	return req, nil
}

func bodyFailure(err error) *BindingFailure {
	kind := InvalidJSON
	if errors.Is(err, decoder.ErrBodyTooLarge) {
		kind = BodyTooLarge
	}
	return &BindingFailure{Kind: kind, Source: BindingJSON, Err: err}
}

func (f *inputField) parse(dst reflect.Value, raw string) error {
	switch dst.Kind() {
	case reflect.String:
		dst.SetString(raw)
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		dst.SetBool(b)
		return err
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, f.bits)
		dst.SetInt(n)
		return err
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, f.bits)
		dst.SetUint(n)
		return err
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(raw, f.bits)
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

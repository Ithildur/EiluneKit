package openapi

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"uuid"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/httproute"
	"github.com/Ithildur/EiluneKit/internal/routepath"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/invopop/jsonschema"
)

const version = "3.1.1"

var responseStatusPattern = regexp.MustCompile(`^(?:[1-5][0-9]{2}|[1-5]XX|default)$`)

// Options configures OpenAPI document generation.
// Title and Version are required.
// Options 配置 OpenAPI 文档生成。
// Title 和 Version 必填。
type Options struct {
	Title       string
	Version     string
	Description string
}

// Generate returns validated OpenAPI 3.1 JSON for routeList.
// Route paths must include their final prefixes and start with a single slash.
// Generate 返回 routeList 对应且已通过校验的 OpenAPI 3.1 JSON。
// 路由 path 必须包含最终前缀并以单个斜线开头。
func Generate(routeList []routes.Route, opts Options) ([]byte, error) {
	opts.Title = strings.TrimSpace(opts.Title)
	if opts.Title == "" {
		return nil, fmt.Errorf("openapi: title is required")
	}
	opts.Version = strings.TrimSpace(opts.Version)
	if opts.Version == "" {
		return nil, fmt.Errorf("openapi: version is required")
	}
	opts.Description = strings.TrimSpace(opts.Description)

	resolved := slices.Clone(routeList)
	for i, route := range resolved {
		responses, err := route.ResolvedResponses()
		if err != nil {
			return nil, routeError(i, route, err)
		}
		resolved[i].Responses = responses
	}
	b := newBuilder(resolved)
	if err := b.prepareSchemas(); err != nil {
		return nil, err
	}
	doc, err := b.build(opts)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(doc, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, fmt.Errorf("openapi: encode document: %w", err)
	}

	loader := openapi3.NewLoader()
	loaded, err := loader.LoadFromData(payload)
	if err != nil {
		return nil, fmt.Errorf("openapi: load generated document: %w", err)
	}
	if err := loaded.Validate(context.Background(), openapi3.EnableMultiError()); err != nil {
		return nil, fmt.Errorf("openapi: validate generated document: %w", err)
	}
	return payload, nil
}

type builder struct {
	routes          []routes.Route
	doc             *openapi3.T
	schemas         map[string]any
	schemaCache     map[schemaKey]*openapi3.SchemaRef
	names           schemaNames
	looseMedia      [][]string
	securitySchemes map[string]routes.SecurityScheme
	operationIDs    map[string]struct{}
}

func newBuilder(routeList []routes.Route) *builder {
	return &builder{
		routes:          routeList,
		names:           make(schemaNames),
		looseMedia:      make([][]string, len(routeList)),
		schemas:         make(map[string]any),
		schemaCache:     make(map[schemaKey]*openapi3.SchemaRef),
		securitySchemes: make(map[string]routes.SecurityScheme),
		operationIDs:    make(map[string]struct{}, len(routeList)),
	}
}

func (b *builder) build(opts Options) (*openapi3.T, error) {
	b.doc = &openapi3.T{
		OpenAPI: version,
		Info: &openapi3.Info{
			Title:       opts.Title,
			Version:     opts.Version,
			Description: opts.Description,
		},
		Paths: openapi3.NewPathsWithCapacity(len(b.routes)),
		Components: &openapi3.Components{
			SecuritySchemes: make(openapi3.SecuritySchemes),
		},
		JSONSchemaDialect: jsonschema.Version,
	}

	for i, route := range b.routes {
		if err := b.addRoute(i, route); err != nil {
			return nil, err
		}
	}
	// Emit the original numbers. The loader's float64 fields are only used for validation.
	// 保留原始数字，加载器的 float64 字段仅用于校验。
	if len(b.schemas) != 0 {
		b.doc.Components.Extensions = map[string]any{"schemas": b.schemas}
	} else if len(b.doc.Components.SecuritySchemes) == 0 {
		b.doc.Components = nil
	}
	return b.doc, nil
}

func (b *builder) addRoute(index int, route routes.Route) error {
	method, err := normalizeMethod(route.Method)
	if err != nil {
		return routeError(index, route, err)
	}
	path, pathParams, err := normalizePath(route.Path)
	if err != nil {
		return routeError(index, route, err)
	}
	operationID := strings.TrimSpace(route.OperationID)
	if operationID == "" {
		return routeError(index, route, fmt.Errorf("operation ID is required"))
	}
	if operationID != route.OperationID {
		return routeError(index, route, fmt.Errorf("operation ID must not contain surrounding whitespace"))
	}
	if _, exists := b.operationIDs[operationID]; exists {
		return routeError(index, route, fmt.Errorf("duplicate operation ID %q", operationID))
	}
	b.operationIDs[operationID] = struct{}{}

	pathItem := b.doc.Paths.Value(path)
	if pathItem != nil && pathItem.GetOperation(method) != nil {
		return routeError(index, route, fmt.Errorf("duplicate operation after path normalization: %s %s", method, path))
	}

	security, err := b.buildSecurity(index, route)
	if err != nil {
		return err
	}

	params, err := b.buildParameters(index, route, pathParams)
	if err != nil {
		return err
	}
	body, err := b.buildRequestBody(index, route)
	if err != nil {
		return err
	}
	responses, err := b.buildResponses(index, route)
	if err != nil {
		return err
	}

	operation := &openapi3.Operation{
		Tags:        slices.Clone(route.Tags),
		Summary:     route.Summary,
		OperationID: operationID,
		Parameters:  params,
		RequestBody: body,
		Responses:   responses,
	}
	if route.Security != nil {
		operation.Security = &security
	}

	b.doc.AddOperation(path, method, operation)
	return nil
}

func (b *builder) buildParameters(index int, route routes.Route, pathNames map[string]struct{}) (openapi3.Parameters, error) {
	params := make(openapi3.Parameters, 0, len(route.Parameters))
	seen := make(map[string]struct{}, len(route.Parameters))

	for _, param := range route.Parameters {
		name := strings.TrimSpace(param.Name)
		if name == "" {
			return nil, routeError(index, route, fmt.Errorf("parameter name is required"))
		}
		if name != param.Name {
			return nil, routeError(index, route, fmt.Errorf("parameter %q contains surrounding whitespace", param.Name))
		}
		in := string(param.In)
		keyName := name
		switch param.In {
		case routes.ParameterPath, routes.ParameterQuery, routes.ParameterCookie:
		case routes.ParameterHeader:
			if !httproute.ValidHeaderName(name) {
				return nil, routeError(index, route, fmt.Errorf("invalid header name %q", name))
			}
			keyName = strings.ToLower(name)
			switch keyName {
			case "accept", "content-type", "authorization":
				return nil, routeError(index, route, fmt.Errorf("header parameter %q must use response content, request body content, or a security scheme", name))
			}
		default:
			return nil, routeError(index, route, fmt.Errorf("parameter %q has unsupported location %q", name, param.In))
		}
		key := in + ":" + keyName
		if _, exists := seen[key]; exists {
			return nil, routeError(index, route, fmt.Errorf("duplicate parameter %s", key))
		}
		seen[key] = struct{}{}
		if param.In == routes.ParameterPath {
			if !param.Required {
				return nil, routeError(index, route, fmt.Errorf("path parameter %q must be required", name))
			}
			if _, exists := pathNames[name]; !exists {
				return nil, routeError(index, route, fmt.Errorf("path parameter %q is not present in the path", name))
			}
			delete(pathNames, name)
		}

		schema, err := b.parameterSchema(param)
		if err != nil {
			return nil, routeError(index, route, fmt.Errorf("parameter %q schema: %w", name, err))
		}
		params = append(params, &openapi3.ParameterRef{Value: &openapi3.Parameter{
			Name:        name,
			In:          in,
			Description: param.Description,
			Required:    param.Required,
			Schema:      schema,
		}})
	}

	for name := range pathNames {
		return nil, routeError(index, route, fmt.Errorf("path parameter %q has no parameter metadata", name))
	}
	return params, nil
}

func (b *builder) parameterSchema(param routes.Parameter) (*openapi3.SchemaRef, error) {
	schema, err := b.schema(schemaKey{SchemaRef: param.Schema})
	min, max := param.Bounds()
	if err != nil || min == nil && max == nil {
		return schema, err
	}
	// Apply bounds to this parameter only. Schema.Min and Max round large integers to float64.
	// 边界只作用于当前参数。Schema.Min 和 Max 会把大整数舍入到 float64。
	s := &openapi3.Schema{Extensions: make(map[string]any)}
	if schema.Ref == "" {
		maps.Copy(s.Extensions, schema.Value.Extensions)
	} else {
		s.AllOf = openapi3.SchemaRefs{schema}
	}
	if min != nil {
		s.Extensions["minimum"] = min
	}
	if max != nil {
		s.Extensions["maximum"] = max
	}
	return &openapi3.SchemaRef{Value: s}, nil
}

func (b *builder) buildRequestBody(index int, route routes.Route) (*openapi3.RequestBodyRef, error) {
	if route.RequestBody == nil {
		return nil, nil
	}
	if len(route.RequestBody.Content) == 0 {
		return nil, routeError(index, route, fmt.Errorf("request body content is required"))
	}
	content, err := b.buildContent(route.RequestBody.Content, b.looseMedia[index])
	if err != nil {
		return nil, routeError(index, route, fmt.Errorf("request body: %w", err))
	}
	return &openapi3.RequestBodyRef{Value: &openapi3.RequestBody{
		Description: route.RequestBody.Description,
		Required:    route.RequestBody.Required,
		Content:     content,
	}}, nil
}

func (b *builder) buildResponses(index int, route routes.Route) (*openapi3.Responses, error) {
	if len(route.Responses) == 0 {
		return nil, routeError(index, route, fmt.Errorf("at least one response is required"))
	}
	responses := openapi3.NewResponsesWithCapacity(len(route.Responses))
	for _, status := range slices.Sorted(maps.Keys(route.Responses)) {
		if !responseStatusPattern.MatchString(status) {
			return nil, routeError(index, route, fmt.Errorf("invalid response status %q", status))
		}
		response := route.Responses[status]
		if len(response.Content) != 0 && httproute.ResponseKeyForbidsBody(status) {
			return nil, routeError(index, route, fmt.Errorf("status %s cannot have a response body", status))
		}
		if strings.TrimSpace(response.Description) == "" {
			return nil, routeError(index, route, fmt.Errorf("response %s description is required", status))
		}
		content, err := b.buildContent(response.Content, nil)
		if err != nil {
			return nil, routeError(index, route, fmt.Errorf("response %s: %w", status, err))
		}
		headers, err := b.buildHeaders(response.Headers)
		if err != nil {
			return nil, routeError(index, route, fmt.Errorf("response %s: %w", status, err))
		}
		responses.Set(status, &openapi3.ResponseRef{Value: &openapi3.Response{
			Description: &response.Description,
			Content:     content,
			Headers:     headers,
		}})
	}
	return responses, nil
}

func (b *builder) buildHeaders(headers map[string]routes.Header) (openapi3.Headers, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	out := make(openapi3.Headers, len(headers))
	seen := make(map[string]bool, len(headers))
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		if !httproute.ValidHeaderName(name) {
			return nil, fmt.Errorf("invalid response header name %q", name)
		}
		key := strings.ToLower(name)
		if key == "content-type" {
			return nil, fmt.Errorf("response header %q must use response content", name)
		}
		if seen[key] {
			return nil, fmt.Errorf("duplicate response header %q", name)
		}
		seen[key] = true
		header := headers[name]
		schema, err := b.schema(schemaKey{SchemaRef: header.Schema})
		if err != nil {
			return nil, fmt.Errorf("response header %q schema: %w", name, err)
		}
		out[name] = &openapi3.HeaderRef{Value: &openapi3.Header{
			Description: header.Description,
			Required:    header.Required,
			Schema:      schema,
		}}
	}
	return out, nil
}

func (b *builder) buildContent(content routes.Content, loose []string) (openapi3.Content, error) {
	if len(content) == 0 {
		return nil, nil
	}
	out := make(openapi3.Content, len(content))
	for _, mediaType := range slices.Sorted(maps.Keys(content)) {
		if err := validateMediaType(mediaType); err != nil {
			return nil, err
		}
		schema, err := b.schema(schemaKey{content[mediaType], slices.Contains(loose, mediaType)})
		if err != nil {
			return nil, fmt.Errorf("media type %q schema: %w", mediaType, err)
		}
		out[mediaType] = openapi3.NewMediaType().WithSchemaRef(schema)
	}
	return out, nil
}

func validateMediaType(value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return fmt.Errorf("invalid media type %q", value)
	}
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return fmt.Errorf("invalid media type %q: %w", value, err)
	}
	if _, subtype, ok := strings.Cut(mediaType, "/"); !ok || subtype == "" {
		return fmt.Errorf("invalid media type %q: type and subtype are required", value)
	}
	return nil
}

func (b *builder) addSecurityScheme(index int, route routes.Route, scheme routes.SecurityScheme) error {
	existing, exists := b.securitySchemes[scheme.Name]
	if exists && existing == scheme {
		return nil
	}
	if err := openapi3.ValidateIdentifier(scheme.Name); err != nil {
		return routeError(index, route, fmt.Errorf("invalid security scheme name %q: %w", scheme.Name, err))
	}
	value := &openapi3.SecurityScheme{
		Type:         string(scheme.Type),
		Scheme:       scheme.Scheme,
		BearerFormat: scheme.BearerFormat,
		Name:         scheme.ParameterName,
		In:           string(scheme.In),
	}
	if err := validateSecurityScheme(value); err != nil {
		return routeError(index, route, fmt.Errorf("security scheme %q: %w", scheme.Name, err))
	}
	if exists {
		return routeError(index, route, fmt.Errorf("security scheme %q has conflicting definitions", scheme.Name))
	}
	b.securitySchemes[scheme.Name] = scheme
	b.doc.Components.SecuritySchemes[scheme.Name] = &openapi3.SecuritySchemeRef{Value: value}
	return nil
}

func validateSecurityScheme(scheme *openapi3.SecurityScheme) error {
	switch routes.SecuritySchemeType(scheme.Type) {
	case routes.SecurityHTTP:
		if strings.TrimSpace(scheme.BearerFormat) != scheme.BearerFormat {
			return fmt.Errorf("bearer format contains surrounding whitespace")
		}
	case routes.SecurityAPIKey:
		if strings.TrimSpace(scheme.Name) != scheme.Name {
			return fmt.Errorf("API-key parameter name contains surrounding whitespace")
		}
		if scheme.Scheme != "" {
			return fmt.Errorf("API-key scheme must not declare HTTP scheme fields")
		}
	default:
		return fmt.Errorf("unsupported type %q", scheme.Type)
	}
	return scheme.Validate(context.Background())
}

func (b *builder) buildSecurity(index int, route routes.Route) (openapi3.SecurityRequirements, error) {
	requirements := make(openapi3.SecurityRequirements, len(route.Security))
	hasEmpty := false
	hasSecured := false
	for i, requirement := range route.Security {
		converted := make(openapi3.SecurityRequirement, len(requirement))
		if len(requirement) == 0 {
			hasEmpty = true
		} else {
			hasSecured = true
		}
		for _, scheme := range requirement {
			if err := b.addSecurityScheme(index, route, scheme); err != nil {
				return nil, err
			}
			if _, exists := converted[scheme.Name]; exists {
				return nil, routeError(index, route, fmt.Errorf("duplicate security scheme %q in one requirement", scheme.Name))
			}
			converted[scheme.Name] = []string{}
		}
		requirements[i] = converted
	}

	switch route.Auth {
	case "", routes.AuthPublic:
		if hasSecured {
			return nil, routeError(index, route, fmt.Errorf("public route must not require a security scheme"))
		}
	case routes.AuthRequired:
		if !hasSecured || hasEmpty {
			return nil, routeError(index, route, fmt.Errorf("required-auth route must declare only secured alternatives"))
		}
	case routes.AuthOptional:
		if !hasSecured || !hasEmpty {
			return nil, routeError(index, route, fmt.Errorf("optional-auth route must declare secured and anonymous alternatives"))
		}
	default:
		return nil, routeError(index, route, fmt.Errorf("unsupported auth requirement %q", route.Auth))
	}
	return requirements, nil
}

func normalizeMethod(raw string) (string, error) {
	method := strings.ToUpper(strings.TrimSpace(raw))
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
		http.MethodOptions, http.MethodHead, http.MethodTrace:
		return method, nil
	case "":
		return "", fmt.Errorf("HTTP method is required")
	default:
		return "", fmt.Errorf("unsupported HTTP method %q", raw)
	}
}

func normalizePath(raw string) (string, map[string]struct{}, error) {
	path, err := routepath.Pattern(raw)
	if err != nil {
		return "", nil, err
	}

	params := make(map[string]struct{})
	var out strings.Builder
	out.Grow(len(path))
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '*':
			return "", nil, fmt.Errorf("wildcard paths cannot be represented in OpenAPI 3.1")
		case '}':
			return "", nil, fmt.Errorf("unmatched closing brace in path %q", path)
		case '{':
			end := routepath.ParamEnd(path, i)
			if end < 0 {
				return "", nil, fmt.Errorf("unclosed path parameter in %q", path)
			}
			name, _, _ := strings.Cut(path[i+1:end], ":")
			if name != strings.TrimSpace(name) {
				return "", nil, fmt.Errorf("path parameter %q contains surrounding whitespace", name)
			}
			if name == "" {
				return "", nil, fmt.Errorf("empty path parameter in %q", path)
			}
			if _, exists := params[name]; exists {
				return "", nil, fmt.Errorf("duplicate path parameter %q", name)
			}
			params[name] = struct{}{}
			out.WriteByte('{')
			out.WriteString(name)
			out.WriteByte('}')
			i = end
		default:
			out.WriteByte(path[i])
		}
	}
	return out.String(), params, nil
}

func routeError(index int, route routes.Route, err error) error {
	method := strings.ToUpper(strings.TrimSpace(route.Method))
	path := strings.TrimSpace(route.Path)
	return fmt.Errorf("openapi: route[%d] %s %s operationId=%q: %w", index, method, path, route.OperationID, err)
}

type schemaKey struct {
	routes.SchemaRef
	loose bool
}

func (b *builder) appendRouteSchemas(out []schemaKey, index int) []schemaKey {
	route := b.routes[index]
	for _, param := range route.Parameters {
		out = append(out, schemaKey{SchemaRef: param.Schema})
	}
	if route.RequestBody != nil {
		h, typed := route.Handler.(interface{ AllowsUnknownJSONFields(reflect.Type) bool })
		for _, mediaType := range slices.Sorted(maps.Keys(route.RequestBody.Content)) {
			ref := route.RequestBody.Content[mediaType]
			loose := typed && h.AllowsUnknownJSONFields(ref.Type) && decoder.IsJSON(mediaType)
			if loose {
				b.looseMedia[index] = append(b.looseMedia[index], mediaType)
			}
			out = append(out, schemaKey{ref, loose})
		}
	}
	for _, status := range slices.Sorted(maps.Keys(route.Responses)) {
		response := route.Responses[status]
		for _, name := range slices.Sorted(maps.Keys(response.Headers)) {
			out = append(out, schemaKey{SchemaRef: response.Headers[name].Schema})
		}
		for _, mediaType := range slices.Sorted(maps.Keys(response.Content)) {
			out = append(out, schemaKey{SchemaRef: response.Content[mediaType]})
		}
	}
	return out
}

func (b *builder) schema(ref schemaKey) (*openapi3.SchemaRef, error) {
	if cached := b.schemaCache[ref]; cached != nil {
		return cached, nil
	}
	reflected, nullable, err := b.reflectSchema(ref)
	if err != nil {
		return nil, err
	}
	data, err := reflected.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("encode reflected schema for %s: %w", ref.Type, err)
	}
	var raw any
	if err := json.Unmarshal(data, &raw, schemaNumbers); err != nil {
		return nil, fmt.Errorf("decode reflected schema for %s: %w", ref.Type, err)
	}
	if err := rewriteRefs(raw, ""); err != nil {
		return nil, err
	}

	object, _ := raw.(map[string]any)
	if id, _ := object["$id"].(string); id == "" {
		defs, _ := object["$defs"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(defs)) {
			if err := b.addSchemaComponent(name, defs[name]); err != nil {
				return nil, err
			}
		}
		delete(object, "$defs")
		delete(object, "$schema")
		delete(object, "$id")
	}

	var schema *openapi3.SchemaRef
	link, _ := object["$ref"].(string)
	if target := "#/components/schemas/" + ref.Name; ref.Name != "" && link != target {
		if err := b.addSchemaComponent(ref.Name, raw); err != nil {
			return nil, err
		}
		schema = &openapi3.SchemaRef{Ref: target}
	} else if link != "" {
		delete(object, "$ref")
		schema = &openapi3.SchemaRef{Ref: link, Extensions: object}
	} else if always, ok := raw.(bool); ok {
		schema = &openapi3.SchemaRef{Value: &openapi3.Schema{Always: &always}}
	} else {
		schema = &openapi3.SchemaRef{Value: &openapi3.Schema{Extensions: object}}
	}
	if nullable {
		null := &openapi3.SchemaRef{Value: &openapi3.Schema{Type: &openapi3.Types{openapi3.TypeNull}}}
		schema = &openapi3.SchemaRef{Value: &openapi3.Schema{AnyOf: openapi3.SchemaRefs{schema, null}}}
	}
	b.schemaCache[ref] = schema
	return schema, nil
}

func (b *builder) reflectSchema(ref schemaKey) (schema *jsonschema.Schema, nullable bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("reflect type %s: %v", ref.Type, recovered)
		}
	}()
	wire, nullable := wireType(ref.Type)
	defs := make(jsonschema.Definitions)
	name := func(t reflect.Type) string { return b.names.name(t, ref.loose) }
	r := jsonschema.Reflector{Anonymous: true, Namer: name, Mapper: schemaMapper(defs, name), AllowAdditionalProperties: ref.loose}
	if ref.loose {
		// A custom decoder owns its whole subtree, even when a sibling uses the same model.
		// 自定义解码器接管整个子树，即使相邻字段使用了同一模型。
		r.Lookup = func(t reflect.Type) jsonschema.ID {
			if err != nil || !hasDecoder(t) {
				return ""
			}
			var closed *openapi3.SchemaRef
			closed, err = b.schema(schemaKey{Type: t})
			if err != nil {
				return ""
			}
			return jsonschema.ID(closed.Ref)
		}
	}
	schema = r.ReflectFromType(wire)
	if err != nil {
		return nil, false, err
	}
	for name, def := range defs {
		if schema.Definitions[name] != nil {
			return nil, false, fmt.Errorf("schema component %q has conflicting definitions", name)
		}
		schema.Definitions[name] = def
	}
	applyJSONFields(wire, schema)
	return schema, nullable, nil
}

// The reflector inlines mapped types, bypassing named definitions and schema hooks.
// 反射器会内联映射结果，跳过具名定义和自定义 schema 方法。
func schemaMapper(defs jsonschema.Definitions, nameOf func(reflect.Type) string) func(reflect.Type) *jsonschema.Schema {
	return func(t reflect.Type) *jsonschema.Schema {
		if t == reflect.TypeFor[uuid.UUID]() {
			return &jsonschema.Schema{Type: "string", Format: "uuid"}
		}
		if t.Kind() != reflect.Array || t.Elem() != reflect.TypeFor[byte]() {
			return nil
		}
		ptr := reflect.Zero(reflect.PointerTo(t)).Interface()
		if t.Implements(reflect.TypeFor[schemaProvider]()) || httproute.HasJSONEncoder(ptr) || httproute.HasJSONDecoder(ptr) {
			return nil
		}
		name := nameOf(t)
		if defs[name] == nil {
			s := &jsonschema.Schema{Type: "string", ContentEncoding: "base64"}
			if name == "" {
				return s
			}
			if ext, ok := reflect.TypeAssert[schemaExtender](reflect.Zero(t)); ok {
				ext.JSONSchemaExtend(s)
			}
			defs[name] = s
		}
		return &jsonschema.Schema{Ref: "#/$defs/" + name}
	}
}

// Keep number tokens intact, including large integers and signed zero.
// 保留数字原文，包括大整数和带符号的零。
var schemaNumbers = json.WithUnmarshalers(json.UnmarshalFromFunc(func(dec *jsontext.Decoder, value *any) error {
	if dec.PeekKind() == '0' {
		*value = jsontext.Value(nil)
	}
	return errors.ErrUnsupported
}))

func (b *builder) addSchemaComponent(name string, raw any) error {
	if existing, ok := b.schemas[name]; ok {
		if !reflect.DeepEqual(existing, raw) {
			return fmt.Errorf("schema component %q has conflicting definitions, use distinct names for different schemas (including loose requests and closed responses)", name)
		}
		return nil
	}
	if err := openapi3.ValidateIdentifier(name); err != nil {
		return fmt.Errorf("invalid generated schema component name %q: %w", name, err)
	}
	b.schemas[name] = raw
	return nil
}

func indirectType(typeOf reflect.Type) reflect.Type {
	for typeOf.Kind() == reflect.Pointer {
		typeOf = typeOf.Elem()
	}
	return typeOf
}

// Only the reflector's outer definitions move to components. An embedded $id
// establishes a separate resource, but the loader resolves local $refs against the document.
// 只有反射结果最外层的定义移入组件。嵌入的 $id 定义独立资源，
// 但加载器会按整份文档解析局部 $ref。
func rewriteRefs(node any, resource string) error {
	schema, _ := node.(map[string]any)
	if id, _ := schema["$id"].(string); id != "" {
		resource = id
	}
	for key, value := range schema {
		switch key {
		case "$ref", "$dynamicRef":
			ref, _ := value.(string)
			if resource != "" {
				if key == "$ref" && strings.HasPrefix(ref, "#") {
					return fmt.Errorf("local $ref %q is unsupported in schema resource %q", ref, resource)
				}
				continue
			}
			if name, ok := strings.CutPrefix(ref, "#/$defs/"); ok {
				schema[key] = "#/components/schemas/" + name
			}
		case "$defs", "properties", "patternProperties", "dependentSchemas":
			fields, _ := value.(map[string]any)
			for _, field := range fields {
				if err := rewriteRefs(field, resource); err != nil {
					return err
				}
			}
		case "allOf", "anyOf", "oneOf", "prefixItems":
			items, _ := value.([]any)
			for _, item := range items {
				if err := rewriteRefs(item, resource); err != nil {
					return err
				}
			}
		case "not", "if", "then", "else", "items", "contains", "additionalProperties",
			"propertyNames", "unevaluatedItems", "unevaluatedProperties", "contentSchema":
			if err := rewriteRefs(value, resource); err != nil {
				return err
			}
		}
	}
	return nil
}

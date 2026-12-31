package openapi_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/tools/openapi"
	orders "github.com/Ithildur/EiluneKit/tools/openapi/testdata/orders/api/id"
	users "github.com/Ithildur/EiluneKit/tools/openapi/testdata/users/api/id"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/invopop/jsonschema"
)

type userAlias string

func (userAlias) JSONSchemaAlias() any { return users.Result{} }

type pair[T any] struct {
	Left  *T `json:"left"`
	Right *T `json:"right"`
}

func BenchmarkSharedRequestSchemas(b *testing.B) {
	type four = pair[pair[pair[pair[string]]]]
	type eight = pair[pair[pair[pair[four]]]]
	type twelve = pair[pair[pair[pair[eight]]]]
	api := routes.NewBlueprint(routes.DefaultStrictJSON(true))
	api.Post("/", "", func(context.Context, twelve) (struct{}, error) {
		return struct{}{}, nil
	}, routes.OperationID("pair"))
	list := api.Routes()
	opts := openapi.Options{Title: "Shared requests", Version: "1"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := openapi.Generate(list, opts); err != nil {
			b.Fatal(err)
		}
	}
}

type namedRefs struct {
	Item users.Result `json:"item"`
}

func (namedRefs) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Properties.Set("proxy", &jsonschema.Schema{Ref: "#/$defs/type0"})
	s.Properties.Set("default", &jsonschema.Schema{AnyOf: []*jsonschema.Schema{{Ref: "#/$defs/type0"}}})
}

type tree struct {
	Users  []userAlias              `json:"users"`
	Orders map[string]orders.Result `json:"orders"`
	Next   *tree                    `json:"next,omitempty"`
	Branch struct {
		Detail users.Result `json:",embed"`
		Parent *tree        `json:"parent,omitempty"`
	} `json:"branch"`
}

func (tree) JSONSchemaExtend(s *jsonschema.Schema) {
	branch, _ := s.Properties.Get("branch")
	id, _ := branch.Properties.Get("id")
	id.Description = "Branch ID"
}

func TestComponentNames(t *testing.T) {
	route := routes.Route{Method: "GET", Path: "/tree", OperationID: "tree"}
	routes.JSONResponse(200, "Tree", routes.SchemaOf[tree](""))(&route)
	other := routes.Route{Method: "GET", Path: "/user", OperationID: "user"}
	routes.JSONResponse(200, "User", routes.SchemaOf[users.Result](""))(&other)
	generate := func(list []routes.Route) *openapi3.T {
		t.Helper()
		raw, err := openapi.Generate(list, openapi.Options{Title: "API", Version: "1"})
		if err != nil {
			t.Fatal(err)
		}
		doc, err := openapi3.NewLoader().LoadFromData(raw)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	custom := routes.Route{Method: "GET", Path: "/custom", OperationID: "custom"}
	routes.JSONResponse(200, "Container", routes.SchemaOf[namedRefs]("Container"))(&custom)
	item := routes.Route{Method: "GET", Path: "/item", OperationID: "item"}
	routes.JSONResponse(200, "Item", routes.SchemaOf[users.Result]("type0"))(&item)
	refs := []routes.Route{custom, item}
	for range 2 {
		doc := generate(refs)
		fields := doc.Components.Schemas["Container"].Value.Properties
		if fields["proxy"].Ref != "#/components/schemas/type0" || fields["item"].Ref != fields["proxy"].Ref {
			t.Errorf("unexpected explicit reference %s", fields["proxy"].Ref)
		}
		if fields["default"].Value.AnyOf[0].Ref != fields["proxy"].Ref {
			t.Error("reference under a property named default was not rewritten")
		}
		slices.Reverse(refs)
	}
	list := []routes.Route{route, other}
	for range 2 {
		doc := generate(list)
		s := doc.Paths.Value("/tree").Get.Responses.Status(200).Value.Content["application/json"].Schema
		fields := s.Value.Properties
		user := doc.Paths.Value("/user").Get.Responses.Status(200).Value.Content["application/json"].Schema
		branch := fields["branch"].Value.Properties
		if branch["parent"].Ref != s.Ref || branch["id"].Value.Description != "Branch ID" {
			t.Fatal("anonymous object lost its recursive reference or field description")
		}
		if user.Ref != "#/components/schemas/users.api.id.Result" || fields["users"].Value.Items.Ref != user.Ref ||
			fields["orders"].Value.AdditionalProperties.Schema.Ref != "#/components/schemas/orders.api.id.Result" ||
			fields["next"].Ref != s.Ref || fields["next"].Value.VisitJSON(nil) == nil {
			t.Fatalf("incorrect nested references: %v", doc.Components.Schemas)
		}
		slices.Reverse(list)
	}
	routes.JSONResponse(200, "User", routes.SchemaOf[users.Result]("id.Result"))(&other)
	doc := generate([]routes.Route{route, other})
	if doc.Components.Schemas["id.Result"] == nil || doc.Components.Schemas["api.id.Result"] == nil {
		t.Fatal("expected explicit name to take precedence")
	}
}

type scopedLabels []string

func (scopedLabels) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		ID:          "https://example.org/labels",
		Type:        "array",
		Definitions: jsonschema.Definitions{"Label": {Type: "string"}},
		Items:       &jsonschema.Schema{DynamicRef: "#/$defs/Label"},
	}
}

type localLabels []string

func (localLabels) JSONSchema() *jsonschema.Schema {
	s := scopedLabels{}.JSONSchema()
	s.Items = &jsonschema.Schema{Ref: "#/$defs/Label"}
	return s
}

func TestSchemaResourceScope(t *testing.T) {
	route := routes.Route{Method: "GET", Path: "/labels", OperationID: "listLabels"}
	routes.JSONResponse(200, "Labels", routes.SchemaOf[scopedLabels]("Labels"))(&route)
	routes.JSONResponse(201, "Global label", routes.SchemaOf[int]("Label"))(&route)
	opts := openapi.Options{Title: "API", Version: "1"}
	raw, err := openapi.Generate([]routes.Route{route}, opts)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(raw)
	if err != nil {
		t.Fatal(err)
	}
	labels := doc.Components.Schemas["Labels"].Value
	if labels.SchemaID != "https://example.org/labels" || labels.Items.Value.DynamicRef != "#/$defs/Label" ||
		!labels.Defs["Label"].Value.Type.Is("string") || !doc.Components.Schemas["Label"].Value.Type.Is("integer") {
		t.Fatalf("lost local schema scope: %s", raw)
	}

	routes.JSONResponse(200, "Labels", routes.SchemaOf[localLabels]("Labels"))(&route)
	_, err = openapi.Generate([]routes.Route{route}, opts)
	if err == nil || !strings.Contains(err.Error(), `local $ref "#/$defs/Label"`) ||
		!strings.Contains(err.Error(), "https://example.org/labels") || !strings.Contains(err.Error(), "listLabels") {
		t.Fatalf("expected a scoped reference error, got %v", err)
	}
}

type reading struct {
	Offset float64 `json:"offset"`
}

func (reading) JSONSchemaExtend(s *jsonschema.Schema) {
	offset, _ := s.Properties.Get("offset")
	offset.Default = 0.0
	if s.AdditionalProperties != nil {
		offset.Default = math.Copysign(0, -1)
	}
	s.AdditionalProperties = nil
}

type recordID struct {
	ID uint64 `json:"id"`
}

func (recordID) JSONSchemaExtend(s *jsonschema.Schema) {
	field, _ := s.Properties.Get("id")
	id := uint64(1 << 53)
	if s.AdditionalProperties != nil {
		id++
	}
	field.Enum = []any{id}
	s.AdditionalProperties = nil
}

type literalRef struct {
	Ref string `json:"$ref"`
}

func (literalRef) JSONSchemaExtend(s *jsonschema.Schema) {
	ref := "#/$defs/X"
	if s.AdditionalProperties != nil {
		ref = "#/components/schemas/X"
	}
	s.Enum = []any{literalRef{Ref: ref}}
	s.Examples = []any{literalRef{Ref: "#/$defs/example"}}
	s.AdditionalProperties = nil
}

func TestComponentConflicts(t *testing.T) {
	t.Run("signed zero", testComponentConflict[reading])
	t.Run("large integers", testComponentConflict[recordID])
	t.Run("literal reference", testComponentConflict[literalRef])
}

func testComponentConflict[T any](t *testing.T) {
	api := routes.NewBlueprint()
	model := routes.SchemaOf[T]("Payload")
	api.Post("/in", "", func(context.Context, T) (struct{}, error) {
		return struct{}{}, nil
	}, routes.OperationID("store"), routes.JSONBody(model, true))
	api.Get("/out", "", func(context.Context, struct{}) (T, error) {
		var out T
		return out, nil
	}, routes.OperationID("get"), routes.JSONResponse(200, "OK", model))

	list := api.Routes()
	for range 2 {
		_, err := openapi.Generate(list, openapi.Options{Title: "API", Version: "1"})
		if err == nil || !strings.Contains(err.Error(), `schema component "Payload" has conflicting definitions`) {
			t.Fatalf("expected a conflict with %s first, got %v", list[0].Path, err)
		}
		slices.Reverse(list)
	}
}

type counter uint64

func (counter) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Maximum = "18446744073709551615"
	s.Default = uint64(math.MaxUint64)
}

func TestSchemaValues(t *testing.T) {
	route := routes.Route{Method: "GET", Path: "/", OperationID: "values"}
	routes.JSONResponse(200, "ID", routes.SchemaOf[recordID]("ID"))(&route)
	routes.JSONResponse(201, "Count", routes.SchemaOf[counter](""))(&route)
	routes.JSONResponse(202, "Count", routes.SchemaOf[counter]("Count"))(&route)
	routes.JSONResponse(203, "Reference", routes.SchemaOf[literalRef]("Literal"))(&route)
	raw, err := openapi.Generate([]routes.Route{route}, openapi.Options{Title: "API", Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("9007199254740993")) || bytes.Count(raw, []byte("18446744073709551615")) != 4 {
		t.Fatalf("lost precision in component or inline schema: %s", raw)
	}
	if !bytes.Contains(raw, []byte(`"#/$defs/example"`)) {
		t.Fatalf("rewrote a literal $ref in an example: %s", raw)
	}
}

type cyclicAlias string

func (cyclicAlias) JSONSchemaAlias() any { return cyclicAlias("") }

func TestAliasCycle(t *testing.T) {
	type envelope struct {
		Value cyclicAlias `json:"value"`
	}
	for _, ref := range []routes.SchemaRef{routes.SchemaOf[cyclicAlias](""), routes.SchemaOf[envelope]("")} {
		r := routes.Route{Method: "GET", Path: "/", OperationID: "cycle"}
		routes.JSONResponse(200, "Invalid", ref)(&r)
		_, err := openapi.Generate([]routes.Route{r}, openapi.Options{Title: "API", Version: "1"})
		if err == nil || !strings.Contains(err.Error(), "cyclic JSONSchemaAlias") {
			t.Fatalf("expected alias cycle for %v, got %v", ref.Type, err)
		}
	}
}

type decimalQuantity uint64

func (quantity decimalQuantity) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, strconv.FormatUint(uint64(quantity), 10)), nil
}

func (decimalQuantity) JSONSchemaAlias() any { return "" }

type quantityObject struct {
	Value string `json:"value"`
}

type objectQuantity uint64

func (quantity objectQuantity) MarshalJSON() ([]byte, error) {
	return json.Marshal(quantityObject{Value: strconv.FormatUint(uint64(quantity), 10)})
}

func (objectQuantity) JSONSchemaAlias() any { return quantityObject{} }

type accountJSON struct {
	Name *string `json:"name"`
	ID   string  `json:"id"`
}

type account struct {
	Name string  `json:"name"`
	ID   *string `json:"id"`
}

func (account) JSONSchemaAlias() any { return accountJSON{} }

func (account) MarshalJSON() ([]byte, error) { return json.Marshal(accountJSON{ID: "42"}) }

type accountMetadata struct {
	Code *string `json:"code"`
}

type accountFields struct {
	accountMetadata
	User  *accountJSON `json:"user" jsonschema:"nullable"`
	ID    *string      `json:"id"`
	Data  *any         `json:"data" jsonschema:"nullable"`
	Label string       `json:"label" jsonschema:"nullable"`
}

func (accountFields) JSONSchemaExtend(s *jsonschema.Schema) {
	label, _ := s.Properties.Get("label")
	label.Description = "Account label"
	label.ReadOnly = true
	label.MinLength = new(uint64(3))
}

func (accountFields) JSONSchemaProperty(name string) any {
	if name == "id" || name == "code" {
		return ""
	}
	return nil
}

func TestSchemaAliasPointerFields(t *testing.T) {
	type envelope struct {
		User account `json:"user"`
	}
	api := routes.NewBlueprint()
	api.Get("/", "", func(context.Context, struct{}) (account, error) { return account{}, nil }, routes.OperationID("account"),
		routes.JSONResponse(200, "User", routes.SchemaOf[account]("Account")),
		routes.JSONResponse(201, "Envelope", routes.SchemaOf[envelope]("")),
		routes.JSONResponse(202, "Direct", routes.SchemaOf[accountJSON]("Account")),
		routes.JSONResponse(203, "Fields", routes.SchemaOf[accountFields]("")),
	)
	payload, err := openapi.Generate(api.Routes(), openapi.Options{Title: "Accounts", Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(payload)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(account{})
	if err != nil {
		t.Fatal(err)
	}
	var actual any
	if err := json.Unmarshal(wire, &actual); err != nil {
		t.Fatal(err)
	}
	responses := doc.Paths.Value("/").Get.Responses
	for _, status := range []int{200, 201, 202} {
		schema := responses.Status(status).Value.Content["application/json"].Schema.Value
		if status == 201 {
			schema = schema.Properties["user"].Value
		}
		if err := schema.VisitJSON(actual); err != nil {
			t.Fatalf("%d: %v", status, err)
		}
		if schema.VisitJSON(map[string]any{"name": "Alice", "id": nil}) == nil {
			t.Fatalf("%d: id accepts null", status)
		}
	}
	fields := responses.Status(203).Value.Content["application/json"].Schema.Value.Properties
	if user := fields["user"].Value; user.VisitJSON(nil) != nil || user.VisitJSON(actual) != nil {
		t.Fatal("explicit nullable must accept null and the shared account schema")
	}
	if id := fields["id"].Value; id.VisitJSON(nil) == nil || id.VisitJSON("42") != nil {
		t.Fatal("JSONSchemaProperty must override the pointer field type")
	}
	if fields["code"].Value.VisitJSON(nil) != nil {
		t.Fatal("outer JSONSchemaProperty changed an embedded field")
	}
	if data := fields["data"].Value; data.VisitJSON(nil) != nil || data.VisitJSON("value") != nil {
		t.Fatal("nullable data must accept null and non-null values")
	}
	label := fields["label"].Value
	if label.Description != "Account label" || !label.ReadOnly || label.VisitJSON(nil) != nil ||
		label.VisitJSON("kit") != nil || label.VisitJSON("x") == nil {
		t.Fatal("nullable conversion lost JSONSchemaExtend metadata or constraints")
	}
}

func TestGenerateSchemaAliases(t *testing.T) {
	type envelope struct {
		Quantity objectQuantity `json:"quantity"`
	}
	for _, test := range []struct {
		name   string
		schema routes.SchemaRef
		value  any
	}{
		{"root", routes.SchemaOf[objectQuantity]("Quantity"), objectQuantity(42)},
		{"nested", routes.SchemaOf[envelope]("Envelope"), envelope{Quantity: 42}},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload, err := openapi.Generate([]routes.Route{{
				Method: http.MethodGet, Path: "/quantity", OperationID: "getQuantity",
				Responses: map[string]routes.Response{"200": {
					Description: "Quantity", Content: routes.Content{"application/json": test.schema},
				}},
			}}, openapi.Options{Title: "Quantity API", Version: "1"})
			if err != nil {
				t.Fatal(err)
			}
			doc, err := openapi3.NewLoader().LoadFromData(payload)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(test.value)
			if err != nil {
				t.Fatal(err)
			}
			var actual any
			if err := json.Unmarshal(wire, &actual); err != nil {
				t.Fatal(err)
			}
			schema := doc.Paths.Value("/quantity").Get.Responses.Value("200").Value.Content["application/json"].Schema.Value
			if err := schema.VisitJSON(actual); err != nil {
				t.Fatalf("schema alias rejects the real JSON payload %s: %v", wire, err)
			}
			if err := schema.VisitJSON("invalid"); err == nil {
				t.Fatal("object schema alias accepts a string")
			}
		})
	}
}

type octets [3]byte

func (v octets) MarshalJSON() ([]byte, error) {
	return json.Marshal([3]int{int(v[0]), int(v[1]), int(v[2])})
}

type versionHeader [3]byte

func (versionHeader) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "array", Items: &jsonschema.Schema{Type: "integer", Maximum: "255"}}
}

type checksum [4]byte

func (checksum) JSONSchemaExtend(s *jsonschema.Schema) { s.Description = "Checksum" }

func TestGenerateResponseHeadersWithSchemaAlias(t *testing.T) {
	type usage struct {
		Bytes    decimalQuantity `json:"bytes"`
		Count    int             `json:"count"`
		Checksum checksum        `json:"checksum"`
		Parts    [2]*octets      `json:"parts"`
	}
	route := routes.Route{
		Method: http.MethodGet, Path: "/usage", OperationID: "getUsage",
		Responses: map[string]routes.Response{"200": {
			Description: "Usage",
			Content:     routes.Content{"application/json": routes.SchemaOf[usage]("Usage")},
			Headers: map[string]routes.Header{
				"X-Bytes":      {Required: true, Description: "Byte quantity", Schema: routes.SchemaOf[decimalQuantity]("DecimalQuantity")},
				"X-Request-ID": {Schema: routes.SchemaOf[string]("")},
				"X-Checksum":   {Schema: routes.SchemaOf[checksum]("Checksum")},
				"X-Version":    {Schema: routes.SchemaOf[versionHeader]("")},
			},
		}},
	}
	opts := openapi.Options{Title: "Usage API", Version: "1"}
	payload, err := openapi.Generate([]routes.Route{route}, opts)
	if err != nil {
		t.Fatal(err)
	}
	again, err := openapi.Generate([]routes.Route{route}, opts)
	if err != nil || !bytes.Equal(payload, again) {
		t.Fatalf("generation is not deterministic: %v", err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(payload)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(usage{
		Bytes: decimalQuantity(^uint64(0)), Count: 1,
		Parts: [2]*octets{{1, 2, 3}, nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	var actual map[string]any
	if err := json.Unmarshal(wire, &actual); err != nil {
		t.Fatal(err)
	}
	response := doc.Paths.Value("/usage").Get.Responses.Value("200").Value
	schema := response.Content["application/json"].Schema.Value
	if err := schema.VisitJSON(actual); err != nil {
		t.Fatalf("generated schema rejects the real JSON payload %s: %v", wire, err)
	}
	if !schema.Properties["bytes"].Value.Type.Is("string") || !schema.Properties["count"].Value.Type.Is("integer") {
		t.Fatalf("custom or default type mapping is incorrect: %s", payload)
	}
	sum := response.Headers["X-Checksum"].Value.Schema
	if sum.Ref != "#/components/schemas/Checksum" || schema.Properties["checksum"].Ref != sum.Ref ||
		sum.Value.ContentEncoding != "base64" || sum.Value.Description != "Checksum" {
		t.Fatal("header and body must share the extended Base64 schema")
	}
	version := response.Headers["X-Version"].Value.Schema.Value
	if version.VisitJSON([]any{1.0, 2.0, 3.0}) != nil || version.VisitJSON([]any{1.0, 2.0, 256.0}) == nil {
		t.Fatal("explicit version header schema was lost")
	}
	part := schema.Properties["parts"].Value.Items.Value
	if part.VisitJSON("AQID") == nil || part.VisitJSON([]any{1.0, 2.0}) == nil {
		t.Fatal("each part must contain three octets")
	}
	header := response.Headers["X-Bytes"].Value
	if !header.Required || header.Description != "Byte quantity" || header.Schema.Ref != "#/components/schemas/DecimalQuantity" || !header.Schema.Value.Type.Is("string") {
		t.Fatalf("response header contract was lost: %s", payload)
	}
	if !response.Headers["X-Request-ID"].Value.Schema.Value.Type.Is("string") {
		t.Fatal("default header mapping was lost")
	}
	copy := route.Clone()
	delete(copy.Responses["200"].Headers, "X-Bytes")
	if _, ok := route.Responses["200"].Headers["X-Bytes"]; !ok {
		t.Fatal("mutating the clone changed the original header contract")
	}
}

func TestGenerateRejectsInvalidResponseHeaders(t *testing.T) {
	header := routes.Header{Schema: routes.SchemaOf[string]("")}
	for _, test := range []struct {
		name    string
		headers map[string]routes.Header
		want    string
	}{
		{"duplicate", map[string]routes.Header{"X-ID": header, "x-id": header}, "duplicate response header"},
		{"invalid name", map[string]routes.Header{"X Bad": header}, "invalid response header name"},
		{"content type", map[string]routes.Header{"Content-Type": header}, "must use response content"},
		{"missing schema", map[string]routes.Header{"X-ID": {}}, "schema type is required"},
		{"conflicting component", map[string]routes.Header{
			"X-First":  {Schema: routes.SchemaOf[string]("HeaderValue")},
			"X-Second": {Schema: routes.SchemaOf[int]("HeaderValue")},
		}, "refers to both"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := openapi.Generate([]routes.Route{{
				Method: http.MethodGet, Path: "/headers", OperationID: "getHeaders",
				Responses: map[string]routes.Response{"204": {Description: "Headers", Headers: test.headers}},
			}}, openapi.Options{Title: "Headers", Version: "1"})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q, got %v", test.want, err)
			}
		})
	}
}

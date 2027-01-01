package openapi_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/tools/openapi"
)

type updateWidgetRequest struct {
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
}

type widgetResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func TestGeneratePreservesTrailingSlash(t *testing.T) {
	child := routes.NewBlueprint()
	for _, route := range []struct{ path, operation string }{
		{"", "getAPI"},
		{"/", "getAPIRoot"},
	} {
		child.Get(route.path, "", func(ctx context.Context, _ struct{}) (struct{}, error) {
			routes.HTTP(ctx).Header().Set("X-Operation", route.operation)
			return struct{}{}, nil
		},
			routes.OperationID(route.operation), routes.EmptyResponse(http.StatusNoContent, "Success"))
	}
	api := routes.NewBlueprint()
	api.Include("/api", child)
	finalRoutes := api.Routes()
	handler, err := routes.NewHandler(finalRoutes, routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := openapi.Generate(finalRoutes, openapi.Options{Title: "API", Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(payload, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Paths) != 2 || doc.Paths["/api"]["get"].OperationID != "getAPI" || doc.Paths["/api/"]["get"].OperationID != "getAPIRoot" {
		t.Fatalf("unexpected paths: %s", payload)
	}
	for path, methods := range doc.Paths {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNoContent || w.Header().Get("X-Operation") != methods["get"].OperationID {
			t.Errorf("runtime route differs from OpenAPI at %s: status %d, operation %q", path, w.Code, w.Header().Get("X-Operation"))
		}
	}
}

func TestGenerateRejectsInvalidPaths(t *testing.T) {
	for _, path := range []string{"", "api", "//api", " /api", "/api "} {
		_, err := openapi.Generate([]routes.Route{{
			Method: http.MethodGet, Path: path, OperationID: "getAPI",
			Responses: map[string]routes.Response{"204": {Description: "Success"}},
		}}, openapi.Options{Title: "API", Version: "1.0.0"})
		if err == nil {
			t.Fatalf("accepted invalid path %q", path)
		}
	}
}

func TestGenerateOpenAPI31Contract(t *testing.T) {
	type request struct {
		ID     decimalQuantity     `path:"widgetID" min:"9007199254740993" max:"18446744073709551615"`
		Lookup bool                `query:"widgetID"`
		Body   updateWidgetRequest `body:"json"`
	}
	api := routes.NewBlueprint()
	api.Put(
		"/widgets/{widgetID:[0-9]+}",
		"Update a widget",
		func(context.Context, request) (widgetResponse, error) { return widgetResponse{}, nil },
		routes.OperationID("updateWidget"),
		routes.JSONBody(routes.SchemaOf[updateWidgetRequest]("UpdateWidgetRequest"), true),
		routes.JSONResponse(http.StatusOK, "Updated widget", routes.SchemaOf[widgetResponse]("Widget")),
		routes.EmptyResponse(http.StatusNoContent, "Widget was unchanged"),
		routes.JSONResponse(http.StatusBadRequest, "Invalid request", routes.SchemaOf[response.ErrorResponse]("Error")),
		routes.Auth(routes.AuthRequired),
		routes.Security(routes.SecurityRequirement{
			{
				Name:         "BearerAuth",
				Type:         routes.SecurityHTTP,
				Scheme:       "bearer",
				BearerFormat: "JWT",
			},
		}),
	)

	payload, err := openapi.Generate(api.RoutesAt("/api"), openapi.Options{
		Title:   "Widget API",
		Version: "1.0.0",
	})
	if err != nil {
		t.Fatalf("generate OpenAPI: %v", err)
	}
	again, err := openapi.Generate(api.RoutesAt("/api"), openapi.Options{
		Title:   "Widget API",
		Version: "1.0.0",
	})
	if err != nil {
		t.Fatalf("generate OpenAPI again: %v", err)
	}
	if !bytes.Equal(payload, again) {
		t.Fatal("OpenAPI output is not deterministic")
	}

	var doc struct {
		OpenAPI string `json:"openapi"`
		Paths   map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Parameters  []struct {
				Name   string `json:"name"`
				In     string `json:"in"`
				Schema struct {
					Type    string `json:"type"`
					Pattern string `json:"pattern"`
					Minimum uint64 `json:"minimum"`
					Maximum uint64 `json:"maximum"`
				} `json:"schema"`
			} `json:"parameters"`
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Ref string `json:"$ref"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
			Responses map[string]any `json:"responses"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Required []string `json:"required"`
			} `json:"schemas"`
			SecuritySchemes map[string]any `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal(payload, &doc); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	if doc.OpenAPI != "3.1.1" {
		t.Fatalf("expected OpenAPI 3.1.1, got %q", doc.OpenAPI)
	}
	operation, ok := doc.Paths["/api/widgets/{widgetID}"]["put"]
	if !ok {
		t.Fatalf("normalized operation is missing: %s", payload)
	}
	if operation.OperationID != "updateWidget" {
		t.Fatalf("expected operation ID updateWidget, got %q", operation.OperationID)
	}
	if got := operation.Parameters[0].Schema.Type; got != "integer" {
		t.Fatalf("expected integer path parameter, got %q", got)
	}
	if s := operation.Parameters[0].Schema; s.Minimum != 9007199254740993 || s.Maximum != 18446744073709551615 {
		t.Fatalf("lost integer precision in bounds: %d..%d", s.Minimum, s.Maximum)
	}
	if got := operation.Parameters[0].Schema.Pattern; got != "" {
		t.Fatalf("path parameter inherited chi pattern %q", got)
	}
	requestSchema := operation.RequestBody.Content["application/json"].Schema.Ref
	if requestSchema != "#/components/schemas/UpdateWidgetRequest" {
		t.Fatalf("unexpected request schema ref %q", requestSchema)
	}
	for _, status := range []string{"200", "204", "400"} {
		if _, ok := operation.Responses[status]; !ok {
			t.Fatalf("response %s is missing", status)
		}
	}
	required := doc.Components.Schemas["UpdateWidgetRequest"].Required
	if !slices.Contains(required, "name") || slices.Contains(required, "note") {
		t.Fatalf("unexpected required request fields: %#v", required)
	}
	if _, ok := doc.Components.SecuritySchemes["BearerAuth"]; !ok {
		t.Fatal("BearerAuth security scheme is missing")
	}
}

func TestGenerateRejectsContractDrift(t *testing.T) {
	valid := routes.Route{
		Method:      http.MethodGet,
		Path:        "/widgets",
		OperationID: "listWidgets",
		Responses: map[string]routes.Response{
			"204": {Description: "No widgets"},
		},
	}
	secured := func(scheme routes.SecurityScheme) routes.Route {
		r := valid.Clone()
		r.Auth = routes.AuthRequired
		r.Security = []routes.SecurityRequirement{{scheme}}
		return r
	}
	api := routes.NewBlueprint()
	payload := routes.SchemaOf[updateWidgetRequest]("Payload")
	api.Post("/widgets", "", func(_ context.Context, req updateWidgetRequest) (updateWidgetRequest, error) {
		return req, nil
	}, routes.OperationID("createWidget"), routes.JSONBody(payload, true), routes.JSONResponse(200, "Created", payload))

	invalidTag := valid.Clone()
	routes.JSONResponse(200, "Widget", routes.SchemaOf[struct {
		Child updateWidgetRequest `json:",embed,omitzero"`
	}](""))(&invalidTag)

	tests := []struct {
		name   string
		routes []routes.Route
		want   string
	}{
		{
			name:   "invalid JSON v2 embed options on a manual response",
			routes: []routes.Route{invalidTag},
			want:   "field Child",
		},
		{
			name:   "loose request and closed response with one component name",
			routes: api.Routes(),
			want:   `schema component "Payload" has conflicting definitions`,
		},
		{
			name: "API key with HTTP scheme",
			routes: []routes.Route{secured(routes.SecurityScheme{
				Name: "Key", Type: routes.SecurityAPIKey, ParameterName: "X-Key", In: routes.ParameterHeader, Scheme: "bearer",
			})},
			want: "API-key scheme must not declare HTTP scheme fields",
		},
		{
			name: "bearer format on basic auth",
			routes: []routes.Route{secured(routes.SecurityScheme{
				Name: "Basic", Type: routes.SecurityHTTP, Scheme: "basic", BearerFormat: "JWT",
			})},
			want: `security scheme "Basic"`,
		},
		{
			name: "duplicate operation ID",
			routes: []routes.Route{
				valid,
				func() routes.Route {
					route := valid.Clone()
					route.Path = "/other"
					return route
				}(),
			},
			want: "duplicate operation ID",
		},
		{
			name: "missing path parameter",
			routes: []routes.Route{
				func() routes.Route {
					route := valid.Clone()
					route.Path = "/widgets/{widgetID}"
					return route
				}(),
			},
			want: "has no parameter metadata",
		},
		{
			name: "informational response with content",
			routes: []routes.Route{{
				Method: http.MethodGet, Path: "/widgets", OperationID: "listWidgets",
				Responses: map[string]routes.Response{
					"1XX": {Description: "Informational", Content: routes.Content{"application/json": routes.SchemaOf[string]("")}},
				},
			}},
			want: "status 1XX cannot have a response body",
		},
		{
			name: "missing response",
			routes: []routes.Route{
				func() routes.Route {
					route := valid.Clone()
					route.Responses = nil
					return route
				}(),
			},
			want: "at least one response is required",
		},
		{
			name: "reserved header parameter",
			routes: []routes.Route{
				func() routes.Route {
					route := valid.Clone()
					route.Parameters = []routes.Parameter{
						{
							Name:   "Authorization",
							In:     routes.ParameterHeader,
							Schema: routes.SchemaOf[string](""),
						},
					}
					return route
				}(),
			},
			want: "must use response content, request body content, or a security scheme",
		},
		{
			name: "invalid media type",
			routes: []routes.Route{
				func() routes.Route {
					route := valid.Clone()
					route.Responses["200"] = routes.Response{
						Description: "Widgets",
						Content: routes.Content{
							"not-a-media-type": routes.SchemaOf[widgetResponse]("Widget"),
						},
					}
					return route
				}(),
			},
			want: "invalid media type",
		},
		{
			name: "component conflict",
			routes: []routes.Route{
				func() routes.Route {
					route := valid.Clone()
					route.Responses["200"] = routes.Response{
						Description: "Widget",
						Content: routes.Content{
							"application/json": routes.SchemaOf[widgetResponse]("Payload"),
						},
					}
					return route
				}(),
				{
					Method:      http.MethodPost,
					Path:        "/widgets",
					OperationID: "createWidget",
					Responses: map[string]routes.Response{
						"200": {
							Description: "Updated widget",
							Content: routes.Content{
								"application/json": routes.SchemaOf[updateWidgetRequest]("Payload"),
							},
						},
					},
				},
			},
			want: "schema component \"Payload\" refers to both",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := openapi.Generate(test.routes, openapi.Options{Title: "Test", Version: "1"})
			if err == nil {
				t.Fatal("expected contract error")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected error containing %q, got %v", test.want, err)
			}
			if !strings.Contains(err.Error(), "route[") {
				t.Fatalf("expected route location, got %v", err)
			}
		})
	}
}

package routes_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
)

func TestTypedErrorPolicy(t *testing.T) {
	type problem struct {
		RequestID string `json:"request_id"`
	}
	type input struct {
		Kind string `json:"kind"`
	}
	conflict := errors.New("private conflict")
	handle := func(ctx context.Context, req input) (float64, error) {
		h := routes.HTTP(ctx)
		h.SetStatus(201)
		h.SetCookie(&http.Cookie{Name: "session", Value: "secret"})
		h.Header().Set("X-Pending", "discard")
		switch req.Kind {
		case "explicit":
			return 0, fmt.Errorf("private: %w", routes.JSONError(422, problem{"explicit"}))
		case "result":
			return math.NaN(), nil
		case "error":
			return 0, routes.JSONError(409, math.NaN())
		case "other":
			return 0, errors.New("private")
		}
		return 0, fmt.Errorf("save: %w", conflict)
	}
	var calls int
	api := routes.NewBlueprint(
		routes.DefaultMiddleware(middleware.RequestID),
		routes.DefaultErrorSchema(routes.SchemaOf[problem]("Problem")),
		routes.DefaultBindingErrorMapper(func(r *http.Request, e routes.BindingError) error {
			return routes.JSONError(400, problem{middleware.RequestIDFromContext(r.Context())})
		}),
		routes.DefaultErrorMapper(func(r *http.Request, err error) error {
			calls++
			body := problem{middleware.RequestIDFromContext(r.Context())}
			if errors.Is(err, conflict) {
				return routes.JSONError(409, body)
			}
			if _, ok := errors.AsType[*routes.EncodingError](err); ok {
				if _, ok := errors.AsType[*json.SemanticError](err); !ok {
					t.Fatalf("lost encoder cause: %v", err)
				}
				return routes.JSONError(500, body)
			}
			return nil
		}),
	)
	child := routes.NewBlueprint()
	child.Post("/item", "", handle, routes.OperationID("item"))
	child.Post("/manual", "", handle, routes.OperationID("manual"), func(r *routes.Route) {
		r.Responses["400"] = routes.Response{
			Description: "Explicit", Content: routes.Content{"application/json": routes.SchemaOf[response.ErrorResponse]("")},
		}
	}, routes.MapBindingError(func(*http.Request, routes.BindingError) error { return nil }))
	child.Post("/override", "", handle, routes.OperationID("override"),
		routes.JSONResponse(413, "Explicit", routes.SchemaOf[response.ErrorResponse]("")),
		routes.ErrorSchema(routes.SchemaOf[string]("Detail")),
		routes.MapError(func(_ *http.Request, err error) error {
			if _, ok := errors.AsType[*routes.EncodingError](err); ok {
				return routes.JSONError(500, math.NaN())
			}
			return routes.JSONError(409, "override")
		}))
	api.Include("/api", child)
	list := api.Routes()
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	manual := doc.Paths.Value("/api/manual").Post.Responses
	if len(list[1].Responses) != 1 || manual.Status(400).Value.Content["application/json"].Schema.Value.Properties["code"] == nil ||
		manual.Status(500).Value.Content["application/json"].Schema.Ref != "#/components/schemas/Problem" {
		t.Fatal("explicit response and inherited error schema must resolve independently")
	}
	for _, code := range []string{"4XX", "5XX", "400", "413", "415", "500"} {
		inherited := doc.Paths.Value("/api/item").Post.Responses.Value(code).Value.Content["application/json"].Schema
		overridden := doc.Paths.Value("/api/override").Post.Responses.Value(code).Value.Content["application/json"].Schema
		if inherited.Ref != "#/components/schemas/Problem" || code != "413" && overridden.Ref != "#/components/schemas/Detail" || code == "413" && overridden.Value.Properties["code"] == nil {
			t.Fatalf("%s inherited %q, overridden %q", code, inherited.Ref, overridden.Ref)
		}
	}
	routes.MapError(nil)(&list[0])
	const fallback = `{"code":"internal_error","message":"internal server error"}`
	const mapped = `{"request_id":"req"}`
	for _, tc := range []struct {
		path, body string
		code       int
		want       string
		calls      int
	}{
		{"item", "{}", 409, mapped, 1},
		{"item", "null", 400, mapped, 0},
		{"manual", "null", 400, `{"code":"invalid_json","message":"invalid json"}`, 0},
		{"item", `{"kind":"explicit"}`, 422, `{"request_id":"explicit"}`, 0},
		{"item", `{"kind":"result"}`, 500, mapped, 1},
		{"item", `{"kind":"error"}`, 500, mapped, 1},
		{"item", `{"kind":"other"}`, 500, fallback, 1},
		{"override", "{}", 409, `"override"`, 0},
		{"override", `{"kind":"error"}`, 500, fallback, 0},
	} {
		calls = 0
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Request-Id", "req")
		h.ServeHTTP(w, r)
		if w.Code != tc.code || w.Body.String() != tc.want || calls != tc.calls || w.Header().Get("Set-Cookie") != "" || w.Header().Get("X-Pending") != "" {
			t.Errorf("%s %s: %d %s, headers %v, mapper calls %d", tc.path, tc.body, w.Code, w.Body, w.Header(), calls)
		}
	}
}

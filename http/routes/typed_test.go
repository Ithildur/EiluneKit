package routes_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/tools/openapi"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/invopop/jsonschema"
)

type updateRequest struct {
	ID     int64      `path:"id" min:"1" json:"-"`
	Tenant string     `path:"tenant"`
	Page   uint8      `query:"page" max:"100" default:"3"`
	Trace  string     `header:"X-Trace,required"`
	Body   updateBody `body:"json"`
}

type updateBody struct {
	Name string `json:"name"`
}

type updateResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func TestTypedRequest(t *testing.T) {
	type key struct{}
	var got *updateRequest
	update := func(ctx context.Context, req updateRequest) (updateResponse, error) {
		if ctx.Value(key{}) != "ready" {
			t.Fatal("missing middleware context")
		}
		if got != nil {
			t.Fatal("handler called twice")
		}
		got = &req
		return updateResponse{ID: req.ID, Name: req.Body.Name}, nil
	}
	child := routes.NewBlueprint(routes.DefaultAuth(routes.AuthRequired))
	child.Put("/items/{id:[0-9]+}", "Update item", update)
	parent := routes.NewBlueprint(routes.DefaultMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Trace") == "deny" {
				next.ServeHTTP(w, r)
				return
			}
			r.SetPathValue("tenant", "override")
			ctx := context.WithValue(routes.WithAuthenticated(r.Context()), key{}, "ready")
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}))
	parent.Include("/tenants/{tenant}", child)
	h := mustHandler(t, parent.Routes())
	const target = "/tenants/acme/items/42"
	for _, tc := range []struct {
		name, query, body, contentType, trace string
		status                                int
		page                                  uint8
	}{
		{"defaults", "", `{"name":"ok","ID":9,"Page":8,"Tenant":"client"}`, "application/json", "req", 200, 3},
		{"present zero", "?page=0", `{"name":"ok"}`, "application/json; charset=utf-8", "req", 200, 0},
		{"upper bound", "?page=100", `{"name":"ok"}`, "application/json", "req", 200, 100},
		{"above maximum", "?page=101", "{}", "application/json", "req", 400, 0},
		{"overflow", "?page=256", "{}", "application/json", "req", 400, 0},
		{"missing body", "", "", "application/json", "req", 400, 0},
		{"missing body and content type", "", "", "", "req", 400, 0},
		{"null", "", "null", "application/json", "req", 400, 0},
		{"duplicate json", "", `{"name":"a","name":"b"}`, "application/json", "req", 400, 0},
		{"type mismatch", "", `{"name":1}`, "application/json", "req", 400, 0},
		{"auth before binding", "?page=bad", "{", "application/json", "deny", 401, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = nil
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			r := httptest.NewRequest("PUT", target+tc.query, body)
			if tc.contentType != "" {
				r.Header.Set("Content-Type", tc.contentType)
			}
			r.Header.Set("x-trace", tc.trace)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tc.status != 200 {
				if got != nil {
					t.Fatalf("handler ran after rejection: %+v", got)
				}
				return
			}
			want := updateRequest{ID: 42, Tenant: "override", Page: tc.page, Trace: "req", Body: updateBody{Name: "ok"}}
			if got == nil || *got != want || w.Body.String() != `{"id":42,"name":"ok"}` {
				t.Fatalf("%+v %s", got, w.Body)
			}
		})
	}
}

func TestTypedRequestHeaders(t *testing.T) {
	type input struct {
		Accept string `header:"Accept"`
		Token  string `header:"authorization,required"`
		Type   string `header:"Content-Type"`
		Body   struct {
			ID int `json:"id"`
		} `body:"json"`
	}
	api := routes.NewBlueprint()
	api.Post("/", "", func(_ context.Context, req input) (struct{}, error) {
		if req.Accept != "text/plain" || req.Token != "Bearer test" || req.Type != "application/json" || req.Body.ID != 42 {
			t.Fatalf("unexpected input: %+v", req)
		}
		return struct{}{}, nil
	})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":42}`))
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	list := api.Routes()
	// Editing the documented parameters must not change the registered bindings.
	// 修改文档中的参数不能改变已注册的绑定。
	list[0].Parameters[1].Name = "X-Token"
	mustHandler(t, list).ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

func TestBindingErrorMapping(t *testing.T) {
	child := routes.NewBlueprint(routes.DefaultMiddleware(middleware.LimitBody(8)))
	child.Put("/{tenant}/{id}", "", func(context.Context, updateRequest) (struct{}, error) {
		t.Fatal("handler called after binding failed")
		return struct{}{}, nil
	})
	custom := child.RoutesAt("/custom")
	routes.MapBindingError(func(_ *http.Request, f routes.BindingError) error {
		if f.Kind == routes.InvalidParameter && f.Source == routes.SourcePath && f.Name == "id" && errors.Is(f, strconv.ErrRange) {
			return routes.Error(422, "invalid_id", "check the ID")
		}
		if f.Kind == routes.InvalidJSON && f.Source == routes.SourceBody && errors.Is(f, decoder.ErrInvalidJSON) {
			return routes.Error(422, "bad_body", "check the body")
		}
		return nil
	})(&custom[0])

	api := routes.NewBlueprint(routes.DefaultBindingErrorMapper(func(_ *http.Request, f routes.BindingError) error {
		if f.Source == routes.SourcePath && !errors.Is(f, strconv.ErrSyntax) {
			t.Errorf("lost conversion error: %v", f.Err)
		}
		if f.Kind == routes.InvalidQuery {
			return nil
		}
		return routes.Error(422, string(f.Kind), string(f.Source)+"."+f.Name)
	}))
	api.Include("/api", child)
	api.Add(custom...)
	h := mustHandler(t, append(api.Routes(), child.Routes()...))
	for _, tc := range []struct {
		path, trace, media, body string
		status                   int
		want                     string
		wantRead                 bool
	}{
		{"/api/t/bad", "", "text/plain", "{", 422, `{"code":"invalid_parameter","message":"path.id"}`, false},
		{"/api/t/bad?page=%xx", "", "", "", 400, `{"code":"invalid_query","message":"invalid query string"}`, false},
		{"/api/t/1?page=1&page=2", "", "", "", 422, `{"code":"repeated_parameter","message":"query.page"}`, false},
		{"/api/t/1", "", "", "", 422, `{"code":"missing_parameter","message":"header.X-Trace"}`, false},
		{"/t/bad", "", "", "", 400, `{"code":"invalid_parameter","message":"invalid path parameter: id"}`, false},
		{"/custom/t/bad", "", "", "", 400, `{"code":"invalid_parameter","message":"invalid path parameter: id"}`, false},
		{"/custom/t/0", "req", "application/json", "{", 422, `{"code":"invalid_id","message":"check the ID"}`, false},
		{"/custom/t/1", "req", "application/json", "{", 422, `{"code":"bad_body","message":"check the body"}`, true},
		{"/custom/t/1", "req", "text/plain", `{"name":"x"}`, 415, `{"code":"unsupported_media_type","message":"content-type must be application/json"}`, false},
		{"/custom/t/1", "req", "application/json", `{"name":"x"}`, 413, `{"code":"body_too_large","message":"request body too large"}`, true},
	} {
		body := strings.NewReader(tc.body)
		r := httptest.NewRequest("PUT", tc.path, body)
		r.Header.Set("Content-Type", tc.media)
		if tc.trace != "" {
			r.Header.Set("X-Trace", tc.trace)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if read := body.Len() < len(tc.body); read != tc.wantRead {
			t.Errorf("%s: body read = %t, want %t", tc.path, read, tc.wantRead)
		}
		if w.Code != tc.status || w.Body.String() != tc.want {
			t.Errorf("%s: got %d %s, want %d %s", tc.path, w.Code, w.Body, tc.status, tc.want)
		}
	}
}

func TestTypedHandlerErrors(t *testing.T) {
	type problem struct {
		Detail string `json:"detail"`
		Result int    `json:"result"`
	}
	for _, tc := range []struct {
		err    error
		status int
		body   string
	}{
		{routes.Error(http.StatusBadRequest, "invalid_id", "invalid ID"), 400, `{"code":"invalid_id","message":"invalid ID"}`},
		{fmt.Errorf("private details: %w", routes.Error(http.StatusNotFound, "not_found", "item not found")), 404, `{"code":"not_found","message":"item not found"}`},
		{routes.Error(http.StatusServiceUnavailable, "busy", "try later"), 503, `{"code":"busy","message":"try later"}`},
		{fmt.Errorf("private: %w", routes.JSONError(409, problem{"duplicate", 7})), 409, `{"detail":"duplicate","result":7}`},
		{routes.JSONError(422, math.NaN()), 500, `{"code":"internal_error","message":"internal server error"}`},
		{routes.JSONError(399, "private"), 500, `{"code":"internal_error","message":"internal server error"}`},
		{errors.New("private details"), 500, `{"code":"internal_error","message":"internal server error"}`},
		{routes.Error(http.StatusOK, "bad_status", "private details"), 500, `{"code":"internal_error","message":"internal server error"}`},
	} {
		api := routes.NewBlueprint()
		api.Get("/", "", func(context.Context, struct{}) (string, error) { return "ignored", tc.err })
		h := mustHandler(t, api.Routes())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%v: got %d %s, want %d %s", tc.err, w.Code, w.Body, tc.status, tc.body)
		}
	}
}

type strictItem struct {
	ID    int             `json:"id"`
	Child *updateResponse `json:"child,omitempty"`
}

func (v *strictItem) UnmarshalJSON(data []byte) error {
	type plain strictItem
	return json.Unmarshal(data, (*plain)(v), json.RejectUnknownMembers(true))
}

func TestJSONBodySchemas(t *testing.T) {
	type tags []string
	type item struct {
		Tags   tags            `json:"tags"`
		Nested strictItem      `json:"nested"`
		Direct *updateResponse `json:"direct,omitempty"`
	}
	api := routes.NewBlueprint()
	ref := routes.SchemaOf[item]("")
	api.Post("/items", "", func(_ context.Context, v item) (item, error) { return v, nil }, routes.OperationID("items"),
		routes.Body(routes.RequestBody{Required: true, Content: routes.Content{"application/json": ref, "application/json; charset=utf-8": ref}}),
		routes.JSONResponse(201, "Tags", routes.SchemaOf[tags]("TagList")))
	api.Post("/custom", "", func(_ context.Context, v strictItem) (strictItem, error) { return v, nil }, routes.OperationID("custom"))
	type metadata struct {
		Extra map[string]string `json:",embed"`
	}
	api.Post("/metadata", "", func(_ context.Context, v metadata) (metadata, error) { return v, nil }, routes.OperationID("metadata"),
		routes.StrictJSON(true), routes.JSONResponse(201, "Labels", routes.SchemaOf[map[string]string]("Labels")))
	doc := generateTypedOpenAPI(t, api.Routes())
	meta := doc.Paths.Value("/metadata").Post
	for _, fallback := range []*openapi3.SchemaRef{
		meta.RequestBody.Value.Content["application/json"].Schema,
		meta.Responses.Status(200).Value.Content["application/json"].Schema,
	} {
		if fallback.Value.VisitJSON(map[string]any{"color": "red"}) != nil || fallback.Value.VisitJSON(map[string]any{"color": 3.0}) == nil {
			t.Error("embedded map lost its value schema")
		}
	}
	op := doc.Paths.Value("/items").Post
	for media, body := range op.RequestBody.Value.Content {
		s := body.Schema.Value
		if s.VisitJSON(map[string]any{"tags": []any{"one"}, "nested": map[string]any{"id": 1.0}, "extra": true}) != nil {
			t.Errorf("%s rejects unknown fields", media)
		}
		if s.Properties["tags"].Ref != "#/components/schemas/TagList" {
			t.Errorf("%s split identical array: %s", media, s.Properties["tags"].Ref)
		}
		if s.Properties["nested"].Value.VisitJSON(map[string]any{"id": 1.0, "extra": true}) == nil {
			t.Errorf("%s changed nested custom decoder schema", media)
		}
		child := map[string]any{"id": 1.0, "name": "a", "other": true}
		if s.Properties["direct"].Value.VisitJSON(child) != nil || s.Properties["nested"].Value.Properties["child"].Value.VisitJSON(child) == nil {
			t.Errorf("%s mixed nested policies", media)
		}
	}
	custom := doc.Paths.Value("/custom").Post.RequestBody.Value.Content["application/json"].Schema
	if custom.Value.VisitJSON(map[string]any{"id": 1.0, "extra": true}) == nil {
		t.Error("changed custom decoder schema")
	}
	shared := routes.SchemaOf[item]("Item")
	list := api.Routes()
	routes.JSONBody(shared, true)(&list[0])
	routes.JSONResponse(200, "Item", shared)(&list[0])
	_, err := openapi.Generate(list, openapi.Options{Title: "Test", Version: "1"})
	if err == nil || !strings.Contains(err.Error(), "Item") || !strings.Contains(err.Error(), "distinct") {
		t.Fatalf("expected advice for incompatible explicit schemas, got %v", err)
	}
}

func TestStrictJSON(t *testing.T) {
	type payload struct {
		Item updateResponse `json:"item"`
	}
	echo := func(_ context.Context, req payload) (payload, error) { return req, nil }
	child := routes.NewBlueprint()
	child.Post("/strict", "", echo, routes.OperationID("strict"))
	child.Post("/loose", "", echo, routes.OperationID("loose"), routes.StrictJSON(false))
	api := routes.NewBlueprint(routes.DefaultStrictJSON(true))
	api.Include("/api", child)
	mixed := routes.NewBlueprint()
	mixed.Post("/mixed", "", func(context.Context, struct {
		Filter string     `query:"filter"`
		Body   updateBody `body:"json"`
	}) (struct{}, error) {
		return struct{}{}, nil
	}, routes.OperationID("mixed"), routes.MapBindingError(func(_ *http.Request, e routes.BindingError) error {
		if e.Kind == routes.InvalidJSON && e.Source == routes.SourceBody && errors.Is(e, decoder.ErrInvalidJSON) {
			return routes.JSONError(422, struct {
				Detail string `json:"detail"`
			}{"invalid body"})
		}
		return nil
	}))
	api.Add(mixed.Routes()...)
	list := api.Routes()
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	routes.StrictJSON(false)(&list[0])
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/api/strict", `{"item":{"name":"ok"}}`, 200},
		{"/api/strict", `{"Item":{}}`, 400},
		{"/api/strict", `{"item":{"unknown":1}}`, 400},
		{"/api/loose", `{"Item":{},"item":{"unknown":1}}`, 200},
		{"/mixed", `{"filter":"body"}`, 422},
	} {
		r := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || tc.status == 422 && w.Body.String() != `{"detail":"invalid body"}` {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/api/strict", "/api/loose"} {
		op := doc.Paths.Value(path).Post
		req := op.RequestBody.Value.Content["application/json"].Schema.Value
		res := op.Responses.Status(200).Value.Content["application/json"].Schema.Value
		for _, input := range []map[string]any{
			{"item": map[string]any{"id": 1.0, "name": "item"}, "extra": true},
			{"item": map[string]any{"id": 1.0, "name": "item", "extra": true}},
		} {
			if (req.VisitJSON(input) == nil) != (path == "/api/loose") || res.VisitJSON(input) == nil {
				t.Fatalf("%s: unexpected schema for %v", path, input)
			}
		}
	}
}

func TestPointerParameters(t *testing.T) {
	type count uint8
	type filters struct {
		Enabled *bool      `query:"enabled"`
		Text    *string    `query:"text"`
		Limit   *count     `query:"limit" min:"1" max:"10" default:"3"`
		Trace   *uuid.UUID `header:"X-Trace,required"`
	}
	api := routes.NewBlueprint()
	api.Get("/audit", "", func(_ context.Context, r filters) (string, error) {
		if r.Trace == nil || *r.Trace != (uuid.UUID{}) || r.Limit == nil {
			t.Fatal("missing bound value")
		}
		limit := *r.Limit
		*r.Limit = 9
		if r.Enabled == nil && r.Text == nil {
			return fmt.Sprintf("absent %d", limit), nil
		}
		if r.Enabled == nil || r.Text == nil || *r.Text != "" {
			t.Fatal("lost explicit empty value")
		}
		return fmt.Sprintf("%t %d", *r.Enabled, limit), nil
	}, routes.OperationID("audit"))
	list := api.Routes()
	h := mustHandler(t, list)
	for _, tc := range []struct{ query, want string }{
		{"", `"absent 3"`}, {"?enabled=false&text=", `"false 3"`}, {"?enabled=true&text=&limit=10", `"true 10"`},
		{"?enabled=z", ""}, {"?enabled=true&enabled=false", ""}, {"?limit=0", ""}, {"?limit=11", ""},
	} {
		r := httptest.NewRequest("GET", "/audit"+tc.query, nil)
		r.Header.Set("X-Trace", "00000000-0000-0000-0000-000000000000")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if tc.want == "" && w.Code != 400 || tc.want != "" && (w.Code != 200 || w.Body.String() != tc.want) {
			t.Errorf("%s: %d %s", tc.query, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/audit", nil))
	if w.Code != 400 {
		t.Fatal("missing required pointer accepted")
	}
	p := generateTypedOpenAPI(t, list).Paths.Value("/audit").Get.Parameters
	if p[0].Value.Required || !p[0].Value.Schema.Value.Type.Is("boolean") || p[0].Value.Schema.Value.VisitJSON(nil) == nil ||
		!p[3].Value.Required || p[3].Value.Schema.Value.Format != "uuid" || p[2].Value.Schema.Value.VisitJSON(11.0) == nil {
		t.Fatal("unexpected pointer parameter contract")
	}
}

func TestTypedInputs(t *testing.T) {
	type hostRequest struct {
		Host string `header:"host,required"`
	}
	type lookup struct {
		Key    uuid.UUID `path:"key"`
		Active bool      `query:"active"`
	}
	type Base struct {
		Extra map[string]time.Duration `json:",embed"`
	}
	type metadata struct {
		Base  `json:",embed"`
		Extra map[string]string `json:",embed"`
	}
	api := routes.NewBlueprint()
	api.Get("/metadata", "", func(context.Context, struct{}) (decodeOnly, error) {
		return decodeOnly{Name: "kit"}, nil
	})
	api.Post("/metadata", "", func(_ context.Context, req metadata) (metadata, error) { return req, nil })
	api.Get("/host", "", func(_ context.Context, req hostRequest) (string, error) { return req.Host, nil })
	api.Get("/items/{key}", "", func(ctx context.Context, q lookup) (bool, error) { return q.Key != uuid.Nil() && q.Active, nil })
	api.Post("/items", "", func(_ context.Context, q updateResponse) (updateResponse, error) { return q, nil })
	h := mustHandler(t, api.Routes())
	for _, tc := range []struct {
		method, path, body, want string
		status                   int
	}{
		{"GET", "/metadata", "", `{"Extra":"kit"}`, 200},
		{"POST", "/metadata", `{"color":"red"}`, `{"color":"red"}`, 200},
		{"GET", "https://tenant.example/host", "", `"tenant.example"`, 200},
		{"POST", "/items", `{"id":5,"name":"test"}`, `{"id":5,"name":"test"}`, 200},
		{"POST", "/items", "", `{"code":"invalid_json","message":"invalid json"}`, 400},
		{"POST", "/items", "null", `{"code":"invalid_json","message":"invalid json"}`, 400},
		{"GET", "/items/" + uuid.New().String() + "?active=true", "", "true", 200},
		{"GET", "/items/not-a-uuid", "", "", 400},
		{"GET", "/items/" + uuid.New().String() + "?active=bad", "", "", 400},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(w, r)
		if w.Code != tc.status || tc.want != "" && w.Body.String() != tc.want {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestTypedHead(t *testing.T) {
	type query struct {
		Invalid bool `query:"invalid"`
	}
	api := routes.NewBlueprint()
	api.Handle(http.MethodHead, "/items", "", func(ctx context.Context, q query) (float64, error) {
		routes.HTTP(ctx).SetCookie(&http.Cookie{Name: "session", Value: "ok"})
		if q.Invalid {
			return math.NaN(), nil
		}
		return 42, nil
	}, routes.EmptyResponse(200, "Metadata"), routes.OperationID("headItems"),
		routes.Respond("404", routes.Response{
			Description: "Item not found",
			Content:     routes.Content{"application/json": routes.SchemaOf[response.ErrorResponse]("")},
			Headers:     map[string]routes.Header{"X-Trace": {Schema: routes.SchemaOf[string]("")}},
		}),
	)
	list := api.Routes()
	doc := generateTypedOpenAPI(t, list)
	responses := doc.Paths.Value("/items").Head.Responses
	for _, code := range []string{"200", "400", "404", "500", "4XX", "5XX"} {
		if res := responses.Value(code); res == nil || len(res.Value.Content) != 0 {
			t.Fatalf("expected a bodyless HEAD response for %s", code)
		}
	}
	if missing := responses.Status(404).Value; *missing.Description != "Item not found" || missing.Headers["X-Trace"] == nil {
		t.Fatal("HEAD lost the error description or headers")
	}
	h := mustHandler(t, list)
	server := httptest.NewServer(h)
	defer server.Close()
	res, err := server.Client().Head(server.URL + "/items")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || len(body) != 0 || res.StatusCode != 200 || res.ContentLength != 2 ||
		res.Header.Get("Content-Type") != "application/json; charset=utf-8" || res.Header.Get("Set-Cookie") != "session=ok" {
		t.Fatalf("HEAD: %d %v body=%q err=%v", res.StatusCode, res.Header, body, err)
	}
	failed, err := server.Client().Head(server.URL + "/items?invalid=true")
	if err != nil {
		t.Fatal(err)
	}
	defer failed.Body.Close()
	if failed.StatusCode != 500 || failed.Header.Get("Set-Cookie") != "" {
		t.Fatalf("HEAD encoding failure: %d %v", failed.StatusCode, failed.Header)
	}
}

func TestEditedResponseContracts(t *testing.T) {
	shared := map[string]routes.Response{
		"200": {Description: "Item", Content: routes.Content{"application/json": routes.SchemaOf[string]("")}},
	}
	responses := func(r *routes.Route) { r.Responses = shared }
	item := func(context.Context, struct{}) (string, error) { return "kit", nil }
	api := routes.NewBlueprint()
	api.Handle(http.MethodHead, "/item", "", item, responses, routes.SuccessStatus(299), routes.OperationID("headItem"))
	api.Get("/item", "", item, responses, routes.OperationID("getItem"))

	list := api.Routes()
	routes.JSONResponse(404, "Missing", routes.SchemaOf[string](""))(&list[0])
	path := generateTypedOpenAPI(t, list).Paths.Value("/item")
	if len(path.Head.Responses.Status(404).Value.Content) != 0 {
		t.Fatal("HEAD gained a body after adding a response to a route copy")
	}
	if head := path.Head.Responses.Status(299); head == nil || *head.Value.Description != "Success" || len(head.Value.Content) != 0 {
		t.Fatal("HEAD 299 must document success without a body")
	}
	if len(shared) != 1 || path.Get.Responses.Status(200).Value.Content["application/json"] == nil {
		t.Fatal("HEAD modified the shared GET responses")
	}
	routes.EmptyResponse(200, "Empty")(&list[1])
	if _, err := routes.NewHandler(list, routes.HandlerOptions{}); err == nil {
		t.Fatal("mounted an empty default response for a string result")
	}
	if _, err := openapi.Generate(list, openapi.Options{Title: "API", Version: "1"}); err == nil {
		t.Fatal("documented an empty default response for a string result")
	}
}

func TestSuccessStatus(t *testing.T) {
	api := routes.NewBlueprint()
	create := func(context.Context, struct{}) (updateResponse, error) {
		return updateResponse{ID: 42, Name: "kit"}, nil
	}
	clone := func(r *routes.Route) { *r = r.Clone() }
	api.Post("/items", "", create, clone, routes.SuccessStatus(201), routes.OperationID("create"))
	copied := api.Routes()[0]
	copied.Path, copied.OperationID = "/copy", "copy"
	routes.SuccessStatus(202)(&copied)
	api.Add(copied)
	api.Post("/queue", "", create, routes.OperationID("queue"),
		routes.JSONResponse(202, "Queued", routes.SchemaOf[updateResponse]("")),
		routes.EmptyResponse(204, "No updates"), routes.SuccessStatus(202))
	api.Post("/ping", "", noContent, routes.SuccessStatus(200), clone, routes.OperationID("ping"))

	list := api.Routes()
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/items", 201, `{"id":42,"name":"kit"}`},
		{"/copy", 202, `{"id":42,"name":"kit"}`},
		{"/queue", 202, `{"id":42,"name":"kit"}`},
		{"/ping", 200, "{}"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body)
		}
		responses := doc.Paths.Value(tc.path).Post.Responses
		success := responses.Status(tc.status)
		if success == nil || tc.status != 200 && responses.Status(200) != nil {
			t.Fatalf("%s: expected success status %d", tc.path, tc.status)
		}
		content := success.Value.Content["application/json"]
		if content == nil || tc.path != "/ping" && content.Schema.Value.Properties["id"] == nil {
			t.Errorf("%s: missing result schema", tc.path)
		}
	}
	if doc.Paths.Value("/copy").Post.Responses.Status(201) != nil || doc.Paths.Value("/ping").Post.Responses.Status(204) != nil {
		t.Fatal("replaced success status still present")
	}
	queued := doc.Paths.Value("/queue").Post.Responses
	if *queued.Status(202).Value.Description != "Queued" || len(queued.Status(204).Value.Content) != 0 {
		t.Fatal("inference changed explicit responses")
	}
}

func TestDynamicStatus(t *testing.T) {
	type target struct {
		ID int64 `path:"id"`
	}
	api := routes.NewBlueprint()
	api.Put("/{id}", "", func(ctx context.Context, req target) (updateResponse, error) {
		switch req.ID {
		case 7:
			routes.HTTP(ctx).SetStatus(409)
		case 8:
			routes.HTTP(ctx).SetStatus(204)
		}
		return updateResponse{ID: req.ID, Name: "kit"}, nil
	}, routes.OperationID("update"),
		routes.JSONResponse(409, "Current item", routes.SchemaOf[updateResponse]("")),
		routes.EmptyResponse(204, "No changes"))
	api.Delete("/{id}", "", func(ctx context.Context, req target) (struct{}, error) {
		h := routes.HTTP(ctx)
		h.SetCookie(&http.Cookie{Name: "session", MaxAge: -1})
		switch req.ID {
		case 7:
			return struct{}{}, routes.Error(404, "not_found", "item not found")
		case 8:
			h.SetStatus(200)
		}
		return struct{}{}, nil
	}, routes.OperationID("remove"))

	list := api.Routes()
	h := mustHandler(t, list)
	for _, tc := range []struct {
		method, path string
		status       int
		body, cookie string
	}{
		{"PUT", "/42", 200, `{"id":42,"name":"kit"}`, ""},
		{"PUT", "/7", 409, `{"id":7,"name":"kit"}`, ""},
		{"PUT", "/8", 204, "", ""},
		{"DELETE", "/42", 204, "", "session=; Max-Age=0"},
		{"DELETE", "/7", 404, `{"code":"not_found","message":"item not found"}`, ""},
		{"DELETE", "/8", 200, "{}", "session=; Max-Age=0"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Set-Cookie") != tc.cookie {
			t.Errorf("%s %s: %d %q %v", tc.method, tc.path, w.Code, w.Body, w.Header())
		}
		if tc.status == 204 && w.Header().Get("Content-Type") != "" {
			t.Errorf("unexpected content type for 204: %s", w.Header().Get("Content-Type"))
		}
	}
	path := generateTypedOpenAPI(t, list).Paths.Value("/{id}")
	updated, deleted := path.Put.Responses, path.Delete.Responses
	if len(updated.Status(204).Value.Content) != 0 || updated.Status(409).Value.Content["application/json"].Schema.Value.Properties["id"] == nil {
		t.Fatal("expected an empty 204 and the current item for 409")
	}
	if deleted.Status(200) != nil || deleted.Status(204) == nil || len(deleted.Status(204).Value.Content) != 0 {
		t.Fatal("only the default 204 should be inferred")
	}
}

type customRequest struct {
	ID   int    `query:"id"`
	Name string `json:"name"`
}

func (*customRequest) UnmarshalJSON([]byte) error { return errors.New("rejected") }

type decodeOnly struct {
	Extra map[string]any `json:",embed"`
	Name  string         `json:"Extra"`
}

func (*decodeOnly) UnmarshalJSON([]byte) error { panic("unexpected decoder call") }

func rejectRequest[T any](t *testing.T) {
	t.Helper()
	defer func() {
		if msg, ok := recover().(string); !ok || !strings.HasPrefix(msg, "routes: POST /:") {
			t.Fatalf("expected a registration error for %T, got %q", *new(T), msg)
		}
	}()
	routes.NewBlueprint().Post("/", "", func(context.Context, T) (int, error) { return 0, nil })
}

func TestTypedDeclarations(t *testing.T) {
	api := routes.NewBlueprint()
	type duplicate struct {
		Name  string `json:",omitempty"`
		Alias string `json:"Name"`
	}
	type metadata struct {
		Owner string `header:"X-Owner,required"`
	}
	type embedded struct {
		metadata
		Name string `json:"name"`
	}
	type timeout struct {
		Timeout time.Duration `json:"timeout"`
	}
	rejectRequest[int](t)
	rejectRequest[struct {
		ID *int `path:"id"`
	}](t)
	rejectRequest[struct {
		Flag **bool `query:"flag"`
	}](t)
	rejectRequest[struct {
		Page *int `query:"page" min:"1" default:"0"`
	}](t)
	rejectRequest[struct {
		ID int `path:"id" query:"id"`
	}](t)
	rejectRequest[struct {
		Page uint8 `query:"page" default:"-1"`
	}](t)
	rejectRequest[struct {
		Page uint8 `query:"page" min:"1" default:"0"`
	}](t)
	rejectRequest[struct {
		Scale float64 `header:"Scale" min:"0.5" max:"0"`
	}](t)
	rejectRequest[struct {
		Size int8 `header:"Size" min:"128"`
	}](t)
	rejectRequest[struct {
		Name string `query:"name" min:"1"`
	}](t)
	rejectRequest[struct {
		ID int `json:"id" min:"1"`
	}](t)
	rejectRequest[struct {
		Body int `body:"json,optional"`
	}](t)
	rejectRequest[struct {
		Body **int `body:"json,optional"`
	}](t)
	rejectRequest[struct {
		Body int `body:"json,unknown"`
	}](t)
	rejectRequest[struct {
		Body string `body:"json" query:"body"`
	}](t)
	rejectRequest[struct {
		Body int    `body:"json"`
		Name string `json:"name"`
	}](t)
	rejectRequest[struct {
		ID   int        `path:"id"`
		Body updateBody `json:",embed"`
	}](t)
	rejectRequest[struct {
		Name  string `json:"name"`
		Trace string `header:"X-Trace"`
	}](t)
	rejectRequest[struct {
		First  int `body:"json"`
		Second int `body:"json"`
	}](t)
	rejectRequest[duplicate](t)
	rejectRequest[struct {
		Items []duplicate `json:"items"`
	}](t)
	mustPanic(t, func() {
		api.Get("/", "", func(context.Context, struct{}) (duplicate, error) { return duplicate{}, nil })
	})
	rejectRequest[embedded](t)
	rejectRequest[customRequest](t)
	rejectRequest[struct {
		Trace string `header:"X Trace,required"`
	}](t)
	rejectRequest[struct {
		owner string `header:"X-Owner,required"`
	}](t)
	rejectRequest[timeout](t)
	rejectRequest[struct {
		Extra map[string]time.Duration `json:",embed"`
		Name  string                   `json:"Extra"`
	}](t)
	mustPanic(t, func() {
		api.Get("/", "", func(context.Context, struct{}) ([]timeout, error) { return nil, nil })
	})
	var empty func(context.Context, struct{}) (int, error)
	mustPanic(t, func() { api.Delete("/", "", empty) })
	for _, status := range []int{103, 204, 205, 304} {
		mustPanic(t, func() {
			api.Get("/", "", noContent,
				routes.SuccessStatus(201), routes.JSONResponse(status, "Invalid body", routes.SchemaOf[string]("")))
		})
	}
	mustPanic(t, func() {
		api.Get("/", "", func(context.Context, struct{}) (string, error) { return "ok", nil },
			routes.EmptyResponse(200, "Empty"))
	})
	for _, status := range []int{199, 204, 205, 300} {
		mustPanic(t, func() {
			api.Post("/", "", func(context.Context, struct{}) (int, error) { return 1, nil }, routes.SuccessStatus(status))
		})
	}
	mustPanic(t, func() { routes.SuccessStatus(201)(&routes.Route{Handler: http.NotFoundHandler()}) })
	mustPanic(t, func() { routes.NewBlueprint(routes.DefaultJSONOptions(decoder.JSONOptions{MaxDepth: -1})) })
	mustPanic(t, func() { api.Post("/", "", noContent, routes.JSONOptions(decoder.JSONOptions{MaxKeyLength: -1})) })
	api.Patch("/items/{id}", "", func(context.Context, updateRequest) (int, error) { return 0, nil })
	if _, err := routes.NewHandler(api.RoutesAt("/{extra}/{tenant}"), routes.HandlerOptions{}); err != nil {
		t.Fatalf("unbound prefix: %v", err)
	}
	for _, prefix := range []string{"", "/{id}", "/{wrong}"} {
		if _, err := routes.NewHandler(api.RoutesAt(prefix), routes.HandlerOptions{}); err == nil {
			t.Fatalf("accepted %q", prefix)
		}
	}
}

func generateTypedOpenAPI(t *testing.T, list []routes.Route) *openapi3.T {
	t.Helper()
	raw, err := openapi.Generate(list, openapi.Options{Title: "Items", Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(raw)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestTypedEmbeddedFields(t *testing.T) {
	type Timing struct {
		Span time.Duration `json:"duration"`
	}
	type Details struct {
		Label *string `json:"label"`
	}
	type Internal struct {
		Note *string `json:"note"`
	}
	type result struct {
		Timing
		Details  `json:"details"`
		Internal `json:"-"`
		Duration int64  `json:"duration"`
		Text     string `json:"label"`
		NoteText string `json:"note"`
	}
	api := routes.NewBlueprint()
	api.Get("/", "", func(context.Context, struct{}) (result, error) {
		return result{Duration: 250, Text: "item", NoteText: "public"}, nil
	}, routes.OperationID("item"))
	list := api.Routes()
	h := mustHandler(t, list)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["duration"] != 250.0 {
		t.Fatalf("unexpected response: %s", w.Body)
	}
	doc := generateTypedOpenAPI(t, list)
	schema := doc.Paths.Value("/").Get.Responses.Status(200).Value.Content["application/json"].Schema.Value
	if err := schema.VisitJSON(body); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"label", "note"} {
		if schema.Properties[name].Value.VisitJSON(nil) == nil {
			t.Errorf("outer %s accepts null", name)
		}
	}
}

func TestTypedPointerResponses(t *testing.T) {
	type user struct {
		Name *string `json:"name"`
	}
	api := routes.NewBlueprint()
	api.Get("/user", "", func(context.Context, struct{}) (user, error) { return user{}, nil }, routes.OperationID("user"))
	api.Get("/lookup", "", func(context.Context, struct{}) (*user, error) { return nil, nil }, routes.OperationID("lookup"))
	list := api.Routes()
	doc := generateTypedOpenAPI(t, list)
	h := mustHandler(t, list)
	for _, path := range []string{"/user", "/lookup"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var body any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		schema := doc.Paths.Value(path).Get.Responses.Status(200).Value.Content["application/json"].Schema.Value
		if err := schema.VisitJSON(body); err != nil {
			t.Fatalf("%s: %s: %v", path, w.Body, err)
		}
		if schema.VisitJSON(map[string]any{"name": 1.0}) == nil || schema.VisitJSON(map[string]any{"name": "Alice"}) != nil {
			t.Fatalf("%s: lost string constraint", path)
		}
		if path == "/user" && (schema.VisitJSON(nil) == nil || schema.VisitJSON(map[string]any{}) == nil) {
			t.Fatal("pointer use relaxed the shared component")
		}
	}
}

type pageOffset int64

func (pageOffset) JSONSchemaExtend(s *jsonschema.Schema) { s.Minimum = "1" }

func TestTypedOpenAPI(t *testing.T) {
	api := routes.NewBlueprint()
	api.Put("/items/{id}", "", func(context.Context, updateRequest) (updateResponse, error) { return updateResponse{}, nil }, routes.OperationID("update"))
	type lookup struct {
		Tenant string     `path:"tenant"`
		Key    uuid.UUID  `path:"key"`
		Offset pageOffset `query:"offset" max:"0"`
	}
	api.Get("/lookup/{key}", "", func(context.Context, lookup) (bool, error) { return true, nil },
		routes.OperationID("lookup"),
		routes.JSONResponse(http.StatusNotFound, "Item not found", routes.SchemaOf[response.ErrorResponse]("")),
	)
	list := api.RoutesAt("/tenants/{tenant}")
	doc := generateTypedOpenAPI(t, list)
	op := doc.Paths.Value(list[0].Path).Put
	p := op.Parameters
	if len(p) != 4 || p[0].Value.Name != "id" || !p[0].Value.Schema.Value.Type.Is("integer") ||
		p[1].Value.Name != "tenant" || !p[1].Value.Required ||
		p[2].Value.In != "query" || p[2].Value.Required ||
		p[3].Value.In != "header" || !p[3].Value.Required {
		t.Fatalf("unexpected parameters: %+v", p)
	}
	body := op.RequestBody.Value.Content["application/json"].Schema.Value.Properties
	reply := op.Responses.Status(200).Value.Content["application/json"].Schema.Value.Properties
	if len(body) != 1 || body["name"] == nil || reply["id"] == nil || reply["name"] == nil {
		t.Fatalf("unexpected body or response fields: %v, %v", body, reply)
	}
	for _, status := range []string{"400", "413", "415", "500", "4XX", "5XX"} {
		res := op.Responses.Value(status)
		if res == nil {
			t.Fatalf("missing response %s", status)
		}
		fields := res.Value.Content["application/json"].Schema.Value.Properties
		if fields["code"] == nil || fields["message"] == nil {
			t.Fatalf("unexpected error schema for %s: %v", status, fields)
		}
	}
	get := doc.Paths.Value(list[1].Path).Get
	id, offset := p[0].Value.Schema.Value, get.Parameters[2].Value.Schema.Value
	if id.Min == nil || *id.Min != 1 || id.Max != nil {
		t.Fatal("id must have only a minimum of 1")
	}
	if offset.Max == nil || *offset.Max != 0 || offset.VisitJSON(-1.0) != nil {
		t.Fatal("offset must accept negative values despite its JSON minimum")
	}
	if get.Responses.Value("4XX") == nil || *get.Responses.Status(404).Value.Description != "Item not found" {
		t.Fatalf("unexpected explicit or range response: %v", get.Responses)
	}
	key := get.Parameters[1].Value.Schema.Value
	if !key.Type.Is("string") || key.Format != "uuid" {
		t.Fatalf("unexpected UUID schema: %+v", key)
	}
}

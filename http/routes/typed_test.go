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
)

type updateRequest struct {
	ID     int64  `path:"id"`
	Tenant string `path:"tenant"`
	Page   uint8  `query:"page" default:"3"`
	Trace  string `header:"X-Trace,required"`
	Name   string `json:"name"`
}

type updateResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func TestTypedRequest(t *testing.T) {
	type key struct{}
	var calls int
	var got updateRequest
	update := func(ctx context.Context, req updateRequest) (updateResponse, error) {
		calls++
		if ctx.Value(key{}) != "ready" {
			t.Fatal("missing middleware context")
		}
		got = req
		if req.Name == "fail" {
			return updateResponse{}, errors.New("private details")
		}
		return updateResponse{ID: req.ID, Name: req.Name}, nil
	}
	child := routes.NewBlueprint(routes.DefaultAuth(routes.AuthRequired))
	child.Put("/items/{id:[0-9]+}", "Update item", update, routes.OperationID("updateItem"), routes.Use(middleware.LimitBody(128)))
	parent := routes.NewBlueprintLegacy(routes.DefaultMiddleware(func(next http.Handler) http.Handler {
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
	h, err := routes.NewHandler(parent.Routes(), routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const target = "/tenants/acme/items/42"
	for _, tc := range []struct {
		name, query, body, contentType, trace string
		status                                int
		page                                  uint8
	}{
		{"defaults", "", `{"name":"ok","ID":9,"Page":8,"Tenant":"client"}`, "application/json", "req", 200, 3},
		{"present zero", "?page=0", `{"name":"ok"}`, "application/json; charset=utf-8", "req", 200, 0},
		{"overflow", "?page=256", "{}", "application/json", "req", 400, 0},
		{"repeated", "?page=2&page=4", "{}", "application/json", "req", 400, 0},
		{"malformed", "?page=%xx", "{}", "application/json", "req", 400, 0},
		{"missing header", "", "{}", "application/json", "", 400, 0},
		{"missing body", "", "", "application/json", "req", 400, 0},
		{"missing body and content type", "", "", "", "req", 400, 0},
		{"null", "", "null", "application/json", "req", 400, 0},
		{"duplicate json", "", `{"name":"a","name":"b"}`, "application/json", "req", 400, 0},
		{"type mismatch", "", `{"name":1}`, "application/json", "req", 400, 0},
		{"content type", "", "{}", "text/plain", "req", 415, 0},
		{"limit", "", `{"name":"` + strings.Repeat("x", 128) + `"}`, "application/json", "req", 413, 0},
		{"auth before binding", "?page=bad", "{", "application/json", "deny", 401, 0},
		{"handler failure", "", `{"name":"fail"}`, "application/json", "req", 500, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			r := httptest.NewRequest("PUT", target+tc.query, body)
			if tc.contentType != "" {
				r.Header.Set("Content-Type", tc.contentType)
			}
			if tc.trace != "" {
				r.Header.Set("x-trace", tc.trace)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || strings.Contains(w.Body.String(), "private details") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tc.status == 200 {
				want := updateRequest{ID: 42, Tenant: "override", Page: tc.page, Trace: "req", Name: "ok"}
				if got != want || w.Body.String() != `{"id":42,"name":"ok"}` {
					t.Fatalf("%+v %s", got, w.Body)
				}
			}
			if tc.status == 200 || tc.status == 500 {
				before++
			}
			if calls != before {
				t.Fatalf("handler calls=%d want %d", calls, before)
			}
		})
	}
}

func TestBindingErrorMapping(t *testing.T) {
	child := routes.NewBlueprint(routes.DefaultMiddleware(middleware.LimitBody(8)))
	child.Put("/{tenant}/{id}", "", func(context.Context, updateRequest) (struct{}, error) {
		t.Fatal("handler called after binding failed")
		return struct{}{}, nil
	})
	custom := child.RoutesAt("/custom")
	routes.MapBindingError(func(_ *http.Request, f routes.BindingFailure) error {
		if f.Kind == routes.InvalidJSON && f.Source == routes.BindingJSON && errors.Is(f.Err, decoder.ErrInvalidJSON) {
			return routes.Error(422, "bad_body", "check the body")
		}
		return nil
	})(&custom[0])

	api := routes.NewBlueprint(routes.DefaultBindingErrorMapper(func(_ *http.Request, f routes.BindingFailure) error {
		if f.Source == routes.ParameterPath && !errors.Is(f.Err, strconv.ErrSyntax) {
			t.Errorf("lost conversion error: %v", f.Err)
		}
		if f.Kind == routes.InvalidQuery {
			return nil
		}
		return routes.Error(422, string(f.Kind), string(f.Source)+"."+f.Name)
	}))
	api.Include("/api", child)
	api.Add(custom...)
	h, err := routes.NewHandler(append(api.Routes(), child.Routes()...), routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, trace, media, body string
		status                   int
		want                     string
	}{
		{"/api/t/bad", "", "text/plain", "{", 422, `{"code":"invalid_parameter","message":"path.id"}`},
		{"/api/t/bad?page=%xx", "", "", "", 400, `{"code":"invalid_query","message":"invalid query string"}`},
		{"/api/t/1?page=1&page=2", "", "", "", 422, `{"code":"repeated_parameter","message":"query.page"}`},
		{"/api/t/1", "", "", "", 422, `{"code":"missing_parameter","message":"header.X-Trace"}`},
		{"/t/bad", "", "", "", 400, `{"code":"invalid_parameter","message":"invalid path parameter: id"}`},
		{"/custom/t/bad", "", "", "", 400, `{"code":"invalid_parameter","message":"invalid path parameter: id"}`},
		{"/custom/t/1", "req", "application/json", "{", 422, `{"code":"bad_body","message":"check the body"}`},
		{"/custom/t/1", "req", "text/plain", `{"name":"x"}`, 415, `{"code":"unsupported_media_type","message":"content-type must be application/json"}`},
		{"/custom/t/1", "req", "application/json", `{"name":"x"}`, 413, `{"code":"body_too_large","message":"request body too large"}`},
	} {
		r := httptest.NewRequest("PUT", tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.media)
		if tc.trace != "" {
			r.Header.Set("X-Trace", tc.trace)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Body.String() != tc.want {
			t.Errorf("%s: got %d %s, want %d %s", tc.path, w.Code, w.Body, tc.status, tc.want)
		}
	}
}

func TestTypedHandlerErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		body   string
	}{
		{routes.Error(http.StatusBadRequest, "invalid_id", "invalid ID"), 400, `{"code":"invalid_id","message":"invalid ID"}`},
		{fmt.Errorf("private details: %w", routes.Error(http.StatusNotFound, "not_found", "item not found")), 404, `{"code":"not_found","message":"item not found"}`},
		{routes.Error(http.StatusServiceUnavailable, "busy", "try later"), 503, `{"code":"busy","message":"try later"}`},
		{routes.Error(http.StatusOK, "bad_status", "private details"), 500, `{"code":"internal_error","message":"internal server error"}`},
	} {
		api := routes.NewBlueprint()
		api.Get("/", "", func(context.Context, struct{}) (string, error) { return "ignored", tc.err })
		h, err := routes.NewHandler(api.Routes(), routes.HandlerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%v: got %d %s, want %d %s", tc.err, w.Code, w.Body, tc.status, tc.body)
		}
	}
}

func TestTypedAndLegacyRoutes(t *testing.T) {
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
	legacy := routes.NewBlueprintLegacy()
	legacy.Get("/{value}", "", func(w http.ResponseWriter, r *http.Request, value string) { _, _ = w.Write([]byte(value)) })
	api := routes.NewBlueprint()
	api.Include("/raw", legacy)
	api.Get("/health", "", func(context.Context, struct{}) (string, error) { return "ok", nil })
	api.Get("/metadata", "", func(context.Context, struct{}) (decodeOnly, error) {
		return decodeOnly{Name: "kit"}, nil
	})
	api.Post("/metadata", "", func(_ context.Context, req metadata) (metadata, error) { return req, nil })
	api.Get("/host", "", func(_ context.Context, req hostRequest) (string, error) { return req.Host, nil })
	api.Get("/items/{key}", "", func(ctx context.Context, q lookup) (bool, error) { return q.Key != uuid.Nil() && q.Active, nil })
	api.Post("/items", "", func(_ context.Context, q updateResponse) (updateResponse, error) { return q, nil })
	h, err := routes.NewHandler(api.Routes(), routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, body, want string
		status                   int
	}{
		{"GET", "/raw/a%2Fb", "", "a%2Fb", 200},
		{"GET", "/health", "", `"ok"`, 200},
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
	h, err := routes.NewHandler(list, routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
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

func TestTypedHeadSharedResponses(t *testing.T) {
	shared := map[string]routes.Response{
		"200": {Description: "Item", Content: routes.Content{"application/json": routes.SchemaOf[string]("")}},
	}
	responses := func(r *routes.Route) { r.Responses = shared }
	item := func(context.Context, struct{}) (string, error) { return "kit", nil }
	api := routes.NewBlueprint()
	api.Handle(http.MethodHead, "/item", "", item, responses, routes.Status(299), routes.OperationID("headItem"))
	api.Get("/item", "", item, responses, routes.OperationID("getItem"))

	path := generateTypedOpenAPI(t, api.Routes()).Paths.Value("/item")
	if head := path.Head.Responses.Status(299); head == nil || *head.Value.Description != "Success" || len(head.Value.Content) != 0 {
		t.Fatal("HEAD 299 must document success without a body")
	}
	if len(shared) != 1 || path.Get.Responses.Status(200).Value.Content["application/json"] == nil {
		t.Fatal("HEAD modified the shared GET responses")
	}
}

func TestTypedResponseStatus(t *testing.T) {
	api := routes.NewBlueprint()
	create := func(context.Context, struct{}) (updateResponse, error) {
		return updateResponse{ID: 42, Name: "kit"}, nil
	}
	type target struct {
		ID int `path:"id"`
	}
	remove := func(_ context.Context, req target) (struct{}, error) {
		if req.ID != 42 {
			return struct{}{}, routes.Error(http.StatusNotFound, "not_found", "item not found")
		}
		return struct{}{}, nil
	}
	archive := func(_ context.Context, req target) (struct{}, error) {
		if req.ID != 42 {
			return struct{}{}, routes.Error(http.StatusConflict, "conflict", "already archived")
		}
		return struct{}{}, nil
	}
	ping := func(context.Context, struct{}) (struct{}, error) { return struct{}{}, nil }
	clone := func(r *routes.Route) { *r = r.Clone() }
	api.Post("/items", "", create, clone, routes.Status(http.StatusCreated), routes.OperationID("create"))
	copied := api.Routes()[0]
	copied.Path, copied.OperationID = "/copy", "copy"
	routes.Status(http.StatusAccepted)(&copied)
	api.Add(copied)
	api.Put("/items/{id}", "", func(ctx context.Context, req target) (updateResponse, error) {
		switch req.ID {
		case 7:
			routes.HTTP(ctx).SetStatus(http.StatusConflict)
		case 8:
			routes.HTTP(ctx).SetStatus(http.StatusNoContent)
		}
		return updateResponse{ID: int64(req.ID), Name: "kit"}, nil
	}, routes.OperationID("update"),
		routes.JSONResponse(409, "Current item", routes.SchemaOf[updateResponse]("")),
		routes.EmptyResponse(204, "No changes"))
	api.Delete("/items/{id}", "", remove, routes.Status(http.StatusNoContent), routes.OperationID("remove"))
	api.Post("/archive/{id}", "", archive, routes.OperationID("archive"))
	api.Post("/ping", "", ping, routes.OperationID("ping"))
	api.Post("/ping-json", "", ping, routes.Status(http.StatusOK), clone, routes.OperationID("pingJSON"))
	api.Post("/queue", "", create, routes.OperationID("queue"),
		routes.JSONResponse(http.StatusAccepted, "Queued", routes.SchemaOf[updateResponse]("")),
		routes.EmptyResponse(http.StatusNoContent, "No updates"),
		routes.Status(http.StatusAccepted),
	)
	list := api.Routes()
	h, err := routes.NewHandler(list, routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"POST", "/items", 201, `{"id":42,"name":"kit"}`},
		{"POST", "/copy", 202, `{"id":42,"name":"kit"}`},
		{"POST", "/queue", 202, `{"id":42,"name":"kit"}`},
		{"PUT", "/items/42", 200, `{"id":42,"name":"kit"}`},
		{"PUT", "/items/7", 409, `{"id":7,"name":"kit"}`},
		{"PUT", "/items/8", 204, ""},
		{"DELETE", "/items/42", 204, ""},
		{"DELETE", "/items/7", 404, `{"code":"not_found","message":"item not found"}`},
		{"POST", "/archive/42", 204, ""},
		{"POST", "/archive/7", 409, `{"code":"conflict","message":"already archived"}`},
		{"POST", "/ping", 204, ""},
		{"POST", "/ping-json", 200, "{}"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%s %s: got %d %q, want %d %q", tc.method, tc.path, w.Code, w.Body, tc.status, tc.body)
		}
		if tc.status == 204 && w.Header().Get("Content-Type") != "" {
			t.Errorf("unexpected content type for 204: %s", w.Header().Get("Content-Type"))
		}
	}

	doc := generateTypedOpenAPI(t, list)
	created := doc.Paths.Value("/items").Post.Responses
	updated := doc.Paths.Value("/items/{id}").Put.Responses
	if len(updated.Status(204).Value.Content) != 0 || updated.Status(409).Value.Content["application/json"].Schema.Value.Properties["id"] == nil {
		t.Fatal("expected an empty 204 and the current item for 409")
	}
	if responses := doc.Paths.Value("/copy").Post.Responses; responses.Status(201) != nil || responses.Status(202) == nil {
		t.Fatal("copied route must document 202 instead of the inferred 201")
	}
	deleted := doc.Paths.Value("/items/{id}").Delete.Responses
	archived := doc.Paths.Value("/archive/{id}").Post.Responses
	queued := doc.Paths.Value("/queue").Post.Responses
	if len(queued.Status(204).Value.Content) != 0 {
		t.Fatal("additional 204 response must stay empty")
	}
	if created.Status(200) != nil || queued.Status(200) != nil {
		t.Fatal("unexpected default 200 response")
	}
	for _, responses := range []*openapi3.Responses{deleted, archived, doc.Paths.Value("/ping").Post.Responses} {
		if responses.Status(200) != nil || responses.Status(204) == nil || len(responses.Status(204).Value.Content) != 0 {
			t.Fatal("expected an empty 204 response without a 200 response")
		}
	}
	pingJSON := doc.Paths.Value("/ping-json").Post.Responses
	if pingJSON.Status(204) != nil || pingJSON.Status(200).Value.Content["application/json"] == nil {
		t.Fatal("explicit 200 should declare a JSON response")
	}
	if created.Status(201).Value.Content["application/json"].Schema.Value.Properties["id"] == nil ||
		*queued.Status(202).Value.Description != "Queued" {
		t.Fatal("success responses do not match the endpoint contracts")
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
	mustPanic(t, func() {
		routes.NewBlueprint().Post("/", "", func(context.Context, T) (int, error) { return 0, nil })
	})
}

func TestTypedDeclarations(t *testing.T) {
	api := routes.NewBlueprint()
	type conflict struct {
		ID int `path:"id" query:"id"`
	}
	type invalid struct {
		Page uint8 `query:"page" default:"-1"`
	}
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
	type reserved struct {
		Token string `header:"authorization"`
	}
	type private struct {
		owner string `header:"X-Owner,required"`
	}
	type badHeader struct {
		Trace string `header:"X Trace,required"`
	}
	type timeout struct {
		Timeout time.Duration `json:"timeout"`
	}
	rejectRequest[int](t)
	rejectRequest[conflict](t)
	rejectRequest[invalid](t)
	rejectRequest[duplicate](t)
	rejectRequest[struct {
		Items []duplicate `json:"items"`
	}](t)
	mustPanic(t, func() {
		api.Get("/", "", func(context.Context, struct{}) (duplicate, error) { return duplicate{}, nil })
	})
	rejectRequest[embedded](t)
	rejectRequest[customRequest](t)
	rejectRequest[reserved](t)
	mustPanic(t, func() {
		api.Get("/", "", func(_ context.Context, req private) (string, error) { return req.owner, nil })
	})
	rejectRequest[badHeader](t)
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
			api.Get("/", "", func(context.Context, struct{}) (struct{}, error) { return struct{}{}, nil },
				routes.Status(201), routes.JSONResponse(status, "Invalid body", routes.SchemaOf[string]("")))
		})
	}
	mustPanic(t, func() {
		api.Get("/", "", func(context.Context, struct{}) (string, error) { return "ok", nil },
			routes.EmptyResponse(200, "Empty"))
	})
	for _, status := range []int{199, 204, 205, 300} {
		mustPanic(t, func() {
			api.Post("/", "", func(context.Context, struct{}) (int, error) { return 1, nil }, routes.Status(status))
		})
	}
	mustPanic(t, func() {
		routes.NewBlueprintLegacy().Get("/", "", func(http.ResponseWriter, *http.Request) {}, routes.Status(201))
	})
	api.Patch("/items/{id}", "", func(context.Context, updateRequest) (int, error) { return 0, nil })
	for _, prefix := range []string{"", "/{id}", "/{wrong}", "/{extra}/{tenant}"} {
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
	h, err := routes.NewHandler(list, routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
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
	h, err := routes.NewHandler(list, routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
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

func TestTypedOpenAPI(t *testing.T) {
	api := routes.NewBlueprint()
	api.Put("/items/{id}", "", func(context.Context, updateRequest) (updateResponse, error) { return updateResponse{}, nil }, routes.OperationID("update"))
	type lookup struct {
		Tenant string    `path:"tenant"`
		Key    uuid.UUID `path:"key"`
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
	if get.Responses.Value("4XX") == nil || *get.Responses.Status(404).Value.Description != "Item not found" {
		t.Fatalf("unexpected explicit or range response: %v", get.Responses)
	}
	key := get.Parameters[1].Value.Schema.Value
	if !key.Type.Is("string") || key.Format != "uuid" {
		t.Fatalf("unexpected UUID schema: %+v", key)
	}
}

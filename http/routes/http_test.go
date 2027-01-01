package routes_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/go-chi/chi/v5"
)

func mustHandler(t *testing.T, list []routes.Route) http.Handler {
	t.Helper()
	h, err := routes.NewHandler(list, routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestWebSocketHandshake(t *testing.T) {
	type joinRequest struct {
		Room   int64   `path:"room" min:"1"`
		Cursor *uint64 `query:"cursor" default:"7"`
		Client string  `header:"X-Client,required"`
	}
	type problem struct {
		Field string `json:"field"`
	}
	var calls int
	child := routes.NewBlueprint()
	child.WebSocket("/rooms/{room}", "Join a room", func(w http.ResponseWriter, r *http.Request, req joinRequest) {
		calls++
		if req.Room != 42 || req.Client != "app" || req.Cursor == nil || middleware.RequestIDFromContext(r.Context()) != "trace" {
			t.Fatalf("incorrect handshake input: %+v", req)
		}
		w.Header().Set("X-Cursor", fmt.Sprint(*req.Cursor))
		*req.Cursor = 99
		w.WriteHeader(http.StatusUpgradeRequired)
	}, routes.OperationID("joinRoom"), routes.Use(middleware.RequestID),
		routes.Security(routes.SecurityRequirement{{Name: "BearerAuth", Type: routes.SecurityHTTP, Scheme: "bearer"}}),
		routes.EmptyResponse(http.StatusUpgradeRequired, "WebSocket required"))
	api := routes.NewBlueprint()
	api.Auth(routes.AuthRequired)
	api.ErrorSchema(routes.SchemaOf[problem]("Problem"))
	api.MapBindingError(func(_ *http.Request, e routes.BindingError) error {
		return routes.JSONError(400, problem{e.Name})
	})
	api.Include("/api", child)
	list := api.Routes()
	h := mustHandler(t, list)
	for _, tc := range []struct {
		path, client string
		status       int
		body, cursor string
	}{
		{"0", "", 400, `{"field":"room"}`, ""},
		{"42", "", 400, `{"field":"X-Client"}`, ""},
		{"42?cursor=1&cursor=2", "app", 400, `{"field":"cursor"}`, ""},
		{"42?cursor=-1", "app", 400, `{"field":"cursor"}`, ""},
		{"42", "app", 426, "", "7"},
		{"42?cursor=0", "app", 426, "", "0"},
		{"42", "app", 426, "", "7"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/api/rooms/"+tc.path, nil)
		r.Header.Set("X-Request-ID", "trace")
		if tc.client != "" {
			r.Header.Set("X-Client", tc.client)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated handshake: %d", w.Code)
		}
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r.WithContext(routes.WithAuthenticated(r.Context())))
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("X-Cursor") != tc.cursor {
			t.Fatalf("%s: %d %s %v", tc.path, w.Code, w.Body, w.Header())
		}
	}
	if calls != 3 {
		t.Fatalf("handler called %d times", calls)
	}

	op := generateTypedOpenAPI(t, list).Paths.Value("/api/rooms/{room}").Get
	if op.OperationID != "joinRoom" || len(op.Parameters) != 3 || op.Parameters[0].Value.Name != "room" ||
		!op.Parameters[0].Value.Schema.Value.Type.Is("integer") || !op.Parameters[2].Value.Required ||
		op.RequestBody != nil || op.Responses.Len() != 3 || op.Responses.Value("426") == nil {
		t.Fatalf("unexpected handshake contract: %+v", op)
	}
	if got := op.Responses.Value("400").Value.Content["application/json"].Schema.Ref; got != "#/components/schemas/Problem" {
		t.Fatalf("binding failure schema: %s", got)
	}
	upgrade := op.Responses.Value("101")
	if upgrade == nil || len(upgrade.Value.Content) != 0 {
		t.Fatalf("expected a bodyless 101 response: %+v", upgrade)
	}
	for _, name := range []string{"Connection", "Upgrade", "Sec-WebSocket-Accept"} {
		if header := upgrade.Value.Headers[name]; header == nil || !header.Value.Required {
			t.Errorf("missing required response header %s", name)
		}
	}
}

func TestWebSocketDeclarations(t *testing.T) {
	api := routes.NewBlueprint()
	empty := func(http.ResponseWriter, *http.Request, struct{}) {}
	mustPanic(t, func() {
		type body struct {
			Name string `json:"name"`
		}
		api.WebSocket("/", "", func(http.ResponseWriter, *http.Request, body) {})
	})
	mustPanic(t, func() {
		type optional struct {
			Body *struct{} `body:"json,optional"`
		}
		api.WebSocket("/", "", func(http.ResponseWriter, *http.Request, optional) {})
	})
	for _, opt := range []routes.RouteOption{
		routes.JSONBody(routes.SchemaOf[string](""), true), routes.StrictJSON(true), routes.SuccessStatus(204),
		routes.JSONResponse(101, "Unexpected body", routes.SchemaOf[string]("")),
	} {
		mustPanic(t, func() { api.WebSocket("/", "", empty, opt) })
	}
	api.WebSocket("/events", "", empty, routes.OperationID("events"), routes.EmptyResponse(101, "Events"))
	responses := generateTypedOpenAPI(t, api.Routes()).Paths.Value("/events").Get.Responses
	if responses.Len() != 1 || *responses.Value("101").Value.Description != "Events" {
		t.Fatal("expected only the explicit handshake")
	}
}

func TestNewHandlerRequestBoundary(t *testing.T) {
	var calls []string
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	trace := func(name string) routes.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, name+" in")
				defer func() { calls = append(calls, name+" out") }()
				next.ServeHTTP(w, r)
			})
		}
	}
	api := routes.NewBlueprint()
	api.Use(trace("endpoint"))
	api.Get("/items/{id}", "", func(_ context.Context, req struct {
		ID string `path:"id"`
	}) (string, error) {
		return req.ID, nil
	})
	api.Add(routes.Route{Method: "DELETE", Path: "/items/{id}", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })})
	api.Add(routes.Route{Method: "POST", Path: "/items", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})})
	api.Add(routes.Route{Method: "GET", Path: "/private", Auth: routes.AuthRequired, Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("unauthenticated request reached endpoint")
	})})
	api.Get("/panic", "", func(context.Context, struct{}) (struct{}, error) { panic("endpoint failure") })
	boundary := func(next http.Handler) http.Handler {
		limited := middleware.LimitBody(4)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("Cache-Control", "no-store")
				limited.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "page") })
	h, err := routes.NewHandler(api.RoutesAt("/api"), routes.HandlerOptions{
		Middleware: []routes.Middleware{
			middleware.RequestID,
			middleware.AccessLog(middleware.AccessLogOptions{Logger: logger}),
			trace("outer"), nil, trace("inner"), boundary,
			middleware.CORS(middleware.CORSOptions{
				AllowedOrigins: []string{"https://app.example"},
				AllowedMethods: []string{"GET", "POST", "DELETE"},
			}),
			middleware.Compress(middleware.CompressOptions{MinSize: 1}),
			middleware.Recover(middleware.RecoverOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}),
		},
		NotFound: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
				response.WriteJSONError(w, 404, "not_found", "resource not found")
				return
			}
			page.ServeHTTP(w, r)
		}),
		MethodNotAllowed: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !slices.Equal(w.Header().Values("Allow"), []string{"DELETE", "GET"}) {
				t.Errorf("Allow not ready in callback: %v", w.Header().Values("Allow"))
			}
			response.WriteJSONError(w, 405, "method_not_allowed", "method not allowed")
		}),
		Unauthorized: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			response.WriteJSONError(w, 401, "sign_in", "sign in required")
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method, path, body, code string
		status                   int
		endpoint                 bool
	}{
		{"GET", "/api/items/42", "", "", 200, true},
		{"POST", "/api/items", "1234", "", 204, true},
		{"POST", "/api/items", "12345", "", 413, true},
		{"GET", "/api", "", "not_found", 404, false},
		{"GET", "/api/", "", "not_found", 404, false},
		{"POST", "/api/missing", "12345", "not_found", 404, false},
		{"POST", "/api/items/42", "12345", "method_not_allowed", 405, false},
		{"GET", "/api/private", "", "sign_in", 401, true},
		{"GET", "/api/panic", "", "", 500, true},
		{"OPTIONS", "/api/unregistered", "", "", 204, false},
		{"GET", "/apix", "", "", 200, false},
		{"GET", "/", "", "", 200, false},
		{"GET", "/page", "", "", 200, false},
	} {
		t.Run(test.method+test.path+test.body, func(t *testing.T) {
			calls = nil
			logs.Reset()
			w := httptest.NewRecorder()
			r := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			r.ContentLength = -1
			r.Header.Set("Origin", "https://app.example")
			r.Header.Set("Accept-Encoding", "gzip")
			r.Header.Set("X-Request-Id", "boundary-request")
			if test.method == "OPTIONS" {
				r.Header.Set("Access-Control-Request-Method", "POST")
			}
			h.ServeHTTP(w, r)
			if w.Code != test.status {
				t.Fatalf("status %d, want %d: %s", w.Code, test.status, w.Body.String())
			}
			want := []string{"outer in", "inner in"}
			if test.endpoint {
				want = append(want, "endpoint in", "endpoint out")
			}
			want = append(want, "inner out", "outer out")
			if !slices.Equal(calls, want) {
				t.Errorf("calls %v, want %v", calls, want)
			}
			if w.Header().Get("Access-Control-Allow-Origin") != "https://app.example" {
				t.Errorf("missing CORS response headers: %v", w.Header())
			}
			body := w.Body.Bytes()
			if len(body) > 0 {
				if w.Header().Get("Content-Encoding") != "gzip" {
					t.Fatalf("response was not compressed: %v", w.Header())
				}
				reader, err := gzip.NewReader(bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body, err = io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !strings.HasPrefix(test.path, "/api/") && test.path != "/api" {
				if w.Header().Get("Cache-Control") != "" || string(body) != "page" {
					t.Fatalf("API boundary affected page: %v %s", w.Header(), body)
				}
			} else if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("missing no-store")
			}
			if test.code != "" {
				var payload response.ErrorResponse
				if err := json.Unmarshal(body, &payload); err != nil || payload.Code != test.code {
					t.Errorf("response %s, error %v", body, err)
				}
			}
			var record struct {
				Status    int    `json:"status"`
				RequestID string `json:"request_id"`
				Aborted   bool   `json:"aborted"`
			}
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if record.Status != test.status || record.RequestID != "boundary-request" || record.Aborted {
				t.Fatalf("unexpected access log: %s", logs.String())
			}
		})
	}
}

func TestTypedRequestCancellation(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		ctx    context.Context
		err    error
		status int
		level  string
	}{
		{canceled, context.Canceled, 0, "INFO"},
		{canceled, fmt.Errorf("read: %w", context.Canceled), 0, "INFO"},
		{t.Context(), canceled.Err(), 500, "ERROR"},
		{canceled, context.DeadlineExceeded, 500, "ERROR"},
		{canceled, errors.Join(context.Canceled, context.DeadlineExceeded), 500, "ERROR"},
		{canceled, errors.Join(context.Canceled, routes.Error(409, "conflict", "busy")), 409, "WARN"},
		{canceled, errors.Join(context.Canceled, routes.JSONError(409, "busy")), 409, "WARN"},
	} {
		var logs bytes.Buffer
		api := routes.NewBlueprint()
		api.Get("/", "", func(ctx context.Context, _ struct{}) (string, error) {
			routes.HTTP(ctx).Header().Set("X-Pending", "value")
			return "unused", tc.err
		}, routes.Use(middleware.AccessLog(middleware.AccessLogOptions{
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		})))
		h := mustHandler(t, api.Routes())
		var w httptest.ResponseRecorder
		h.ServeHTTP(&w, httptest.NewRequestWithContext(tc.ctx, "GET", "/", nil))
		var record struct {
			Status   int    `json:"status"`
			Level    string `json:"level"`
			Canceled bool   `json:"canceled"`
			Aborted  bool   `json:"aborted"`
		}
		if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || w.Header().Get("X-Pending") != "" || record.Status != tc.status ||
			record.Level != tc.level || record.Canceled != (tc.status == 0) || record.Aborted {
			t.Errorf("%v: response %d %v, log %s", tc.err, w.Code, w.Header(), logs.Bytes())
		}
	}
}

func TestNewHandlerDefaultsAndSnapshot(t *testing.T) {
	b := routes.NewBlueprint()
	b.Get("/item", "", func(context.Context, struct {
		N int `query:"n"`
	}) (struct{}, error) {
		return struct{}{}, nil
	})
	b.Get("/private", "", noContent, routes.Auth(routes.AuthRequired))
	list := b.Routes()
	mws := []routes.Middleware{func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Boundary", "yes")
			next.ServeHTTP(w, r)
		})
	}}
	h, err := routes.NewHandler(list, routes.HandlerOptions{Middleware: mws})
	if err != nil {
		t.Fatal(err)
	}
	routes.SuccessStatus(201)(&list[0])
	routes.MapBindingError(func(*http.Request, routes.BindingError) error { return routes.Error(422, "bad", "bad") })(&list[0])
	list[0].Method, list[0].Path, list[0].Handler = "POST", "/changed", http.NotFoundHandler()
	mws[0] = nil
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/item", 204}, {"GET", "/item?n=bad", 400}, {"HEAD", "/item", 405},
		{"GET", "/missing", 404}, {"GET", "/private", 401},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(test.method, test.path, nil))
		if w.Code != test.status || w.Header().Get("X-Boundary") != "yes" {
			t.Errorf("%s %s: %d %v", test.method, test.path, w.Code, w.Header())
		}
		if test.status == 405 && (w.Header().Get("Allow") != "GET" || w.Body.Len() != 0) {
			t.Errorf("default 405: %v %s", w.Header(), w.Body.String())
		}
	}
}

func TestNewHandlerEmptyRoutes(t *testing.T) {
	h, err := routes.NewHandler(nil, routes.HandlerOptions{
		Middleware: []routes.Middleware{func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Boundary", "yes")
				next.ServeHTTP(w, r)
			})
		}},
		NotFound: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(410) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/missing", nil))
	if w.Code != 410 || w.Header().Get("X-Boundary") != "yes" {
		t.Fatalf("empty router bypassed boundary: %d %v", w.Code, w.Header())
	}
}

func TestNewHandlerAllowUsesMatchingRoutes(t *testing.T) {
	chi.RegisterMethod("PROPFIND")
	endpoint := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h, err := routes.NewHandler([]routes.Route{
		{Method: "GET", Path: "/items/{id}", Handler: endpoint},
		{Method: "PROPFIND", Path: "/items/{id:[0-9]+}", Handler: endpoint},
		{Method: "POST", Path: "/other", Handler: endpoint},
	}, routes.HandlerOptions{
		NotFound: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(410) }),
		MethodNotAllowed: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chi.URLParam(r, "id") != "" || chi.RouteContext(r.Context()).RoutePattern() != "" {
				t.Error("Allow probing changed the request route")
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
		allow        string
	}{
		{"PATCH", "/items/42", 405, "GET,PROPFIND"},
		{"PATCH", "/items/name", 405, "GET"},
		{"REPORT", "/items/42", 405, "GET,PROPFIND"},
		{"REPORT", "/missing", 410, ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || strings.Join(w.Header().Values("Allow"), ",") != tc.allow {
			t.Errorf("%s %s: %d %v", tc.method, tc.path, w.Code, w.Header())
		}
	}
}

func TestNewHandlerRejectsInvalidRoutesBeforeWrapping(t *testing.T) {
	wrapped := false
	opts := routes.HandlerOptions{Middleware: []routes.Middleware{func(next http.Handler) http.Handler {
		wrapped = true
		return next
	}}}
	h, err := routes.NewHandler([]routes.Route{{Method: "GET", Path: "invalid", Handler: http.NotFoundHandler()}}, opts)
	if err == nil || h != nil || wrapped {
		t.Fatalf("invalid routes: handler %v, error %v, wrapped %v", h, err, wrapped)
	}
}

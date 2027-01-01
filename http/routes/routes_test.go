package routes_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/routes"

	"github.com/go-chi/chi/v5"
)

func noContent(context.Context, struct{}) (struct{}, error) { return struct{}{}, nil }

func TestBlueprintRoutesAtComposesPaths(t *testing.T) {
	blueprint := routes.NewBlueprint()
	blueprint.Add(routes.Route{Path: "/users"})

	for _, test := range []struct {
		prefix string
		want   string
	}{
		{prefix: "/api", want: "/api/users"},
		{prefix: "", want: "/users"},
	} {
		routeList := blueprint.RoutesAt(test.prefix)
		if got := routeList[0].Path; got != test.want {
			t.Fatalf("prefix %q: expected final path %q, got %q", test.prefix, test.want, got)
		}
	}

	routeList := blueprint.RoutesAt("/tenants/{tenantID}")
	params := routeList[0].Parameters
	if len(params) != 1 || params[0].Name != "tenantID" || params[0].In != routes.ParameterPath || !params[0].Required {
		t.Fatalf("unexpected dynamic prefix parameters: %#v", params)
	}

	id := routes.Parameter{Name: "id", In: routes.ParameterPath, Required: true, Schema: routes.SchemaOf[int64]("")}
	blueprint.Add(routes.Route{Path: "/items", Parameters: []routes.Parameter{id}})
	if got := blueprint.RoutesAt("/api/{id:[0-9]+}")[1].Parameters; len(got) != 1 || got[0] != id {
		t.Fatalf("explicit path metadata changed: %#v", got)
	}
}

func TestBlueprintComposition(t *testing.T) {
	var calls []string
	trace := func(name string) routes.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, name+" in")
				next.ServeHTTP(w, r.WithContext(routes.WithAuthenticated(r.Context())))
				calls = append(calls, name+" out")
			})
		}
	}
	child := routes.NewBlueprint()
	child.Tags("admin")
	child.Auth(routes.AuthRequired)
	child.Get("/users", "List users", func(context.Context, struct{}) (struct{}, error) {
		calls = append(calls, "handler")
		return struct{}{}, nil
	}, routes.Tags("users"), routes.Use(trace("route")))
	child.Get("/public", "", noContent, routes.Auth(routes.AuthPublic))
	child.Use(trace("child"))
	parent := routes.NewBlueprint()
	parent.Include("/v1", child, routes.IncludeMiddleware(trace("include")))
	parent.Tags("api")
	parent.Use(trace("parent"))

	got := parent.Routes()
	if len(got) != 2 || got[0].Path != "/v1/users" || got[0].Auth != routes.AuthRequired || got[1].Auth != routes.AuthPublic {
		t.Fatalf("unexpected routes: %#v", got)
	}
	if !reflect.DeepEqual(got[0].Tags, []string{"api", "admin", "users"}) {
		t.Fatalf("unexpected tags: %v", got[0].Tags)
	}
	table, err := parent.ExportMarkdown()
	if err != nil || !strings.Contains(table, "| GET | /v1/users | List users | required | admin, api, users |") {
		t.Fatalf("exported routes: %v\n%s", err, table)
	}
	mux := chi.NewRouter()
	if err := parent.MountAt(mux, "/api"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/users", nil))
	want := []string{"parent in", "include in", "child in", "route in", "handler", "route out", "child out", "include out", "parent out"}
	if w.Code != http.StatusNoContent || !reflect.DeepEqual(calls, want) {
		t.Fatalf("status %d, order %v; want %v", w.Code, calls, want)
	}
}

func TestBlueprintSnapshots(t *testing.T) {
	var child, parent routes.Blueprint
	child.Get("", "", noContent)
	parent.Include("/items", &child)
	child.Auth(routes.AuthPublic)
	parent.Include("/health", &child)
	original := parent.Routes()

	parent.Auth(routes.AuthRequired)
	protected := parent.Routes()
	mux := chi.NewRouter()
	if err := parent.Mount(mux); err != nil {
		t.Fatal(err)
	}
	parent.Auth(routes.AuthPublic)

	for _, tc := range []struct {
		name string
		h    http.Handler
		want int
	}{
		{"original", mustHandler(t, original), 204},
		{"protected", mustHandler(t, protected), 401},
		{"mounted", mux, 401},
		{"current", mustHandler(t, parent.Routes()), 204},
	} {
		for path, want := range map[string]int{"/items": tc.want, "/health": 204} {
			w := httptest.NewRecorder()
			tc.h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != want {
				t.Errorf("%s %s: got %d, want %d", tc.name, path, w.Code, want)
			}
		}
	}
}

func TestMountUsesFinalPaths(t *testing.T) {
	b := routes.NewBlueprint()
	b.Get("", "", noContent, routes.SuccessStatus(http.StatusAccepted))
	b.Get("/", "", noContent)
	b.Get("/items/{id}", "", func(context.Context, struct {
		ID string `path:"id"`
	}) (struct{}, error) {
		return struct{}{}, nil
	})
	for _, mount := range []string{"prefix", "expanded", "include", "with-prefix"} {
		t.Run(mount, func(t *testing.T) {
			mux := chi.NewRouter()
			var err error
			switch mount {
			case "prefix":
				err = b.MountAt(mux, "/api")
			case "expanded":
				err = routes.Mount(mux, "", b.RoutesAt("/api"))
			case "include":
				parent := routes.NewBlueprint()
				parent.Include("/api", b)
				err = parent.Mount(mux)
			case "with-prefix":
				err = routes.Mount(mux, "", routes.WithPrefix("/api", b.Routes()))
			}
			if err != nil {
				t.Fatal(err)
			}
			// Separate mounting calls may share a prefix.
			// 独立的挂载调用可以共享前缀。
			if err := routes.Mount(mux, "/api", []routes.Route{{Method: http.MethodGet, Path: "/other", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })}}); err != nil {
				t.Fatal(err)
			}
			for _, test := range []struct {
				method, path string
				status       int
			}{
				{http.MethodGet, "/api", http.StatusAccepted},
				{http.MethodGet, "/api/", http.StatusNoContent},
				{http.MethodGet, "/api/items/42", http.StatusNoContent},
				{http.MethodGet, "/api/other", http.StatusNoContent},
				{http.MethodGet, "/api/missing", http.StatusNotFound},
				{http.MethodPost, "/api/items/42", http.StatusMethodNotAllowed},
				{http.MethodHead, "/api/items/42", http.StatusMethodNotAllowed},
			} {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(test.method, test.path, nil))
				if w.Code != test.status {
					t.Fatalf("%s %s: %d; want %d", test.method, test.path, w.Code, test.status)
				}
				if test.status == http.StatusMethodNotAllowed && strings.Join(w.Header().Values("Allow"), ",") != "GET" {
					t.Fatalf("unexpected Allow: %v", w.Header().Values("Allow"))
				}
			}
		})
	}
}

func TestMountRequiresExplicitRootPath(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	b := routes.NewBlueprint()
	b.Get("", "", noContent)
	mustPanic(t, func() { b.RoutesAt("") })
	mustPanic(t, func() { routes.NewBlueprint().Include("", b) })
	mustPanic(t, func() { routes.WithPrefix("", b.Routes()) })
	if _, err := b.ExportJSON(); err == nil {
		t.Fatal("JSON export accepted an empty final path")
	}
	if _, err := b.ExportMarkdown(); err == nil {
		t.Fatal("Markdown export accepted an empty final path")
	}
	mux := chi.NewRouter()
	if err := b.Mount(mux); err == nil || !strings.Contains(err.Error(), "route path must not be empty") {
		t.Fatalf("mount error = %v, want empty path error", err)
	}
	if len(mux.Routes()) != 0 {
		t.Fatal("invalid root registered a route")
	}
	if err := routes.Mount(mux, "", []routes.Route{{Method: http.MethodGet, Path: "/", Handler: handler}}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("root status %d", w.Code)
	}
}

func TestBlueprintIncludeOwnsRoutes(t *testing.T) {
	t.Run("auth override", func(t *testing.T) {
		child := routes.NewBlueprint()
		child.Add(routes.Route{Method: "GET", Path: "/", Auth: routes.AuthRequired, Handler: http.NotFoundHandler()})
		routes.NewBlueprint().Include("", child, routes.IncludeAuth(routes.AuthPublic))
		parent := routes.NewBlueprint()
		parent.Include("", child)
		h, err := routes.NewHandler(parent.Routes(), routes.HandlerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("auth override leaked to the next include: %d", w.Code)
		}
	})
	for _, auth := range []routes.AuthRequirement{routes.AuthPublic, routes.AuthOptional} {
		t.Run(string(auth), func(t *testing.T) {
			child := routes.NewBlueprint()
			child.Get("/items", "", noContent, routes.Tags("child"), routes.Auth(auth))
			parent := routes.NewBlueprint()
			parent.Tags("parent")
			parent.Include("/first", child, routes.IncludeTags("included"), routes.IncludeAuth(routes.AuthRequired))
			parent.Include("/second", child)
			got := parent.Routes()
			if got[0].Path != "/first/items" || got[0].Auth != routes.AuthRequired || !reflect.DeepEqual(got[0].Tags, []string{"parent", "child", "included"}) {
				t.Fatalf("unexpected first route: %#v", got[0])
			}
			if got[1].Path != "/second/items" || got[1].Auth != auth || !reflect.DeepEqual(got[1].Tags, []string{"parent", "child"}) {
				t.Fatalf("unexpected second route: %#v", got[1])
			}
			if original := child.Routes()[0]; original.Path != "/items" || original.Auth != auth || !reflect.DeepEqual(original.Tags, []string{"child"}) {
				t.Fatalf("child changed: %#v", original)
			}
			parent.Include("/copy", parent)
			if len(parent.Routes()) != 4 {
				t.Fatal("self-include did not snapshot existing routes")
			}
		})
	}
}

func TestExportJSONSortsRoutesAndTags(t *testing.T) {
	payload, err := routes.ExportJSON([]routes.Route{
		{
			Method:  "post",
			Path:    "/b",
			Summary: "create",
			Tags:    []string{"z", "a"},
			Auth:    routes.AuthRequired,
		},
		{
			Method:  "get",
			Path:    "/a",
			Summary: "list",
		},
	})
	if err != nil {
		t.Fatalf("export json: %v", err)
	}

	var exported []struct {
		Method string                 `json:"method"`
		Path   string                 `json:"path"`
		Tags   []string               `json:"tags"`
		Auth   routes.AuthRequirement `json:"auth"`
	}
	if err := json.Unmarshal(payload, &exported); err != nil {
		t.Fatalf("unmarshal export: %v", err)
	}
	if got, want := len(exported), 2; got != want {
		t.Fatalf("expected %d exported routes, got %d", want, got)
	}
	if got, want := exported[0].Path, "/a"; got != want {
		t.Fatalf("expected first path %q, got %q", want, got)
	}
	if got, want := exported[0].Auth, routes.AuthPublic; got != want {
		t.Fatalf("expected default auth %q, got %q", want, got)
	}
	if got, want := exported[1].Auth, routes.AuthRequired; got != want {
		t.Fatalf("expected exported auth %q, got %q", want, got)
	}
	if !reflect.DeepEqual(exported[1].Tags, []string{"a", "z"}) {
		t.Fatalf("expected sorted tags, got %#v", exported[1].Tags)
	}
}

func TestExportMarkdownIncludesAuthRequirement(t *testing.T) {
	markdown, err := routes.ExportMarkdown([]routes.Route{
		{Method: "get", Path: "/public"},
		{Method: "post", Path: "/secure", Auth: routes.AuthRequired},
	})
	if err != nil {
		t.Fatalf("export markdown: %v", err)
	}

	for _, want := range []string{
		"| Method | Path | Summary | Auth | Tags |",
		"| GET | /public |  | public |  |",
		"| POST | /secure |  | required |  |",
	} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("expected markdown to contain %q, got:\n%s", want, markdown)
		}
	}
}

func TestRouteCloneOwnsContractMetadata(t *testing.T) {
	original := routes.Route{
		Parameters: []routes.Parameter{{Name: "id"}},
		RequestBody: &routes.RequestBody{
			Content: routes.Content{"application/json": routes.SchemaOf[string]("Request")},
		},
		Responses: map[string]routes.Response{
			"200": {
				Content: routes.Content{"application/json": routes.SchemaOf[string]("Response")},
			},
		},
		Security: []routes.SecurityRequirement{
			{{Name: "BearerAuth"}},
		},
	}

	cloned := original.Clone()
	cloned.Parameters[0].Name = "other"
	cloned.RequestBody.Content["application/json"] = routes.SchemaOf[int]("OtherRequest")
	response := cloned.Responses["200"]
	response.Content["application/json"] = routes.SchemaOf[int]("OtherResponse")
	cloned.Responses["200"] = response
	cloned.Security[0][0].Name = "OtherAuth"

	if got := original.Parameters[0].Name; got != "id" {
		t.Fatalf("parameter aliasing changed original to %q", got)
	}
	if got := original.RequestBody.Content["application/json"].Name; got != "Request" {
		t.Fatalf("request body aliasing changed original to %q", got)
	}
	if got := original.Responses["200"].Content["application/json"].Name; got != "Response" {
		t.Fatalf("response aliasing changed original to %q", got)
	}
	if got := original.Security[0][0].Name; got != "BearerAuth" {
		t.Fatalf("security requirement aliasing changed original to %q", got)
	}
}

func mustPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	fn()
}

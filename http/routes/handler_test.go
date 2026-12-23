package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/go-chi/chi/v5"
)

func TestBlueprintBindingsAreIndependent(t *testing.T) {
	b := routes.NewBlueprint()
	type lookup struct {
		Owner string `path:"owner"`
		Item  string `path:"item"`
	}
	b.Get("/{item}", "", func(_ context.Context, r lookup) (string, error) { return r.Owner + "/" + r.Item, nil })
	mux := chi.NewRouter()
	for _, prefix := range []string{"/tenants/{owner}", "/users/{owner}"} {
		if err := b.MountAt(mux, prefix); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct{ path, want string }{
		{"/tenants/acme/first", "acme/first"},
		{"/users/alice/second", "alice/second"},
	} {
		t.Run(test.path, func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, test.path, nil))
			if w.Code != http.StatusOK || w.Body.String() != strconv.Quote(test.want) {
				t.Fatalf("%d %q", w.Code, w.Body.String())
			}
		})
	}
}

func TestBlueprintPathValues(t *testing.T) {
	type item struct {
		ID string `path:"id"`
	}
	type wildcard struct {
		Path string `path:"*"`
	}
	clearID := routes.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("id", "")
			next.ServeHTTP(w, r)
		})
	})
	for _, test := range []struct {
		name, pattern, target, want string
		opt                         routes.RouteOption
	}{
		{name: "parameter", pattern: "/remotes/{id}", target: "/remotes/origin", want: "origin"},
		{name: "regex", pattern: "/remotes/{id:[a-z]{2}[0-9]{3}}", target: "/remotes/ab123", want: "ab123"},
		{name: "clear", opt: clearID, pattern: "/{id}", target: "/original", want: ""},
		{name: "encoded", pattern: "/{id}", target: "/a%2Fb", want: "a%2Fb"},
		{name: "wildcard empty", pattern: "/files/*", target: "/files/", want: ""},
		{name: "wildcard path", pattern: "/files/*", target: "/files/a/b/c.txt", want: "a/b/c.txt"},
		{name: "suffix wildcard empty", pattern: "/files*", target: "/files", want: ""},
		{name: "suffix wildcard path", pattern: "/files*", target: "/files/readme", want: "/readme"},
		{name: "suffix wildcard extension", pattern: "/files*", target: "/files.txt", want: ".txt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := routes.NewBlueprint()
			if strings.HasSuffix(test.pattern, "*") {
				b.Get(test.pattern, "", func(_ context.Context, r wildcard) (string, error) { return r.Path, nil })
			} else {
				b.Get(test.pattern, "", func(_ context.Context, r item) (string, error) { return r.ID, nil }, test.opt)
			}
			mux := chi.NewRouter()
			if err := b.Mount(mux); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, test.target, nil))
			if w.Code != http.StatusOK || w.Body.String() != strconv.Quote(test.want) {
				t.Fatalf("%d %q; want %q", w.Code, w.Body.String(), test.want)
			}
		})
	}
}

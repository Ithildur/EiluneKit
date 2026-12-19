package routes_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Ithildur/EiluneKit/http/routes"
)

func TestHTTPResponse(t *testing.T) {
	type input struct {
		ID string `path:"id"`
	}
	api := routes.NewBlueprint(routes.DefaultMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Set-Cookie", "outer=ok")
			w.Header().Set("X-Source", "middleware")
			next.ServeHTTP(w, r.WithContext(routes.WithAuthenticated(r.Context())))
		})
	}))
	api.Put("/items/{id}", "", func(ctx context.Context, req input) (float64, error) {
		child, cancel := context.WithCancel(ctx)
		defer cancel()
		h := routes.HTTP(child)
		if h != routes.HTTP(ctx) || !routes.Authenticated(child) || h.Request.PathValue("id") != req.ID {
			return 0, errors.New("missing request or middleware state")
		}
		if req.ID == "unchanged" {
			return 1, nil
		}
		h.Header().Set("X-Source", "handler")
		h.SetCookie(&http.Cookie{Name: "first", Value: req.ID, HttpOnly: true})
		h.SetCookie(&http.Cookie{Name: "second", Value: "ok"})
		h.SetStatus(http.StatusCreated)
		switch req.ID {
		case "conflict":
			return 0, routes.Error(http.StatusConflict, "conflict", "already exists")
		case "invalid":
			return math.NaN(), nil
		}
		return 42, nil
	}, routes.Status(http.StatusAccepted))
	handler, err := routes.NewHandler(api.Routes(), routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     string
		status int
		body   string
	}{
		{"created", 201, "42"},
		{"unchanged", 202, "1"},
		{"conflict", 409, `{"code":"conflict","message":"already exists"}`},
		{"invalid", 500, `{"code":"internal_error","message":"internal server error"}`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/items/"+tc.id, nil))
			res := w.Result()
			defer res.Body.Close()
			source := "middleware"
			cookies := []string{"outer=ok"}
			if tc.id == "created" {
				source = "handler"
				cookies = append(cookies, "first=created; HttpOnly", "second=ok")
			}
			if res.StatusCode != tc.status || w.Body.String() != tc.body ||
				res.Header.Get("X-Source") != source || !slices.Equal(res.Header.Values("Set-Cookie"), cookies) {
				t.Fatalf("got %d %s %v", res.StatusCode, w.Body, res.Header)
			}
		})
	}
}

func TestHTTPInvalidStatus(t *testing.T) {
	api := routes.NewBlueprint()
	api.Get("/", "", func(ctx context.Context, _ struct{}) (string, error) {
		h := routes.HTTP(ctx)
		for _, status := range []int{199, 204, 205, 300} {
			mustPanic(t, func() { h.SetStatus(status) })
		}
		return "ok", nil
	})
	handler, err := routes.NewHandler(api.Routes(), routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || w.Body.String() != `"ok"` {
		t.Fatalf("unexpected response after rejected status: %d %s", w.Code, w.Body)
	}
}

func TestHTTPEmptyResult(t *testing.T) {
	api := routes.NewBlueprint()
	api.Post("/logout", "", func(ctx context.Context, _ struct{}) (struct{}, error) {
		h := routes.HTTP(ctx)
		h.SetCookie(&http.Cookie{Name: "session", MaxAge: -1})
		if h.Request.Header.Get("Accept") == "application/json" {
			h.SetStatus(http.StatusOK)
		}
		return struct{}{}, nil
	})
	handler, err := routes.NewHandler(api.Routes(), routes.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		accept string
		status int
		body   string
	}{
		{"application/json", 200, "{}"},
		{"", 204, ""},
	} {
		r := httptest.NewRequest(http.MethodPost, "/logout", nil)
		r.Header.Set("Accept", tc.accept)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Set-Cookie") != "session=; Max-Age=0" {
			t.Fatalf("got %d %s %v", w.Code, w.Body, w.Header())
		}
	}
}

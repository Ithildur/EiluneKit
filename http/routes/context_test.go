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
	for _, status := range []int{199, 600} {
		mustPanic(t, func() { new(routes.HTTPState).SetStatus(status) })
	}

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
		case "redirect":
			h.SetStatus(http.StatusSeeOther)
			h.Header().Set("Location", "/items/42")
		case "reset":
			h.SetStatus(http.StatusResetContent)
		case "explicit-500":
			h.SetStatus(http.StatusInternalServerError)
		case "encoding-error":
			return math.NaN(), nil
		}
		return 42, nil
	}, routes.SuccessStatus(http.StatusAccepted))
	handler := mustHandler(t, api.Routes())
	for _, tc := range []struct {
		id                 string
		status             int
		body               string
		wantHandlerHeaders bool
	}{
		{"created", 201, "42", true},
		{"unchanged", 202, "1", false},
		{"redirect", 303, "42", true},
		{"reset", 205, "", true},
		{"conflict", 409, `{"code":"conflict","message":"already exists"}`, false},
		{"explicit-500", 500, "42", true},
		{"encoding-error", 500, `{"code":"internal_error","message":"internal server error"}`, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/items/"+tc.id, nil))
			res := w.Result()
			defer res.Body.Close()
			source := "middleware"
			cookies := []string{"outer=ok"}
			if tc.wantHandlerHeaders {
				source = "handler"
				cookies = append(cookies, "first="+tc.id+"; HttpOnly", "second=ok")
			}
			if tc.status == 303 && res.Header.Get("Location") != "/items/42" {
				t.Errorf("missing redirect location: %v", res.Header)
			}
			if res.StatusCode != tc.status || w.Body.String() != tc.body ||
				res.Header.Get("X-Source") != source || !slices.Equal(res.Header.Values("Set-Cookie"), cookies) {
				t.Fatalf("got %d %s %v", res.StatusCode, w.Body, res.Header)
			}
		})
	}
}

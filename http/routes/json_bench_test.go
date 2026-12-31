package routes_test

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/routes"
)

func BenchmarkTypedJSON(b *testing.B) {
	benchmarkJSON(b, "Default")
	benchmarkJSON(b, "Strict", routes.StrictJSON(true))
	benchmarkJSON(b, "Custom", routes.JSONDecoder(decoder.DecodeJSONBodyWithOptions))
	limits := decoder.JSONOptions{
		DisallowUnknownFields: true, RejectNull: true,
		MaxDepth: 8, MaxCollection: 100, MaxStringLength: 128, MaxKeyLength: 32,
	}
	benchmarkJSON(b, "Limits", routes.JSONOptions(limits))
	limits.ValidateFields = true
	benchmarkJSON(b, "LimitsWithFields", routes.JSONOptions(limits))
}

func benchmarkJSON(b *testing.B, name string, opts ...routes.RouteOption) {
	type item struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	type input struct {
		Items []item `json:"items"`
	}
	api := routes.NewBlueprint()
	api.Post("/", "", func(_ context.Context, req input) (int, error) {
		return len(req.Items), nil
	}, opts...)
	h, err := routes.NewHandler(api.Routes(), routes.HandlerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{1, 100} {
		const entry = `{"id":123,"name":"EiluneKit"}`
		payload := `{"items":[` + strings.Repeat(entry+",", n-1) + entry + `]}`
		b.Run(name+"/Items"+strconv.Itoa(n), func(b *testing.B) {
			body := strings.NewReader(payload)
			r := httptest.NewRequest("POST", "/", body)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 || w.Body.String() != strconv.Itoa(n) {
				b.Fatalf("%d %s", w.Code, w.Body)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(payload)))
			for b.Loop() {
				body.Reset(payload)
				h.ServeHTTP(httptest.NewRecorder(), r)
			}
		})
	}
}

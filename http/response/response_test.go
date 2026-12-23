package response_test

import (
	"math"
	"net/http/httptest"
	"testing"

	"github.com/Ithildur/EiluneKit/http/response"
)

func TestWriteJSONSkipsEncoding(t *testing.T) {
	for _, status := range []int{103, 204, 205, 304} {
		w := httptest.NewRecorder()
		w.Header().Set("ETag", `"v1"`)
		response.WriteJSON(w, status, math.NaN())
		if w.Code != status || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" || w.Header().Get("ETag") != `"v1"` {
			t.Errorf("status %d: got %d %s %v", status, w.Code, w.Body, w.Header())
		}
	}
}

// Package middleware provides reusable HTTP middleware.
// Package middleware 提供可复用 HTTP 中间件。
package middleware

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/internal/httproute"
)

// RequireJSONBody requires Content-Type: application/json for requests with a body.
// Typed Blueprint endpoints with JSON fields already check the content type.
// RequireJSONBody 要求带 body 的请求使用 Content-Type: application/json。
// 包含 JSON 字段的强类型 Blueprint 端点已检查媒体类型。
func RequireJSONBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if httproute.HasBody(r) && !decoder.IsJSON(r.Header.Get("Content-Type")) {
			httproute.AllowEarlyResponse(w, r)
			response.WriteJSONError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "content-type must be application/json")
			return
		}
		next.ServeHTTP(w, r)
	})
}

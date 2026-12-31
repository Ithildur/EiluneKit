// Package response provides JSON response helpers.
// Package response 提供 JSON 响应辅助函数。
package response

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/internal/httproute"
)

// ErrorResponse is the standard JSON error payload.
// ErrorResponse 是标准 JSON 错误响应体。
type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteJSON writes v as JSON with status.
// Statuses 1xx, 204, 205 and 304 skip encoding and send no body.
// WriteJSON 以 JSON 写入 value 和 status。
// 状态码为 1xx、204、205 或 304 时跳过编码，不发送响应体。
//
// Example / 示例:
//
//	response.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
func WriteJSON(w http.ResponseWriter, status int, v any) {
	if err := httproute.WriteJSON(w, status, v, nil); err != nil {
		httproute.WriteInternalError(w)
	}
}

// WriteJSONError writes ErrorResponse as JSON.
// Call WriteJSONError(w, status, code, message).
// WriteJSONError 以 JSON 写入 ErrorResponse。
// 调用 WriteJSONError(w, status, code, message)。
//
// Example / 示例:
//
//	response.WriteJSONError(w, http.StatusBadRequest, "invalid_json", "invalid json")
func WriteJSONError(w http.ResponseWriter, status int, code, msg string) {
	WriteJSON(w, status, ErrorResponse{Code: code, Message: msg})
}

package httproute

import (
	"encoding/json/v2"
	"net/http"
	"strconv"
)

// StatusForbidsBody reports whether the HTTP status forbids a response body.
// StatusForbidsBody 判断 HTTP 状态码是否禁止响应体。
func StatusForbidsBody(status int) bool {
	return status >= 100 && status < 200 || status == http.StatusNoContent ||
		status == http.StatusResetContent || status == http.StatusNotModified
}

// ResponseKeyForbidsBody checks an OpenAPI response key, including the 1XX range.
// ResponseKeyForbidsBody 判断 OpenAPI 响应键是否禁止响应体，包括 1XX 范围。
func ResponseKeyForbidsBody(key string) bool {
	status, err := strconv.Atoi(key)
	return key == "1XX" || err == nil && StatusForbidsBody(status)
}

// WriteJSON commits pending headers only after encoding succeeds or the status omits the body.
// WriteJSON 仅在编码成功或状态码禁止响应体时提交暂存响应头。
func WriteJSON(w http.ResponseWriter, status int, v any, pending http.Header) {
	header := w.Header()
	var payload []byte
	if !StatusForbidsBody(status) {
		header.Set("Content-Type", "application/json; charset=utf-8")
		var err error
		payload, err = json.Marshal(v)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"internal_error","message":"internal server error"}`))
			return
		}
	}
	for name, values := range pending {
		if name == "Set-Cookie" {
			header[name] = append(header[name], values...)
		} else {
			header[name] = values
		}
	}
	if status == http.StatusNoContent || status == http.StatusResetContent {
		header.Del("Content-Length")
	}
	w.WriteHeader(status)
	if payload != nil {
		_, _ = w.Write(payload)
	}
}

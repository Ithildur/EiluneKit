package httproute

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strconv"
)

// Error is an explicit HTTP response returned by a handler.
// Error 表示处理函数显式返回的 HTTP 错误响应。
type Error struct {
	Status  int
	Body    any
	Message string
}

func (e *Error) Error() string { return e.Message }

// RequestCanceled reports a request cancellation without an explicit response or timeout.
// RequestCanceled 判断请求是否已取消且未指定显式响应或超时错误。
func RequestCanceled(ctx context.Context, err error) bool {
	if ctx.Err() != context.Canceled || !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	_, explicit := errors.AsType[*Error](err)
	return !explicit
}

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

// WriteJSON returns encoding errors before changing headers or committing the response.
// WriteJSON 在修改响应头、提交响应之前返回编码错误。
func WriteJSON(w http.ResponseWriter, status int, v any, pending http.Header) error {
	header := w.Header()
	var payload []byte
	if !StatusForbidsBody(status) {
		var err error
		payload, err = json.Marshal(v)
		if err != nil {
			return err
		}
		header.Set("Content-Type", "application/json; charset=utf-8")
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
	return nil
}

// WriteInternalError sends the fixed fallback without invoking an encoder.
// WriteInternalError 直接发送固定的兜底响应，不调用编码器。
func WriteInternalError(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write([]byte(`{"code":"internal_error","message":"internal server error"}`))
}

package routes

import (
	"context"
	"fmt"
	"net/http"
)

type httpKey struct{}

// Keep the parent context and HTTP state in one allocation.
// 将父 context 和 HTTP 状态放在同一次分配中。
type handlerContext struct {
	context.Context
	httpState
}

type httpState struct {
	Request     *http.Request
	header      http.Header
	status      int
	emptyResult bool
}

func (c *handlerContext) Value(key any) any {
	if key == (httpKey{}) {
		return &c.httpState
	}
	return c.Context.Value(key)
}

// HTTP returns the request and pending response metadata for a typed Blueprint handler.
// Use Request, Header, SetCookie and SetStatus only during the handler call.
// It panics if ctx does not carry a typed handler's HTTP state.
// HTTP 返回强类型 Blueprint 处理函数的请求和待提交的响应信息。
// Request、Header、SetCookie 和 SetStatus 只在处理函数执行期间可用。
// ctx 不包含强类型处理函数的 HTTP 状态时 panic。
func HTTP(ctx context.Context) *httpState {
	state, ok := ctx.Value(httpKey{}).(*httpState)
	if !ok {
		panic("routes: HTTP requires a typed Blueprint handler context")
	}
	return state
}

// Header returns headers to send on success.
// Header 返回成功时发送的响应头。
func (s *httpState) Header() http.Header {
	if s.header == nil {
		s.header = make(http.Header)
	}
	return s.header
}

// SetCookie appends a cookie to the successful response.
// SetCookie 为成功响应追加 Cookie。
func (s *httpState) SetCookie(cookie *http.Cookie) {
	if value := cookie.String(); value != "" {
		s.Header().Add("Set-Cookie", value)
	}
}

// SetStatus overrides the success status for this request only.
// It panics for non-2xx statuses or a result other than struct{} for 204 or 205.
// SetStatus 只覆盖当前请求的成功状态码。
// 状态码超出 2xx 或 204、205 的返回类型不是 struct{} 时 panic。
func (s *httpState) SetStatus(status int) {
	if status < 200 || status > 299 {
		panic(fmt.Sprintf("routes: invalid success status %d", status))
	}
	if withoutBody(status) && !s.emptyResult {
		panic(fmt.Sprintf("routes: status %d requires a struct{} result", status))
	}
	s.status = status
}

func withoutBody(status int) bool {
	return status == http.StatusNoContent || status == http.StatusResetContent
}

type successWriter struct {
	http.ResponseWriter
	header http.Header
}

// WriteJSON can still choose 500 if encoding fails. Commit only on success.
// WriteJSON 编码失败时仍可能返回 500，因此只在成功时提交响应头。
func (w *successWriter) WriteHeader(status int) {
	if status >= 200 && status < 300 {
		dst := w.Header()
		for name, values := range w.header {
			if name == "Set-Cookie" {
				dst[name] = append(dst[name], values...)
			} else {
				dst[name] = values
			}
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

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
	HTTPState
}

// HTTPState holds the request and pending response for one typed handler call.
// Obtain it from [HTTP] and use it synchronously within that call.
// HTTPState 保存一次强类型处理函数调用的请求和待提交响应。
// 通过 [HTTP] 获取，仅在本次调用中同步使用。
type HTTPState struct {
	Request *http.Request
	header  http.Header
	status  int
}

func (c *handlerContext) Value(key any) any {
	if key == (httpKey{}) {
		return &c.HTTPState
	}
	return c.Context.Value(key)
}

// HTTP returns the request and pending response metadata for a typed Blueprint handler.
// Use Request, Header, SetCookie and SetStatus only during the handler call.
// It panics if ctx does not carry a typed handler's HTTP state.
// HTTP 返回强类型 Blueprint 处理函数的请求和待提交的响应信息。
// Request、Header、SetCookie 和 SetStatus 只在处理函数执行期间可用。
// ctx 不包含强类型处理函数的 HTTP 状态时 panic。
func HTTP(ctx context.Context) *HTTPState {
	state, ok := ctx.Value(httpKey{}).(*HTTPState)
	if !ok {
		panic("routes: HTTP requires a typed Blueprint handler context")
	}
	return state
}

// Header returns pending headers for the handler's result.
// Header 返回随处理函数结果一起发送的暂存响应头。
func (s *HTTPState) Header() http.Header {
	if s.header == nil {
		s.header = make(http.Header)
	}
	return s.header
}

// SetCookie appends a cookie to the pending response.
// SetCookie 向暂存响应追加 Cookie。
func (s *HTTPState) SetCookie(cookie *http.Cookie) {
	if value := cookie.String(); value != "" {
		s.Header().Add("Set-Cookie", value)
	}
}

// SetStatus overrides the final status for this request. It panics outside 200–599.
// A nil error sends the result as JSON, except that 204, 205 and 304 skip encoding.
// Handler and encoding errors discard the pending status, headers and cookies.
// SetStatus 覆盖当前请求的最终状态码。超出 200–599 时 panic。
// 返回 nil 错误时发送 JSON 结果，204、205 和 304 跳过编码。
// 处理函数返回错误或编码失败时丢弃暂存的状态码、响应头和 Cookie。
func (s *HTTPState) SetStatus(status int) {
	if status < 200 || status > 599 {
		panic(fmt.Sprintf("routes: invalid final status %d", status))
	}
	s.status = status
}

// Package httproute shares HTTP request and response rules.
// Package httproute 提供共用的 HTTP 请求和响应规则。
package httproute

import (
	"net/http"
	"regexp"
)

var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func ValidHeaderName(name string) bool {
	return headerName.MatchString(name)
}

// HasBody checks request framing without reading the body. HTTP/2 may wrap an empty body.
// HasBody 根据请求的长度和传输编码判断是否有请求体，不读取内容。HTTP/2 的空请求体也可能被包装。
func HasBody(r *http.Request) bool {
	return r.Body != nil && r.Body != http.NoBody && (r.ContentLength != 0 || len(r.TransferEncoding) > 0)
}

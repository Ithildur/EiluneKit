// Package httproute shares HTTP request rules across route registration and middleware.
// Package httproute 提供路由注册与中间件共用的 HTTP 请求规则。
package httproute

import "regexp"

var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func ValidHeaderName(name string) bool {
	return headerName.MatchString(name)
}

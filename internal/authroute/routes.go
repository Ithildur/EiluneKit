// Package authroute preserves the wire contracts of the built-in authentication endpoints.
// Package authroute 维护内置认证端点的 HTTP 契约。
package authroute

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
)

// RateLimitIP inherits the handler's IP settings and copies explicit overrides.
// A non-nil empty header list disables forwarded headers.
// RateLimitIP 继承处理器的 IP 配置，复制显式覆盖的选项。
// 非 nil 的空请求头列表禁用转发头。
func RateLimitIP(proxies []netip.Prefix, headers []string, defaultProxies []netip.Prefix, defaultHeaders []string) ([]netip.Prefix, []string) {
	if len(proxies) != 0 {
		defaultProxies = slices.Clone(proxies)
	}
	if headers != nil {
		defaultHeaders = slices.Clone(headers)
	}
	return defaultProxies, defaultHeaders
}

// Bearer describes the shared bearer security scheme in OpenAPI.
// Bearer 描述 OpenAPI 中共用的 Bearer 认证方案。
func Bearer() routes.SecurityRequirement {
	return routes.SecurityRequirement{{Name: "BearerAuth", Type: routes.SecurityHTTP, Scheme: "bearer"}}
}

// Errors declares the error responses of an authentication endpoint.
// Errors 声明认证端点的错误响应。
func Errors(statuses ...int) routes.RouteOption {
	return func(r *routes.Route) {
		schema := routes.SchemaOf[response.ErrorResponse]("ErrorResponse")
		for _, status := range statuses {
			routes.JSONResponse(status, http.StatusText(status), schema)(r)
		}
	}
}

// Routes exports endpoints that read matched IDs from chi and declare each error response.
// Routes 导出从 chi 读取匹配 ID 并逐项声明错误响应的认证端点。
func Routes(b *routes.Blueprint, prefix string) []routes.Route {
	list := b.Routes()
	for i := range list {
		r := &list[i]
		// Application prefixes may add parameters outside the endpoint's request model.
		// 应用前缀可能增加端点请求模型之外的参数。
		r.Handler = http.HandlerFunc(r.Handler.ServeHTTP)
		delete(r.Responses, "4XX")
		delete(r.Responses, "5XX")
	}
	return routes.WithPrefix(prefix, list)
}

// JSON keeps the authentication wire contract: middleware checks the media type,
// and null decodes to the zero value for the endpoint's own validation.
// JSON 保持认证请求契约。中间件校验媒体类型，null 解码为零值后由端点校验。
func JSON[Req, Resp any](fn func(context.Context, Req) (Resp, error)) func(context.Context, struct{}) (Resp, error) {
	return func(ctx context.Context, _ struct{}) (Resp, error) {
		r := routes.HTTP(ctx).Request
		defer r.Body.Close()
		var req Req
		if err := Decode(r, &req, decoder.JSONOptions{}); err != nil {
			var zero Resp
			return zero, err
		}
		return fn(ctx, req)
	}
}

// Decode maps JSON decoding failures to the authentication API's public errors.
// Decode 将 JSON 解码失败映射为认证接口的公开错误。
func Decode(r *http.Request, dst any, opts decoder.JSONOptions) error {
	err := decoder.DecodeJSONBodyWithOptions(r, dst, opts)
	if errors.Is(err, decoder.ErrBodyTooLarge) {
		return routes.Error(http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
	}
	if err != nil {
		return routes.Error(http.StatusBadRequest, "invalid_json", "invalid json")
	}
	return nil
}

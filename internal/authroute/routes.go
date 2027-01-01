// Package authroute preserves the wire contracts of the built-in authentication endpoints.
// Package authroute 维护内置认证端点的 HTTP 契约。
package authroute

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Ithildur/EiluneKit/auth"
	"github.com/Ithildur/EiluneKit/auth/jwt"
	"github.com/Ithildur/EiluneKit/auth/store"
	captchahttp "github.com/Ithildur/EiluneKit/captcha/http"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/httproute"
)

// Bearer describes the shared bearer security scheme in OpenAPI.
// Bearer 描述 OpenAPI 中共用的 Bearer 认证方案。
func Bearer() routes.SecurityRequirement {
	return routes.SecurityRequirement{{Name: "BearerAuth", Type: routes.SecurityHTTP, Scheme: "bearer"}}
}

// ErrorResponses declares the error responses of an authentication endpoint.
// ErrorResponses 声明认证端点的错误响应。
func ErrorResponses(statuses ...int) routes.RouteOption {
	return func(r *routes.Route) {
		schema := routes.SchemaOf[response.ErrorResponse]("ErrorResponse")
		for _, status := range statuses {
			routes.JSONResponse(status, http.StatusText(status), schema)(r)
		}
	}
}

// LoginRateLimit declares 429 only when the limiter is installed.
// LoginRateLimit 仅在启用限流时声明 429 响应。
func LoginRateLimit(rate routes.Middleware) routes.RouteOption {
	return func(r *routes.Route) {
		if rate != nil {
			routes.Use(rate)(r)
			ErrorResponses(429)(r)
		}
	}
}

// PasswordLogin applies the shared rate limit, body limit and optional CAPTCHA.
// PasswordLogin 应用两种密码登录共用的限流、请求体上限和可选 CAPTCHA。
func PasswordLogin(maxBytes int64, rate, captcha routes.Middleware) routes.RouteOption {
	return func(r *routes.Route) {
		LoginRateLimit(rate)(r)
		routes.Use(middleware.LimitBody(maxBytes))(r)
		ErrorResponses(400, 401, 413, 415, 500, 503)(r)
		if captcha != nil {
			// Reject unsupported media types before consuming a CAPTCHA token.
			// 在消耗 CAPTCHA 令牌前拒绝不支持的媒体类型。
			routes.Use(middleware.RequireJSONBody, captcha)(r)
			routes.Parameters(routes.Parameter{
				Name: captchahttp.TokenHeader, In: routes.ParameterHeader, Required: true,
				Schema: routes.SchemaOf[string](""),
			})(r)
			ErrorResponses(403)(r)
		}
	}
}

// ParsePersistence parses the persistence field of a password login.
// ParsePersistence 解析密码登录的 persistence 字段。
func ParsePersistence(persistence string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(persistence)) {
	case "session":
		return true, nil
	case "persistent":
		return false, nil
	default:
		return false, routes.Error(400, "invalid_persistence", "persistence must be session or persistent")
	}
}

// BearerToken extracts a single bearer credential.
// BearerToken 提取单个 Bearer 凭据。
func BearerToken(header string) (string, error) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", routes.Error(401, "unauthorized", "missing or invalid bearer token")
	}
	return parts[1], nil
}

// MapError maps shared authentication errors, preserving explicit responses and cancellations.
// MapError 映射通用认证错误，保留显式响应和取消语义。
func MapError(ctx context.Context, err error) error {
	if _, ok := errors.AsType[*httproute.Error](err); ok || httproute.RequestCanceled(ctx, err) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrLoginLocked), errors.Is(err, auth.ErrLockoutCapacity), errors.Is(err, store.ErrSessionLimitReached):
		return routes.Error(401, "unauthorized", "invalid credentials")
	case errors.Is(err, jwt.ErrStoreUnavailable):
		return routes.Error(503, "auth_unavailable", "auth is unavailable")
	case errors.Is(err, jwt.ErrUnauthorized):
		return routes.Error(401, "unauthorized", "token invalid or expired")
	case errors.Is(err, auth.ErrLockoutMissing), errors.Is(err, auth.ErrLockoutKeyRequired),
		errors.Is(err, jwt.ErrManagerMisconfigured), errors.Is(err, jwt.ErrUserIDRequired), errors.Is(err, jwt.ErrSessionIDRequired):
		return Misconfigured()
	default:
		return routes.Error(500, "auth_error", "auth failed")
	}
}

// Misconfigured returns the public configuration error.
// Misconfigured 返回公开的配置错误。
func Misconfigured() error { return routes.Error(500, "auth_misconfigured", "auth is misconfigured") }

// WriteError writes a mapped authentication failure from middleware.
// WriteError 在中间件中写入映射后的认证错误。
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := errors.AsType[*httproute.Error](err); ok {
		httproute.AllowEarlyResponse(w, r)
		response.WriteJSON(w, e.Status, e.Body)
	}
}

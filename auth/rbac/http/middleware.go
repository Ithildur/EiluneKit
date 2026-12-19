package rbachttp

import (
	"context"
	"errors"
	"net/http"
	"strings"

	authcore "github.com/Ithildur/EiluneKit/auth"
	authjwt "github.com/Ithildur/EiluneKit/auth/jwt"
	corerbac "github.com/Ithildur/EiluneKit/auth/rbac"
	authstore "github.com/Ithildur/EiluneKit/auth/store"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
)

// Authenticator authenticates bearer tokens.
// Authenticator 校验 bearer token。
type Authenticator interface {
	AuthenticateBearer(ctx context.Context, token string) (authcore.Principal, bool, error)
}

// Middleware builds RBAC route middleware.
// Middleware 构造 RBAC 路由中间件。
type Middleware struct {
	Auth  Authenticator
	Roles corerbac.RolePolicy
}

// NewMiddleware returns RBAC middleware helpers.
// NewMiddleware 返回 RBAC middleware 辅助工具。
func NewMiddleware(auth Authenticator, roles corerbac.RolePolicy) Middleware {
	if roles == nil {
		roles = corerbac.ExactRolePolicy{}
	}
	return Middleware{Auth: auth, Roles: roles}
}

// RequireAuth requires any authenticated principal.
// RequireAuth 要求任意已认证主体。
func (m Middleware) RequireAuth() func(http.Handler) http.Handler {
	return m.require(func(authcore.Principal) bool { return true })
}

// RequireRole requires a role allowed by the configured RolePolicy.
// RequireRole 要求配置的 RolePolicy 允许该角色。
func (m Middleware) RequireRole(role string) func(http.Handler) http.Handler {
	return m.RequireAnyRole(role)
}

// RequireAnyRole requires at least one allowed role.
// RequireAnyRole 要求至少一个被允许的角色。
func (m Middleware) RequireAnyRole(roles ...string) func(http.Handler) http.Handler {
	required := make([]string, 0, len(roles))
	for _, role := range roles {
		if role = strings.TrimSpace(role); role != "" {
			required = append(required, role)
		}
	}
	if len(required) == 0 {
		return invalidRequirement
	}
	policy := m.rolePolicy()
	return m.require(func(p authcore.Principal) bool {
		for _, role := range required {
			if policy.Allows(p.Role, role) {
				return true
			}
		}
		return false
	})
}

// RequireScope requires a scope.
// RequireScope 要求指定 scope。
func (m Middleware) RequireScope(scope string) func(http.Handler) http.Handler {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return invalidRequirement
	}
	return m.require(func(p authcore.Principal) bool {
		return p.HasScope(scope)
	})
}

// RequireRoleAndScope requires both a role and a scope.
// RequireRoleAndScope 同时要求角色与 scope。
func (m Middleware) RequireRoleAndScope(role, scope string) func(http.Handler) http.Handler {
	role = strings.TrimSpace(role)
	scope = strings.TrimSpace(scope)
	if role == "" || scope == "" {
		return invalidRequirement
	}
	policy := m.rolePolicy()
	return m.require(func(p authcore.Principal) bool {
		return policy.Allows(p.Role, role) && p.HasScope(scope)
	})
}

func invalidRequirement(http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeAuthMisconfigured(w)
	})
}

func (m Middleware) require(allowed func(authcore.Principal) bool) routes.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ctx, err := m.principal(r.Context(), r.Header.Get("Authorization"))
			if err != nil {
				writeAuthFailure(w, err)
				return
			}
			if !allowed(p) {
				writeForbidden(w)
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

var errMissingBearer = errors.New("missing or invalid bearer token")

func (m Middleware) principal(ctx context.Context, header string) (authcore.Principal, context.Context, error) {
	if p, ok := authcore.PrincipalFromContext(ctx); ok {
		return p, routes.WithAuthenticated(ctx), nil
	}
	if m.Auth == nil {
		return authcore.Principal{}, nil, corerbac.ErrServiceMisconfigured
	}
	token, ok := parseBearerHeader(header)
	if !ok {
		return authcore.Principal{}, nil, errMissingBearer
	}
	p, ok, err := m.Auth.AuthenticateBearer(ctx, token)
	if err != nil {
		return authcore.Principal{}, nil, err
	}
	if !ok {
		return authcore.Principal{}, nil, authjwt.ErrUnauthorized
	}
	return p, routes.WithAuthenticated(authcore.WithPrincipal(ctx, p)), nil
}

func (m Middleware) rolePolicy() corerbac.RolePolicy {
	if m.Roles == nil {
		return corerbac.ExactRolePolicy{}
	}
	return m.Roles
}

func parseBearerHeader(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

func writeAuthFailure(w http.ResponseWriter, err error) {
	status, code, message := authFailure(err)
	response.WriteJSONError(w, status, code, message)
}

func authFailure(err error) (int, string, string) {
	switch {
	case errors.Is(err, errMissingBearer):
		return http.StatusUnauthorized, "unauthorized", errMissingBearer.Error()
	case errors.Is(err, corerbac.ErrLoginLocked), errors.Is(err, corerbac.ErrLockoutCapacity), errors.Is(err, authstore.ErrSessionLimitReached):
		return http.StatusUnauthorized, "unauthorized", "invalid credentials"
	case errors.Is(err, authjwt.ErrStoreUnavailable):
		return http.StatusServiceUnavailable, "auth_unavailable", "auth is unavailable"
	case errors.Is(err, authjwt.ErrUnauthorized):
		return http.StatusUnauthorized, "unauthorized", "token invalid or expired"
	case errors.Is(err, corerbac.ErrEventFailed):
		return http.StatusInternalServerError, "auth_event_error", "auth event failed"
	case isAuthMisconfigured(err):
		return http.StatusInternalServerError, "auth_misconfigured", "auth is misconfigured"
	default:
		return http.StatusInternalServerError, "auth_error", "auth failed"
	}
}

func isAuthMisconfigured(err error) bool {
	return errors.Is(err, corerbac.ErrServiceMisconfigured) ||
		errors.Is(err, corerbac.ErrUserStoreMissing) ||
		errors.Is(err, corerbac.ErrPasswordVerifierMissing) ||
		errors.Is(err, corerbac.ErrTokenManagerMissing) ||
		errors.Is(err, corerbac.ErrAPITokenStoreMissing) ||
		errors.Is(err, corerbac.ErrUserIDRequired) ||
		errors.Is(err, corerbac.ErrLockoutMissing) ||
		errors.Is(err, corerbac.ErrLockoutKeyRequired) ||
		errors.Is(err, authjwt.ErrManagerMisconfigured) ||
		errors.Is(err, authjwt.ErrUserIDRequired) ||
		errors.Is(err, authjwt.ErrSessionIDRequired)
}

func writeAuthMisconfigured(w http.ResponseWriter) {
	response.WriteJSONError(w, http.StatusInternalServerError, "auth_misconfigured", "auth is misconfigured")
}

func writeForbidden(w http.ResponseWriter) {
	response.WriteJSONError(w, http.StatusForbidden, "forbidden", "forbidden")
}

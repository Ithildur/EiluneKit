package rbachttp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	authcore "github.com/Ithildur/EiluneKit/auth"
	authhttp "github.com/Ithildur/EiluneKit/auth/http"
	corerbac "github.com/Ithildur/EiluneKit/auth/rbac"
	captchahttp "github.com/Ithildur/EiluneKit/captcha/http"
	"github.com/Ithildur/EiluneKit/clientip"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/authroute"
	"github.com/Ithildur/EiluneKit/internal/routepath"

	"github.com/go-chi/chi/v5"
)

// Handler serves JSON bearer RBAC auth endpoints.
// Handler 提供 JSON bearer RBAC 认证端点。
type Handler struct {
	auth       *corerbac.Service
	options    Options
	middleware Middleware
	captcha    routes.Middleware
}

type loginRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password" jsonschema:"writeOnly=true"`
	Persistence string `json:"persistence" jsonschema:"enum=persistent,enum=session"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token" jsonschema:"writeOnly=true"`
}

type logoutRequest refreshRequest

type tokenResponse struct {
	AccessToken      string             `json:"access_token"`
	RefreshToken     string             `json:"refresh_token"`
	AccessExpiresAt  string             `json:"access_expires_at" jsonschema:"format=date-time"`
	RefreshExpiresAt string             `json:"refresh_expires_at" jsonschema:"format=date-time"`
	SessionOnly      bool               `json:"session_only"`
	User             authcore.Principal `json:"user"`
}

type principalResponse struct {
	User authcore.Principal `json:"user"`
}

// NewHandler returns a Handler.
// NewHandler 返回 Handler。
func NewHandler(service *corerbac.Service, opts Options) (*Handler, error) {
	if service == nil {
		return nil, corerbac.ErrServiceMisconfigured
	}
	effective := opts.normalized()
	if err := routepath.ValidatePrefix(*effective.BasePath); err != nil {
		return nil, fmt.Errorf("rbac auth: BasePath: %w", err)
	}
	captcha, err := captchahttp.New(effective.Captcha)
	if err != nil {
		return nil, err
	}
	return &Handler{
		auth:       service,
		options:    effective,
		middleware: NewMiddleware(service, effective.RolePolicy),
		captcha:    captcha,
	}, nil
}

// Middleware returns route middleware helpers for this Handler.
// Middleware 返回该 Handler 的路由 middleware 辅助工具。
func (h *Handler) Middleware() Middleware {
	if h == nil {
		return Middleware{}
	}
	return h.middleware
}

// Register mounts the auth routes on r.
// Register 在 r 上挂载认证路由。
func (h *Handler) Register(r chi.Router) error {
	if h == nil {
		return fmt.Errorf("rbac auth: handler is nil")
	}
	return routes.Mount(r, "", h.Routes())
}

// Routes returns the auth routes.
// Routes 返回认证路由。
func (h *Handler) Routes() []routes.Route {
	if h == nil {
		panic("rbac auth: handler is nil")
	}
	authRoutes := routes.NewBlueprint(
		routes.DefaultTags("auth"),
		routes.DefaultAuth(routes.AuthPublic),
	)
	loginOpts := []routes.RouteOption{
		routes.OperationID("rbacLogin"),
		routes.JSONBody(routes.SchemaOf[loginRequest]("RBACLoginRequest"), true),
		routes.JSONResponse(http.StatusOK, "Authenticated", routes.SchemaOf[tokenResponse]("RBACTokenResponse")),
		authroute.Errors(400, 401, 413, 415, 429, 500, 503),
	}
	if rate := authhttp.LoginRateLimit(h.options.RateLimit); rate != nil {
		loginOpts = append(loginOpts, routes.Use(rate))
	}
	jsonBody := routes.Use(middleware.LimitBody(h.options.MaxBodyBytes), middleware.RequireJSONBody)
	loginOpts = append(loginOpts, jsonBody)
	if h.captcha != nil {
		loginOpts = append(loginOpts,
			routes.Use(h.captcha),
			routes.Parameters(routes.Parameter{
				Name: captchahttp.TokenHeader, In: routes.ParameterHeader, Required: true,
				Schema: routes.SchemaOf[string](""),
			}),
			authroute.Errors(403),
		)
	}
	authRoutes.Post("/login", "Login", authroute.JSON(h.handleLogin), loginOpts...)
	authRoutes.Post("/refresh", "Refresh access token", authroute.JSON(h.handleRefresh),
		routes.OperationID("rbacRefresh"),
		routes.JSONBody(routes.SchemaOf[refreshRequest]("RBACRefreshRequest"), true),
		routes.JSONResponse(http.StatusOK, "Access token refreshed", routes.SchemaOf[tokenResponse]("RBACTokenResponse")),
		authroute.Errors(400, 401, 413, 415, 500, 503),
		jsonBody,
	)
	authRoutes.Post("/logout", "Logout", authroute.JSON(h.handleLogout),
		routes.OperationID("rbacLogout"),
		routes.JSONBody(routes.SchemaOf[logoutRequest]("RBACLogoutRequest"), true),
		routes.EmptyResponse(http.StatusNoContent, "Logged out"),
		authroute.Errors(400, 401, 413, 415, 500, 503),
		jsonBody,
	)
	authRoutes.Get("/me", "Current user", h.handleMe,
		routes.OperationID("rbacCurrentPrincipal"),
		routes.JSONResponse(http.StatusOK, "Current principal", routes.SchemaOf[principalResponse]("RBACPrincipalResponse")),
		routes.Auth(routes.AuthRequired),
		authroute.Errors(401, 500, 503),
		routes.Security(authroute.Bearer()),
		routes.Use(h.middleware.RequireAuth()),
	)

	if h.options.Passkeys != nil {
		authRoutes.Add(h.passkeyRoutes()...)
	}
	return authroute.Routes(authRoutes, *h.options.BasePath)
}

func (h *Handler) handleLogin(ctx context.Context, req loginRequest) (tokenResponse, error) {
	persistence := strings.ToLower(strings.TrimSpace(req.Persistence))
	if persistence != "session" && persistence != "persistent" {
		return tokenResponse{}, routes.Error(http.StatusBadRequest, "invalid_persistence", "persistence must be session or persistent")
	}
	lockoutKey, err := h.lockoutKey(routes.HTTP(ctx).Request, req.Username)
	if err != nil {
		return tokenResponse{}, routes.Error(authFailure(err))
	}
	tokens, ok, err := h.auth.Login(ctx, corerbac.LoginRequest{
		Username:    req.Username,
		Password:    req.Password,
		SessionOnly: persistence == "session",
		LockoutKey:  lockoutKey,
	})
	if err != nil {
		return tokenResponse{}, routes.Error(authFailure(err))
	}
	if !ok {
		return tokenResponse{}, routes.Error(http.StatusUnauthorized, "unauthorized", "invalid credentials")
	}
	return responseFromTokens(tokens), nil
}

func (h *Handler) handleRefresh(ctx context.Context, req refreshRequest) (tokenResponse, error) {
	result, ok, err := h.auth.Refresh(ctx, req.RefreshToken)
	if err != nil {
		return tokenResponse{}, refreshFailure(err)
	}
	if !ok {
		return tokenResponse{}, routes.Error(http.StatusUnauthorized, "unauthorized", "refresh token invalid")
	}
	return responseFromTokens(corerbac.Tokens(result)), nil
}

func (h *Handler) handleLogout(ctx context.Context, req logoutRequest) (struct{}, error) {
	if err := h.auth.Logout(ctx, req.RefreshToken); err != nil {
		return struct{}{}, refreshFailure(err)
	}
	return struct{}{}, nil
}

func refreshFailure(err error) error {
	if errors.Is(err, corerbac.ErrRefreshTokenRequired) {
		return routes.Error(http.StatusBadRequest, "missing_refresh_token", "refresh token is required")
	}
	return routes.Error(authFailure(err))
}

func (h *Handler) handleMe(ctx context.Context, _ struct{}) (principalResponse, error) {
	principal, ok := authcore.PrincipalFromContext(ctx)
	if !ok {
		return principalResponse{}, routes.Error(http.StatusUnauthorized, "unauthorized", "authentication required")
	}
	return principalResponse{User: principal}, nil
}

func (h *Handler) lockoutKey(r *http.Request, username string) (string, error) {
	ip, ok := clientip.FromRequest(r, clientip.Options{
		TrustedProxies: h.options.TrustedProxies,
		Headers:        h.options.ClientIPHeaders,
	})
	if !ok {
		return "", corerbac.ErrLockoutKeyRequired
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(username)))
	return "ip:" + ip.String() + "|username-sha256:" + hex.EncodeToString(sum[:]), nil
}

func responseFromTokens(tokens corerbac.Tokens) tokenResponse {
	return tokenResponse{
		AccessToken:      tokens.AccessToken,
		RefreshToken:     tokens.RefreshToken,
		AccessExpiresAt:  formatTime(tokens.AccessExpiresAt),
		RefreshExpiresAt: formatTime(tokens.RefreshExpiresAt),
		SessionOnly:      tokens.SessionOnly,
		User:             tokens.Principal,
	}
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

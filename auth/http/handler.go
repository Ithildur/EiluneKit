package authhttp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"strings"
	"time"
	"uuid"

	"github.com/Ithildur/EiluneKit/auth"
	authjwt "github.com/Ithildur/EiluneKit/auth/jwt"
	authsession "github.com/Ithildur/EiluneKit/auth/session"
	captchahttp "github.com/Ithildur/EiluneKit/captcha/http"
	"github.com/Ithildur/EiluneKit/clientip"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/authroute"
	"github.com/Ithildur/EiluneKit/internal/routepath"

	"github.com/go-chi/chi/v5"
)

// Handler serves auth endpoints.
// Handler 提供认证端点。
type Handler struct {
	service   *auth.Service
	options   Options
	validator AccessTokenValidator
	captcha   routes.Middleware
}

const errAuthMisconfiguredCode = "auth_misconfigured"
const errAuthMisconfiguredMessage = "auth is misconfigured"
const eventRevokeTimeout = 5 * time.Second

// NewHandler returns a Handler.
// Call NewHandler(manager, opts).
// Zero-valued options fall back to DefaultOptions.
// NewHandler 返回 Handler。
// 调用 NewHandler(manager, opts)。
// 零值选项会回退到 DefaultOptions。
func NewHandler(manager TokenManager, opts Options) (*Handler, error) {
	effective := opts.normalized()
	if err := routepath.ValidatePrefix(*effective.BasePath); err != nil {
		return nil, fmt.Errorf("authhttp: BasePath: %w", err)
	}
	captcha, err := captchahttp.New(effective.Captcha)
	if err != nil {
		return nil, err
	}
	service, err := auth.New(manager, effective.LoginAuthenticator)
	if err != nil {
		return nil, err
	}
	return &Handler{
		service:   service,
		options:   effective,
		validator: manager,
		captcha:   captcha,
	}, nil
}

// Register mounts the auth routes on r.
// Call Register(r) to mount routes with their auth middleware.
// Register 在 r 上挂载认证路由。
// 调用 Register(r) 挂载路由及其认证中间件。
func (h *Handler) Register(r chi.Router) error {
	if h == nil {
		return fmt.Errorf("authhttp: handler is nil")
	}
	return routes.Mount(r, "", h.Routes())
}

// Routes returns the auth routes.
// Returned routes already include their auth middleware.
// Nil Handler is invalid and panics.
// Routes 返回认证路由。
// 返回的路由已包含各自的认证中间件。
// Nil Handler 无效，调用时会 panic。
func (h *Handler) Routes() []routes.Route {
	if h == nil {
		panic("authhttp: handler is nil")
	}

	opts := h.options
	authRoutes := routes.NewBlueprint(
		routes.DefaultTags("auth"),
		routes.DefaultAuth(routes.AuthPublic),
	)
	loginOpts := []routes.RouteOption{
		routes.OperationID("authLogin"),
		routes.JSONBody(routes.SchemaOf[loginRequest]("AuthLoginRequest"), true),
		routes.JSONResponse(stdhttp.StatusOK, "Authenticated", routes.SchemaOf[loginResponse]("AuthLoginResponse")),
		authroute.Errors(400, 401, 413, 415, 429, 500, 503),
	}
	if rate := LoginRateLimit(opts.RateLimit); rate != nil {
		loginOpts = append(loginOpts, routes.Use(rate))
	}
	loginOpts = append(loginOpts, routes.Use(middleware.LimitBody(opts.MaxBodyBytes), middleware.RequireJSONBody))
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

	refresh := routes.Use(h.requireRefreshCookie())
	security := refreshSecurity(opts)
	authRoutes.Post("/refresh", "Refresh access token", h.handleRefresh,
		routes.OperationID("authRefresh"),
		routes.JSONResponse(stdhttp.StatusOK, "Access token refreshed", routes.SchemaOf[refreshResponse]("AuthRefreshResponse")),
		routes.Auth(routes.AuthRequired),
		authroute.Errors(401, 500, 503),
		security, refresh,
	)
	authRoutes.Post("/logout", "Logout", h.handleLogout,
		routes.OperationID("authLogout"),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Logged out"),
		routes.Auth(routes.AuthRequired),
		authroute.Errors(401, 500, 503),
		security, refresh,
	)

	sessions := routes.NewBlueprint(
		routes.DefaultAuth(routes.AuthRequired),
		routes.DefaultMiddleware(bearerMiddleware(h.validator, false)),
	)
	bearer := routes.Security(authroute.Bearer())
	sessions.Get("", "List sessions", h.handleListSessions,
		routes.OperationID("authListSessions"),
		routes.JSONResponse(stdhttp.StatusOK, "Sessions", routes.SchemaOf[sessionsResponse]("AuthSessionsResponse")),
		authroute.Errors(401, 500, 501, 503),
		bearer,
	)
	sessions.Delete("/current", "Revoke current session", h.handleDeleteCurrentSession,
		routes.OperationID("authRevokeCurrentSession"),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Current session revoked"),
		authroute.Errors(401, 500, 503),
		bearer,
	)
	sessions.Delete("", "Revoke all sessions for current user", h.handleDeleteAllSessions,
		routes.OperationID("authRevokeAllSessions"),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Sessions revoked"),
		authroute.Errors(401, 500, 503),
		bearer,
	)
	sessions.Delete("/{sid}", "Revoke a specific session for current user", h.handleDeleteSession,
		routes.OperationID("authRevokeSession"),
		routes.Parameters(routes.Parameter{Name: "sid", In: routes.ParameterPath, Required: true, Schema: routes.SchemaOf[string]("")}),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Session revoked"),
		authroute.Errors(400, 401, 500, 503),
		bearer,
	)
	authRoutes.Include("/sessions", sessions)

	if opts.Passkeys != nil {
		authRoutes.Add(h.passkeyRoutes()...)
	}
	return authroute.Routes(authRoutes, *opts.BasePath)
}

func (h *Handler) handleLogin(ctx context.Context, req loginRequest) (loginResponse, error) {
	persistence := strings.ToLower(strings.TrimSpace(req.Persistence))
	if persistence != "session" && persistence != "persistent" {
		return loginResponse{}, routes.Error(stdhttp.StatusBadRequest, "invalid_persistence", "persistence must be session or persistent")
	}
	sessionOnly := persistence == "session"

	lockoutKey, err := h.checkLoginLockout(routes.HTTP(ctx).Request, req.Username)
	if err != nil {
		return loginResponse{}, routes.Error(authFailure(err))
	}

	tokens, ok, err := h.service.Login(ctx, req.Username, req.Password, auth.IssueOptions{
		SessionOnly: sessionOnly,
	})
	if err != nil {
		return loginResponse{}, routes.Error(authFailure(err))
	}
	if !ok {
		if err := h.recordLoginFailure(ctx, lockoutKey); err != nil {
			return loginResponse{}, routes.Error(authFailure(err))
		}
		return loginResponse{}, routes.Error(stdhttp.StatusUnauthorized, "unauthorized", "invalid credentials")
	}
	if err := h.clearLoginLockout(ctx, lockoutKey); err != nil {
		h.revokeIssuedRefresh(ctx, tokens.UserID, tokens.Refresh, "auth_login_lockout_clear_revoke_failed")
		return loginResponse{}, routes.Error(authFailure(err))
	}
	return h.completeLogin(ctx, tokens, req.Username, sessionOnly)
}

func (h *Handler) completeLogin(ctx context.Context, tokens auth.Tokens, username string, sessionOnly bool) (loginResponse, error) {
	if err := h.options.Events.handleLogin(ctx, LoginEvent{
		UserID:           tokens.UserID,
		Username:         username,
		SessionOnly:      sessionOnly,
		AccessExpiresAt:  tokens.AccessExpiresAt,
		RefreshExpiresAt: tokens.RefreshExpiresAt,
	}); err != nil {
		h.logEventError(ctx, "auth_login_event_failed", err, slog.String("user_id", tokens.UserID), slog.Bool("session_only", sessionOnly))
		h.revokeIssuedRefresh(ctx, tokens.UserID, tokens.Refresh, "auth_login_event_revoke_failed")
		return loginResponse{}, routes.Error(stdhttp.StatusInternalServerError, errAuthEventCode, errAuthEventMessage)
	}

	csrf := h.setSessionCookies(ctx, tokens.Refresh, tokens.RefreshExpiresAt, sessionOnly)
	return loginResponse{
		AccessToken: tokens.Access,
		ExpiresAt:   tokens.AccessExpiresAt.Format(time.RFC3339),
		CSRFToken:   csrf,
	}, nil
}

func (h *Handler) checkLoginLockout(r *stdhttp.Request, username string) (string, error) {
	if h.options.LoginLockout == nil {
		return "", nil
	}
	var key string
	if h.options.LoginLockoutKeyFunc != nil {
		key = strings.TrimSpace(h.options.LoginLockoutKeyFunc(r, username))
	} else if ip, ok := clientip.FromRequest(r, clientip.Options{
		TrustedProxies: h.options.TrustedProxies,
		Headers:        h.options.ClientIPHeaders,
	}); ok {
		key = "ip:" + ip.String()
	}
	if key == "" {
		return "", auth.ErrLockoutKeyRequired
	}

	until, locked, err := h.options.LoginLockout.Check(r.Context(), key)
	if err != nil {
		return "", fmt.Errorf("check login lockout: %w", err)
	}
	if locked {
		return "", auth.LockedError{Until: until}
	}
	return key, nil
}

func (h *Handler) recordLoginFailure(ctx context.Context, key string) error {
	if h.options.LoginLockout == nil {
		return nil
	}
	until, locked, err := h.options.LoginLockout.RecordFailure(ctx, key)
	if err != nil {
		return fmt.Errorf("record login failure: %w", err)
	}
	if locked {
		return auth.LockedError{Until: until}
	}
	return nil
}

func (h *Handler) clearLoginLockout(ctx context.Context, key string) error {
	if h.options.LoginLockout == nil {
		return nil
	}
	if err := h.options.LoginLockout.Clear(ctx, key); err != nil {
		return fmt.Errorf("clear login lockout: %w", err)
	}
	return nil
}

func (h *Handler) revokeIssuedRefresh(ctx context.Context, userID, refresh, msg string) {
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventRevokeTimeout)
	defer cancel()
	if revokeErr := h.service.Logout(revokeCtx, refresh); revokeErr != nil {
		h.logEventError(ctx, msg, revokeErr, slog.String("user_id", userID))
	}
}

func (h *Handler) logEventError(ctx context.Context, msg string, err error, attrs ...slog.Attr) {
	if h.options.Logger == nil {
		return
	}
	attrs = append(attrs, slog.Any("error", err))
	h.options.Logger.LogAttrs(ctx, slog.LevelError, msg, attrs...)
}

func (h *Handler) handleRefresh(ctx context.Context, _ struct{}) (refreshResponse, error) {
	refresh, ok := refreshTokenFromContext(ctx)
	if !ok {
		return refreshResponse{}, authMisconfigured()
	}
	result, ok, err := h.service.Refresh(ctx, refresh)
	if err != nil {
		return refreshResponse{}, routes.Error(authFailure(err))
	}
	if !ok {
		return refreshResponse{}, routes.Error(stdhttp.StatusUnauthorized, "unauthorized", "refresh token invalid")
	}
	csrf := h.setSessionCookies(ctx, result.Refresh, result.RefreshExpiresAt, result.SessionOnly)
	return refreshResponse{
		AccessToken: result.Access,
		ExpiresAt:   result.AccessExpiresAt.Format(time.RFC3339),
		CSRFToken:   csrf,
	}, nil
}

func (h *Handler) handleLogout(ctx context.Context, _ struct{}) (struct{}, error) {
	refresh, ok := refreshTokenFromContext(ctx)
	if !ok {
		return struct{}{}, authMisconfigured()
	}
	if err := h.service.Logout(ctx, refresh); err != nil && !errors.Is(err, authjwt.ErrUnauthorized) {
		return struct{}{}, routes.Error(authFailure(err))
	}
	h.clearSessionCookies(ctx)
	return struct{}{}, nil
}

func (h *Handler) handleListSessions(ctx context.Context, _ struct{}) (sessionsResponse, error) {
	claims, ok := authjwt.ClaimsFromContext(ctx)
	if !ok {
		return sessionsResponse{}, authMisconfigured()
	}
	sessions, err := h.service.Sessions(ctx, claims.Subject)
	if errors.Is(err, auth.ErrSessionListUnsupported) {
		return sessionsResponse{}, routes.Error(stdhttp.StatusNotImplemented, "session_list_unsupported", "session listing is unsupported")
	}
	if err != nil {
		return sessionsResponse{}, routes.Error(authFailure(err))
	}
	payload := sessionsResponse{
		Sessions: make([]sessionResponse, 0, len(sessions)),
	}
	for _, session := range sessions {
		payload.Sessions = append(payload.Sessions, sessionResponse{
			ID:          session.ID,
			ExpiresAt:   session.ExpiresAt.UTC().Format(time.RFC3339),
			SessionOnly: session.SessionOnly,
			Current:     session.ID == claims.SessionID,
		})
	}

	return payload, nil
}

func (h *Handler) handleDeleteCurrentSession(ctx context.Context, _ struct{}) (struct{}, error) {
	claims, ok := authjwt.ClaimsFromContext(ctx)
	if !ok {
		return struct{}{}, authMisconfigured()
	}
	return struct{}{}, h.revokeSession(ctx, claims, claims.SessionID)
}

func (h *Handler) handleDeleteAllSessions(ctx context.Context, _ struct{}) (struct{}, error) {
	claims, ok := authjwt.ClaimsFromContext(ctx)
	if !ok {
		return struct{}{}, authMisconfigured()
	}
	if err := h.service.RevokeAllSessions(ctx, claims.Subject); err != nil {
		return struct{}{}, routes.Error(authFailure(err))
	}
	h.clearSessionCookies(ctx)
	return struct{}{}, nil
}

func (h *Handler) handleDeleteSession(ctx context.Context, _ struct{}) (struct{}, error) {
	claims, ok := authjwt.ClaimsFromContext(ctx)
	if !ok {
		return struct{}{}, authMisconfigured()
	}
	id := strings.TrimSpace(chi.URLParam(routes.HTTP(ctx).Request, "sid"))
	if id == "" {
		return struct{}{}, routes.Error(stdhttp.StatusBadRequest, "invalid_session", "session id is required")
	}
	return struct{}{}, h.revokeSession(ctx, claims, id)
}

func (h *Handler) revokeSession(ctx context.Context, claims authjwt.Claims, id string) error {
	if _, err := h.service.RevokeSession(ctx, claims.Subject, id); err != nil {
		return routes.Error(authFailure(err))
	}
	if id == claims.SessionID {
		h.clearSessionCookies(ctx)
	}
	return nil
}

func authMisconfigured() error {
	return routes.Error(stdhttp.StatusInternalServerError, errAuthMisconfiguredCode, errAuthMisconfiguredMessage)
}

func (h *Handler) cookieConfigs(r *stdhttp.Request, sessionOnly bool) (authsession.CookieConfig, authsession.CookieConfig) {
	cfg := authsession.DefaultCookieConfig(r, authsession.CookieTrustOptions{
		TrustedProxies: h.options.TrustedProxies,
	})
	if h.options.CookieSameSite != 0 {
		cfg.SameSite = h.options.CookieSameSite
	}
	cfg.SessionOnly = sessionOnly

	refresh, csrf := cfg, cfg
	refresh.Name, refresh.Path = h.options.RefreshCookieName, h.options.RefreshCookiePath
	csrf.Name, csrf.Path = h.options.CSRFCookieName, h.options.CSRFCookiePath
	return refresh, csrf
}

func (h *Handler) setSessionCookies(ctx context.Context, token string, exp time.Time, sessionOnly bool) string {
	csrf := uuid.New().String()
	state := routes.HTTP(ctx)
	refreshCfg, csrfCfg := h.cookieConfigs(state.Request, sessionOnly)
	authsession.SetRefreshCookie(state, token, exp, refreshCfg)
	authsession.SetCSRFCookie(state, csrf, exp, csrfCfg)
	return csrf
}

func (h *Handler) clearSessionCookies(ctx context.Context) {
	state := routes.HTTP(ctx)
	refreshCfg, csrfCfg := h.cookieConfigs(state.Request, false)
	authsession.ClearCookie(state, refreshCfg)
	authsession.ClearCookie(state, csrfCfg)
}

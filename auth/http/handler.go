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
	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/routepath"

	"github.com/go-chi/chi/v5"
)

// Handler serves auth endpoints.
// Handler 提供认证端点。
type Handler struct {
	service *auth.Service
	options Options
	bearer  routes.Middleware
	captcha routes.Middleware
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
	effective := DefaultOptions()
	effective = applyOptions(effective, opts)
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
	bearer, err := RequireBearer(manager)
	if err != nil {
		return nil, fmt.Errorf("build bearer middleware: %w", err)
	}

	return &Handler{
		service: service,
		options: effective,
		bearer:  bearer,
		captcha: captcha,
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

	refresh := h.requireRefreshCookie()

	opts := h.options
	var loginChain []func(stdhttp.Handler) stdhttp.Handler
	rateLimitOpts := opts.RateLimit
	if rateLimitOpts != nil && rateLimitOpts.KeyFunc == nil {
		rateLimitOpts = new(*rateLimitOpts)
		if len(rateLimitOpts.TrustedProxies) == 0 {
			rateLimitOpts.TrustedProxies = opts.TrustedProxies
		}
		if rateLimitOpts.ClientIPHeaders == nil {
			rateLimitOpts.ClientIPHeaders = opts.ClientIPHeaders
		}
	}
	if rate := LoginRateLimit(rateLimitOpts); rate != nil {
		loginChain = append(loginChain, rate)
	}
	loginChain = append(loginChain, middleware.LimitBody(opts.MaxBodyBytes))

	authRoutes := routes.NewBlueprintLegacy(
		routes.DefaultTags("auth"),
		routes.DefaultAuth(routes.AuthPublic),
	)
	loginOpts := addErrorResponses([]routes.RouteOption{
		routes.OperationID("authLogin"),
		routes.JSONBody(routes.SchemaOf[loginRequest]("AuthLoginRequest"), true),
		routes.JSONResponse(stdhttp.StatusOK, "Authenticated", routes.SchemaOf[loginResponse]("AuthLoginResponse")),
	},
		stdhttp.StatusBadRequest,
		stdhttp.StatusUnauthorized,
		stdhttp.StatusRequestEntityTooLarge,
		stdhttp.StatusUnsupportedMediaType,
		stdhttp.StatusTooManyRequests,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusServiceUnavailable,
	)
	loginOpts = append(loginOpts,
		routes.Use(loginChain...),
		routes.Use(middleware.RequireJSONBody),
	)
	if h.captcha != nil {
		loginOpts = append(loginOpts,
			routes.Use(h.captcha),
			routes.Parameters(routes.Parameter{
				Name: captchahttp.TokenHeader, In: routes.ParameterHeader, Required: true,
				Schema: routes.SchemaOf[string](""),
			}),
		)
		loginOpts = addErrorResponses(loginOpts, stdhttp.StatusForbidden)
	}
	authRoutes.Post(
		"/login",
		"Login",
		h.handleLogin,
		loginOpts...,
	)
	refreshOpts := addErrorResponses([]routes.RouteOption{
		routes.OperationID("authRefresh"),
		routes.JSONResponse(stdhttp.StatusOK, "Access token refreshed", routes.SchemaOf[refreshResponse]("AuthRefreshResponse")),
		routes.Auth(routes.AuthRequired),
	},
		stdhttp.StatusUnauthorized,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusServiceUnavailable,
	)
	refreshOpts = withRefreshSecurity(refreshOpts, opts)
	refreshOpts = append(refreshOpts, routes.Use(refresh))
	authRoutes.Post(
		"/refresh",
		"Refresh access token",
		h.handleRefresh,
		refreshOpts...,
	)
	logoutOpts := addErrorResponses([]routes.RouteOption{
		routes.OperationID("authLogout"),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Logged out"),
		routes.Auth(routes.AuthRequired),
	},
		stdhttp.StatusUnauthorized,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusServiceUnavailable,
	)
	logoutOpts = withRefreshSecurity(logoutOpts, opts)
	logoutOpts = append(logoutOpts, routes.Use(refresh))
	authRoutes.Post(
		"/logout",
		"Logout",
		h.handleLogout,
		logoutOpts...,
	)

	sessions := routes.NewBlueprintLegacy(
		routes.DefaultAuth(routes.AuthRequired),
		routes.DefaultMiddleware(h.bearer),
	)
	listSessionsOpts := withBearerSecurity(addErrorResponses([]routes.RouteOption{
		routes.OperationID("authListSessions"),
		routes.JSONResponse(stdhttp.StatusOK, "Sessions", routes.SchemaOf[sessionsResponse]("AuthSessionsResponse")),
	},
		stdhttp.StatusUnauthorized,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusNotImplemented,
		stdhttp.StatusServiceUnavailable,
	))
	sessions.Get(
		"",
		"List sessions",
		h.handleListSessions,
		listSessionsOpts...,
	)
	revokeCurrentOpts := withBearerSecurity(addErrorResponses([]routes.RouteOption{
		routes.OperationID("authRevokeCurrentSession"),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Current session revoked"),
	},
		stdhttp.StatusUnauthorized,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusServiceUnavailable,
	))
	sessions.Delete(
		"/current",
		"Revoke current session",
		h.handleDeleteCurrentSession,
		revokeCurrentOpts...,
	)
	revokeAllOpts := withBearerSecurity(addErrorResponses([]routes.RouteOption{
		routes.OperationID("authRevokeAllSessions"),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Sessions revoked"),
	},
		stdhttp.StatusUnauthorized,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusServiceUnavailable,
	))
	sessions.Delete(
		"",
		"Revoke all sessions for current user",
		h.handleDeleteAllSessions,
		revokeAllOpts...,
	)
	revokeSessionOpts := withBearerSecurity(addErrorResponses([]routes.RouteOption{
		routes.OperationID("authRevokeSession"),
		routes.Parameters(routes.Parameter{
			Name:     "sid",
			In:       routes.ParameterPath,
			Required: true,
			Schema:   routes.SchemaOf[string](""),
		}),
		routes.EmptyResponse(stdhttp.StatusNoContent, "Session revoked"),
	},
		stdhttp.StatusBadRequest,
		stdhttp.StatusUnauthorized,
		stdhttp.StatusInternalServerError,
		stdhttp.StatusServiceUnavailable,
	))
	sessions.Delete(
		"/{sid}",
		"Revoke a specific session for current user",
		h.handleDeleteSession,
		revokeSessionOpts...,
	)
	authRoutes.Include("/sessions", sessions)

	if opts.Passkeys != nil {
		authRoutes.Add(h.passkeyRoutes(rateLimitOpts)...)
	}
	return authRoutes.RoutesAt(*opts.BasePath)
}

func (h *Handler) handleLogin(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	defer r.Body.Close()

	var req loginRequest
	if err := decoder.DecodeJSONBody(r, &req); err != nil {
		if errors.Is(err, decoder.ErrBodyTooLarge) {
			response.WriteJSONError(w, stdhttp.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
			return
		}
		response.WriteJSONError(w, stdhttp.StatusBadRequest, "invalid_json", "invalid json")
		return
	}

	sessionOnly, err := loginSessionOnly(req)
	if err != nil {
		response.WriteJSONError(w, stdhttp.StatusBadRequest, "invalid_persistence", "persistence must be session or persistent")
		return
	}

	lockoutKey, err := h.loginLockoutKey(r, req.Username)
	if err != nil {
		writeAuthFailure(w, err)
		return
	}
	if err := h.checkLoginLockout(r.Context(), lockoutKey); err != nil {
		writeAuthFailure(w, err)
		return
	}

	tokens, ok, err := h.service.Login(r.Context(), req.Username, req.Password, auth.IssueOptions{
		SessionOnly: sessionOnly,
	})
	if err != nil {
		writeAuthFailure(w, err)
		return
	}
	if !ok {
		if err := h.recordLoginFailure(r.Context(), lockoutKey); err != nil {
			writeAuthFailure(w, err)
			return
		}
		response.WriteJSONError(w, stdhttp.StatusUnauthorized, "unauthorized", "invalid credentials")
		return
	}
	if err := h.clearLoginLockout(r.Context(), lockoutKey); err != nil {
		h.revokeIssuedRefresh(r.Context(), tokens.UserID, tokens.Refresh, "auth_login_lockout_clear_revoke_failed")
		writeAuthFailure(w, err)
		return
	}
	h.completeLogin(w, r, tokens, req.Username, sessionOnly)
}

func (h *Handler) completeLogin(w stdhttp.ResponseWriter, r *stdhttp.Request, tokens auth.Tokens, username string, sessionOnly bool) {
	if err := h.options.Events.handleLogin(r.Context(), LoginEvent{
		UserID:           tokens.UserID,
		Username:         username,
		SessionOnly:      sessionOnly,
		AccessExpiresAt:  tokens.AccessExpiresAt,
		RefreshExpiresAt: tokens.RefreshExpiresAt,
	}); err != nil {
		h.logEventError(r.Context(), "auth_login_event_failed", err, slog.String("user_id", tokens.UserID), slog.Bool("session_only", sessionOnly))
		h.revokeIssuedRefresh(r.Context(), tokens.UserID, tokens.Refresh, "auth_login_event_revoke_failed")
		writeAuthEventFailure(w)
		return
	}

	csrf := uuid.New().String()
	cfg := h.cookieConfig(r, sessionOnly)
	authsession.SetRefreshCookie(w, tokens.Refresh, tokens.RefreshExpiresAt, withNameAndPath(cfg, h.options.RefreshCookieName, h.options.RefreshCookiePath))
	authsession.SetCSRFCookie(w, csrf, tokens.RefreshExpiresAt, withNameAndPath(cfg, h.options.CSRFCookieName, h.options.CSRFCookiePath))

	response.WriteJSON(w, stdhttp.StatusOK, loginResponse{
		AccessToken: tokens.Access,
		ExpiresAt:   tokens.AccessExpiresAt.Format(time.RFC3339),
		CSRFToken:   csrf,
	})
}

func (h *Handler) loginLockoutKey(r *stdhttp.Request, username string) (string, error) {
	if h.options.LoginLockout == nil {
		return "", nil
	}
	if h.options.LoginLockoutKeyFunc != nil {
		key := strings.TrimSpace(h.options.LoginLockoutKeyFunc(r, username))
		if key == "" {
			return "", auth.ErrLockoutKeyRequired
		}
		return key, nil
	}
	ip, ok := clientip.FromRequest(r, clientip.Options{
		TrustedProxies: h.options.TrustedProxies,
		Headers:        h.options.ClientIPHeaders,
	})
	if !ok {
		return "", auth.ErrLockoutKeyRequired
	}
	return "ip:" + ip.String(), nil
}

func (h *Handler) checkLoginLockout(ctx context.Context, key string) error {
	if h.options.LoginLockout == nil {
		return nil
	}
	until, locked, err := h.options.LoginLockout.Check(ctx, key)
	if err != nil {
		return fmt.Errorf("check login lockout: %w", err)
	}
	if locked {
		return auth.LockedError{Until: until}
	}
	return nil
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

func (h *Handler) handleRefresh(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	refresh, ok := refreshTokenFromContext(r.Context())
	if !ok {
		writeAuthMisconfigured(w)
		return
	}

	result, ok, err := h.service.Refresh(r.Context(), refresh)
	if err != nil {
		writeAuthFailure(w, err)
		return
	}
	if !ok {
		response.WriteJSONError(w, stdhttp.StatusUnauthorized, "unauthorized", "refresh token invalid")
		return
	}

	csrf := uuid.New().String()
	cfg := h.cookieConfig(r, result.SessionOnly)
	authsession.SetRefreshCookie(w, result.Refresh, result.RefreshExpiresAt, withNameAndPath(cfg, h.options.RefreshCookieName, h.options.RefreshCookiePath))
	authsession.SetCSRFCookie(w, csrf, result.RefreshExpiresAt, withNameAndPath(cfg, h.options.CSRFCookieName, h.options.CSRFCookiePath))

	response.WriteJSON(w, stdhttp.StatusOK, refreshResponse{
		AccessToken: result.Access,
		ExpiresAt:   result.AccessExpiresAt.Format(time.RFC3339),
		CSRFToken:   csrf,
	})
}

func (h *Handler) handleLogout(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	refresh, ok := refreshTokenFromContext(r.Context())
	if !ok {
		writeAuthMisconfigured(w)
		return
	}

	if err := h.service.Logout(r.Context(), refresh); err != nil && !errors.Is(err, authjwt.ErrUnauthorized) {
		writeAuthFailure(w, err)
		return
	}

	h.clearSessionCookies(w, r)
	w.WriteHeader(stdhttp.StatusNoContent)
}

func (h *Handler) handleListSessions(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	claims, ok := h.authenticatedClaims(w, r)
	if !ok {
		return
	}
	sessions, err := h.service.Sessions(r.Context(), claims.Subject)
	if errors.Is(err, auth.ErrSessionListUnsupported) {
		response.WriteJSONError(w, stdhttp.StatusNotImplemented, "session_list_unsupported", "session listing is unsupported")
		return
	}
	if err != nil {
		writeAuthFailure(w, err)
		return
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
	response.WriteJSON(w, stdhttp.StatusOK, payload)
}

func (h *Handler) handleDeleteCurrentSession(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	claims, ok := h.authenticatedClaims(w, r)
	if !ok {
		return
	}
	if _, err := h.service.RevokeSession(r.Context(), claims.Subject, claims.SessionID); err != nil {
		writeAuthFailure(w, err)
		return
	}
	h.clearSessionCookies(w, r)
	w.WriteHeader(stdhttp.StatusNoContent)
}

func (h *Handler) handleDeleteAllSessions(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	claims, ok := h.authenticatedClaims(w, r)
	if !ok {
		return
	}
	if err := h.service.RevokeAllSessions(r.Context(), claims.Subject); err != nil {
		writeAuthFailure(w, err)
		return
	}
	h.clearSessionCookies(w, r)
	w.WriteHeader(stdhttp.StatusNoContent)
}

func (h *Handler) handleDeleteSession(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	claims, ok := h.authenticatedClaims(w, r)
	if !ok {
		return
	}
	sessionID := chi.URLParam(r, "sid")
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		response.WriteJSONError(w, stdhttp.StatusBadRequest, "invalid_session", "session id is required")
		return
	}
	if _, err := h.service.RevokeSession(r.Context(), claims.Subject, sessionID); err != nil {
		writeAuthFailure(w, err)
		return
	}
	if sessionID == claims.SessionID {
		h.clearSessionCookies(w, r)
	}
	w.WriteHeader(stdhttp.StatusNoContent)
}

func (h *Handler) authenticatedClaims(w stdhttp.ResponseWriter, r *stdhttp.Request) (authjwt.Claims, bool) {
	if claims, ok := authjwt.ClaimsFromContext(r.Context()); ok {
		return claims, true
	}
	writeAuthMisconfigured(w)
	return authjwt.Claims{}, false
}

func (h *Handler) cookieConfig(r *stdhttp.Request, sessionOnly bool) authsession.CookieConfig {
	cfg := authsession.DefaultCookieConfig(r, authsession.CookieTrustOptions{
		TrustedProxies: h.options.TrustedProxies,
	})
	if h.options.CookieSameSite != 0 {
		cfg.SameSite = h.options.CookieSameSite
	}
	cfg.SessionOnly = sessionOnly
	return cfg
}

func (h *Handler) clearSessionCookies(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	cfg := h.cookieConfig(r, false)
	authsession.ClearCookie(w, withNameAndPath(cfg, h.options.RefreshCookieName, h.options.RefreshCookiePath))
	authsession.ClearCookie(w, withNameAndPath(cfg, h.options.CSRFCookieName, h.options.CSRFCookiePath))
}

func withNameAndPath(base authsession.CookieConfig, name, path string) authsession.CookieConfig {
	base.Name = name
	base.Path = path
	return base
}

func writeAuthMisconfigured(w stdhttp.ResponseWriter) {
	response.WriteJSONError(w, stdhttp.StatusInternalServerError, errAuthMisconfiguredCode, errAuthMisconfiguredMessage)
}

func loginSessionOnly(req loginRequest) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(req.Persistence)) {
	case "session":
		return true, nil
	case "persistent":
		return false, nil
	default:
		return false, errors.New("invalid persistence")
	}
}

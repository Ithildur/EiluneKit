package authhttp_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	authcore "github.com/Ithildur/EiluneKit/auth"
	authhttp "github.com/Ithildur/EiluneKit/auth/http"
	authjwt "github.com/Ithildur/EiluneKit/auth/jwt"
	authsession "github.com/Ithildur/EiluneKit/auth/session"
	"github.com/Ithildur/EiluneKit/http/response"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/tools/openapi"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
)

type stubManager struct {
	issueAccess      string
	issueRefresh     string
	issueAccessExp   time.Time
	issueRefreshExp  time.Time
	issueErr         error
	issueCalls       int
	issueLastUserID  string
	issueLastOptions authcore.IssueOptions

	rotateResult authcore.RefreshResult
	rotateOK     bool
	rotateErr    error

	revokeErr           error
	revokeRefresh       string
	revokeCtxErr        error
	revokeSessionOK     bool
	revokeSessionErr    error
	revokeSessionUserID string
	revokeSessionID     string
	revokeAllErr        error
	revokeAllUserID     string

	sessions       []authcore.SessionInfo
	sessionsErr    error
	sessionsUserID string

	validateAccessClaims authjwt.Claims
	validateAccessOK     bool
	validateAccessErr    error
	validateAccessCalls  int
	validateAccessToken  string
}

func (s *stubManager) IssueSessionTokens(ctx context.Context, userID string, opts authcore.IssueOptions) (string, time.Time, string, time.Time, error) {
	s.issueCalls++
	s.issueLastUserID = userID
	s.issueLastOptions = opts
	return s.issueAccess, s.issueAccessExp, s.issueRefresh, s.issueRefreshExp, s.issueErr
}

func (s *stubManager) RotateRefreshTokensIf(context.Context, string, func(string) (bool, error)) (authcore.RefreshResult, bool, error) {
	return s.rotateResult, s.rotateOK, s.rotateErr
}

func (s *stubManager) RevokeRefresh(ctx context.Context, refresh string) error {
	s.revokeRefresh = refresh
	s.revokeCtxErr = ctx.Err()
	return s.revokeErr
}

func (s *stubManager) RevokeSession(ctx context.Context, userID, sessionID string) (bool, error) {
	s.revokeSessionUserID = userID
	s.revokeSessionID = sessionID
	return s.revokeSessionOK, s.revokeSessionErr
}

func (s *stubManager) RevokeAllSessions(ctx context.Context, userID string) error {
	s.revokeAllUserID = userID
	return s.revokeAllErr
}

func (s *stubManager) Sessions(ctx context.Context, userID string) ([]authcore.SessionInfo, error) {
	s.sessionsUserID = userID
	return append([]authcore.SessionInfo(nil), s.sessions...), s.sessionsErr
}

func (s *stubManager) ValidateAccessToken(ctx context.Context, token string) (authjwt.Claims, bool, error) {
	s.validateAccessCalls++
	s.validateAccessToken = token
	if s.validateAccessOK {
		return s.validateAccessClaims, true, nil
	}
	return authjwt.Claims{}, false, s.validateAccessErr
}

func newRouter(t *testing.T, handler *authhttp.Handler) *chi.Mux {
	t.Helper()
	r := chi.NewRouter()
	if err := handler.Register(r); err != nil {
		t.Fatalf("register handler: %v", err)
	}
	return r
}

func mustNewHandler(t *testing.T, auth authhttp.TokenManager, opts authhttp.Options) *authhttp.Handler {
	t.Helper()
	handler, err := authhttp.NewHandler(auth, opts)
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}
	return handler
}

func mustNewTestRouter(t *testing.T, auth authhttp.TokenManager, opts authhttp.Options) *chi.Mux {
	t.Helper()
	return newRouter(t, mustNewHandler(t, auth, opts))
}

func mustNewStaticPassword(t *testing.T, userID, password string) authhttp.LoginAuthenticator {
	t.Helper()
	authenticator, err := authcore.NewStaticPassword(userID, password)
	if err != nil {
		t.Fatalf("new static password: %v", err)
	}
	return authenticator
}

func stubAuthenticator(expectedUsername, expectedPassword, userID string) authhttp.LoginAuthenticator {
	return authhttp.LoginAuthenticatorFunc(func(ctx context.Context, username, password string) (string, bool, error) {
		return userID, username == expectedUsername && password == expectedPassword, nil
	})
}

func testOptions(authenticator authhttp.LoginAuthenticator) authhttp.Options {
	return authhttp.Options{
		LoginAuthenticator: authenticator,
		RateLimit:          &authhttp.RateLimitOptions{Disabled: true},
	}
}

func issuingManager(now time.Time) *stubManager {
	return &stubManager{
		issueAccess:     "access",
		issueRefresh:    "refresh",
		issueAccessExp:  now.Add(time.Hour),
		issueRefreshExp: now.Add(24 * time.Hour),
	}
}

func authenticatedManager() *stubManager {
	return &stubManager{
		validateAccessOK: true,
		validateAccessClaims: authjwt.Claims{
			SessionID:        "sid-1",
			RegisteredClaims: jwtRegisteredClaims("user-1"),
		},
	}
}

func serve(r http.Handler, method, path, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestLogin(t *testing.T) {
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		opts := testOptions(authhttp.LoginAuthenticatorFunc(func(request context.Context, _, _ string) (string, bool, error) {
			cancel()
			child, stop := context.WithCancel(request)
			stop()
			return "", false, child.Err()
		}))
		manager := &stubManager{}
		r := mustNewTestRouter(t, manager, opts)
		req := httptest.NewRequestWithContext(ctx, "POST", "/auth/login", strings.NewReader(`{"persistence":"session"}`))
		req.Header.Set("Content-Type", "application/json")
		var rec httptest.ResponseRecorder
		r.ServeHTTP(&rec, req)
		if rec.Code != 0 || manager.issueCalls != 0 {
			t.Fatalf("canceled login: status=%d issued=%d", rec.Code, manager.issueCalls)
		}
		w := serve(r, "POST", "/auth/login", `{"persistence":"session"}`, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
		})
		assertErrorResponse(t, w, 500, "auth_error", "auth failed")
	})

	t.Run("success", func(t *testing.T) {
		now := time.Now().UTC()
		manager := issuingManager(now)
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"persistent"}`, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
		}
		if manager.issueLastUserID != "user-1" {
			t.Fatalf("expected issued user id user-1, got %q", manager.issueLastUserID)
		}

		var payload map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if payload["access_token"] != "access" {
			t.Fatalf("expected access_token access, got %q", payload["access_token"])
		}
		cookies := rec.Result().Cookies()
		refresh := cookieByName(cookies, authsession.DefaultRefreshCookieName)
		csrf := cookieByName(cookies, authsession.DefaultCSRFCookieName)
		assertPersistentCookie(t, refresh)
		assertPersistentCookie(t, csrf)
		if !refresh.HttpOnly || csrf.HttpOnly {
			t.Fatalf("unexpected HttpOnly flags: refresh=%t csrf=%t", refresh.HttpOnly, csrf.HttpOnly)
		}
		if manager.issueLastOptions.SessionOnly {
			t.Fatal("expected persistent login to keep session_only disabled")
		}
	})

	t.Run("login_events", func(t *testing.T) {
		now := time.Now().UTC()
		manager := issuingManager(now)
		opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
		var loginEvent authhttp.LoginEvent
		opts.Events.Login = func(ctx context.Context, e authhttp.LoginEvent) error {
			loginEvent = e
			return nil
		}
		r := mustNewTestRouter(t, manager, opts)

		rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"session"}`, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
		}
		if loginEvent.UserID != "user-1" || loginEvent.Username != "admin" || !loginEvent.SessionOnly {
			t.Fatalf("unexpected login event: %#v", loginEvent)
		}
		if !loginEvent.AccessExpiresAt.Equal(manager.issueAccessExp) || !loginEvent.RefreshExpiresAt.Equal(manager.issueRefreshExp) {
			t.Fatalf("unexpected login event expirations: %#v", loginEvent)
		}
	})

	t.Run("login_event_error", func(t *testing.T) {
		now := time.Now().UTC()
		manager := issuingManager(now)
		manager.revokeErr = errors.New("store unavailable")
		opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
		var logs bytes.Buffer
		opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		opts.Events.Login = func(ctx context.Context, e authhttp.LoginEvent) error {
			return errors.New("audit unavailable")
		}
		r := mustNewTestRouter(t, manager, opts)

		rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"persistent"}`, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
		})

		assertErrorResponse(t, rec, http.StatusInternalServerError, "auth_event_error", "auth event failed")
		if manager.issueCalls != 1 {
			t.Fatalf("expected one token issue call, got %d", manager.issueCalls)
		}
		if manager.revokeRefresh != "refresh" {
			t.Fatalf("expected issued refresh token to be revoked, got %q", manager.revokeRefresh)
		}
		logText := logs.String()
		if !strings.Contains(logText, "auth_login_event_failed") || !strings.Contains(logText, "auth_login_event_revoke_failed") {
			t.Fatalf("expected hook and revoke failures to be logged, got %q", logText)
		}
	})

	t.Run("login_event_error_revoke_ignores_request_cancellation", func(t *testing.T) {
		now := time.Now().UTC()
		manager := issuingManager(now)
		opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
		opts.Events.Login = func(ctx context.Context, e authhttp.LoginEvent) error {
			return ctx.Err()
		}
		r := mustNewTestRouter(t, manager, opts)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/auth/login", strings.NewReader(`{"username":"admin","password":"secret","persistence":"persistent"}`))
		req.Header.Set("Content-Type", "application/json")
		var rec httptest.ResponseRecorder
		r.ServeHTTP(&rec, req)

		if rec.Code != 0 || rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("cancellation wrote a response: %d %v", rec.Code, rec.Header())
		}
		if manager.revokeRefresh != "refresh" {
			t.Fatalf("expected issued refresh token to be revoked, got %q", manager.revokeRefresh)
		}
		if manager.revokeCtxErr != nil {
			t.Fatalf("expected revoke context to ignore request cancellation, got %v", manager.revokeCtxErr)
		}
	})

	t.Run("session_persistence", func(t *testing.T) {
		now := time.Now().UTC()
		manager := issuingManager(now)
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"session"}`, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
		}
		if !manager.issueLastOptions.SessionOnly {
			t.Fatal("expected session persistence to propagate session_only")
		}
		assertSessionCookie(t, cookieByName(rec.Result().Cookies(), authsession.DefaultRefreshCookieName))
		assertSessionCookie(t, cookieByName(rec.Result().Cookies(), authsession.DefaultCSRFCookieName))
	})

	t.Run("invalid_credentials", func(t *testing.T) {
		r := mustNewTestRouter(t, &stubManager{}, testOptions(stubAuthenticator("admin", "secret", "user-1")))
		rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"wrong","persistence":"persistent"}`, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
		})
		assertErrorResponse(t, rec, http.StatusUnauthorized, "unauthorized", "invalid credentials")
	})

	t.Run("error_responses", func(t *testing.T) {
		tests := []struct {
			name       string
			build      func(t *testing.T) *authhttp.Handler
			body       string
			wantStatus int
			wantCode   string
			wantMsg    string
		}{
			{
				name: "invalid_json",
				build: func(t *testing.T) *authhttp.Handler {
					return mustNewHandler(t, &stubManager{}, testOptions(stubAuthenticator("admin", "secret", "user-1")))
				},
				body:       `{"username":"admin"`,
				wantStatus: http.StatusBadRequest,
				wantCode:   "invalid_json",
				wantMsg:    "invalid json",
			},
			{
				name: "body_too_large",
				build: func(t *testing.T) *authhttp.Handler {
					opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
					opts.MaxBodyBytes = 8
					return mustNewHandler(t, &stubManager{}, opts)
				},
				body:       `{"username":"admin","password":"secret","persistence":"persistent"}`,
				wantStatus: http.StatusRequestEntityTooLarge,
				wantCode:   "body_too_large",
				wantMsg:    "request body too large",
			},
			{
				name: "authenticator_error",
				build: func(t *testing.T) *authhttp.Handler {
					return mustNewHandler(t, &stubManager{}, testOptions(authhttp.LoginAuthenticatorFunc(func(ctx context.Context, username, password string) (string, bool, error) {
						return "", false, errors.New("backend unavailable")
					})))
				},
				body:       `{"username":"admin","password":"secret","persistence":"persistent"}`,
				wantStatus: http.StatusInternalServerError,
				wantCode:   "auth_error",
				wantMsg:    "auth failed",
			},
			{
				name: "authenticator_contract_violation",
				build: func(t *testing.T) *authhttp.Handler {
					return mustNewHandler(t, &stubManager{}, testOptions(authhttp.LoginAuthenticatorFunc(func(ctx context.Context, username, password string) (string, bool, error) {
						return "", true, nil
					})))
				},
				body:       `{"username":"admin","password":"secret","persistence":"persistent"}`,
				wantStatus: http.StatusInternalServerError,
				wantCode:   "auth_misconfigured",
				wantMsg:    "auth is misconfigured",
			},
			{
				name: "login_lockout_empty_key",
				build: func(t *testing.T) *authhttp.Handler {
					opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
					opts.LoginLockout = authcore.NewMemoryLockout(authcore.MemoryLockoutOptions{})
					opts.LoginLockoutKeyFunc = func(*http.Request, string) string { return " " }
					return mustNewHandler(t, &stubManager{}, opts)
				},
				body:       `{"username":"admin","password":"secret","persistence":"persistent"}`,
				wantStatus: http.StatusInternalServerError,
				wantCode:   "auth_misconfigured",
				wantMsg:    "auth is misconfigured",
			},
			{
				name: "missing_persistence",
				build: func(t *testing.T) *authhttp.Handler {
					return mustNewHandler(t, &stubManager{}, testOptions(stubAuthenticator("admin", "secret", "user-1")))
				},
				body:       `{"username":"admin","password":"secret"}`,
				wantStatus: http.StatusBadRequest,
				wantCode:   "invalid_persistence",
				wantMsg:    "persistence must be session or persistent",
			},
			{
				name: "invalid_persistence",
				build: func(t *testing.T) *authhttp.Handler {
					return mustNewHandler(t, &stubManager{}, testOptions(stubAuthenticator("admin", "secret", "user-1")))
				},
				body:       `{"username":"admin","password":"secret","persistence":"weekly"}`,
				wantStatus: http.StatusBadRequest,
				wantCode:   "invalid_persistence",
				wantMsg:    "persistence must be session or persistent",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				r := newRouter(t, tc.build(t))
				rec := serve(r, http.MethodPost, "/auth/login", tc.body, func(req *http.Request) {
					req.Header.Set("Content-Type", "application/json")
				})
				assertErrorResponse(t, rec, tc.wantStatus, tc.wantCode, tc.wantMsg)
			})
		}
	})
}

func TestLoginLockoutRecordsFailuresAndClearsAfterSuccess(t *testing.T) {
	now := time.Now().UTC()
	manager := issuingManager(now)
	opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
	opts.LoginLockout = authcore.NewMemoryLockout(authcore.MemoryLockoutOptions{
		MaxFailures: 2,
		Window:      time.Minute,
		Lockout:     time.Minute,
	})
	r := mustNewTestRouter(t, manager, opts)

	login := func(password string) *httptest.ResponseRecorder {
		body := `{"username":"admin","password":"` + password + `","persistence":"persistent"}`
		return serve(r, http.MethodPost, "/auth/login", body, func(req *http.Request) {
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "192.0.2.10:1234"
		})
	}

	assertErrorResponse(t, login("wrong"), http.StatusUnauthorized, "unauthorized", "invalid credentials")
	if rec := login("secret"); rec.Code != http.StatusOK {
		t.Fatalf("expected successful login to clear lockout state, got %d body=%s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, login("wrong"), http.StatusUnauthorized, "unauthorized", "invalid credentials")
	assertErrorResponse(t, login("wrong"), http.StatusUnauthorized, "unauthorized", "invalid credentials")
	assertErrorResponse(t, login("secret"), http.StatusUnauthorized, "unauthorized", "invalid credentials")
}

func TestLoginLockoutFailuresHaveIdenticalResponses(t *testing.T) {
	var baseline *httptest.ResponseRecorder
	for _, policy := range []authcore.CapacityPolicy{authcore.AllowUntrackedKeys, authcore.RejectNewKeys} {
		for _, state := range []string{"empty", "full", "locked"} {
			lockout := authcore.NewMemoryLockout(authcore.MemoryLockoutOptions{
				MaxKeys: 1, MaxFailures: 2, CapacityPolicy: policy,
			})
			if state != "empty" {
				key := "unrelated"
				if state == "locked" {
					key = "ip:192.0.2.10"
				}
				for range 2 {
					if _, _, err := lockout.RecordFailure(t.Context(), key); err != nil {
						t.Fatal(err)
					}
				}
			}
			calls := 0
			opts := testOptions(authhttp.LoginAuthenticatorFunc(func(_ context.Context, _, password string) (string, bool, error) {
				calls++
				return "user-1", password == "secret", nil
			}))
			opts.LoginLockout = lockout
			router := mustNewTestRouter(t, issuingManager(time.Now()), opts)
			login := func(password string) *httptest.ResponseRecorder {
				return serve(router, http.MethodPost, "/auth/login", `{"username":"admin","password":"`+password+`","persistence":"persistent"}`, func(req *http.Request) {
					req.Header.Set("Content-Type", "application/json")
					req.RemoteAddr = "192.0.2.10:1234"
				})
			}
			if baseline == nil {
				baseline = login("wrong")
			}
			for range 3 {
				rec := login("wrong")
				if rec.Code != http.StatusUnauthorized || rec.Body.String() != baseline.Body.String() || !reflect.DeepEqual(rec.Header(), baseline.Header()) {
					t.Fatalf("policy=%d state=%s leaked through response: %d %v %s", policy, state, rec.Code, rec.Header(), rec.Body.String())
				}
			}
			if (state == "locked" || state == "full" && policy == authcore.RejectNewKeys) && calls != 0 {
				t.Fatalf("policy=%d state=%s reached verification %d times", policy, state, calls)
			}
			rec := login("secret")
			if state == "full" && policy == authcore.AllowUntrackedKeys {
				if rec.Code != http.StatusOK {
					t.Fatalf("capacity blocked valid credentials: %d %s", rec.Code, rec.Body.String())
				}
			} else if rec.Code != baseline.Code || rec.Body.String() != baseline.Body.String() || !reflect.DeepEqual(rec.Header(), baseline.Header()) {
				t.Fatalf("denied valid credentials revealed state: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
			}
		}
	}
}

func TestRegisterRejectsNilHandler(t *testing.T) {
	var handler *authhttp.Handler

	err := handler.Register(chi.NewRouter())
	if err == nil {
		t.Fatal("expected nil handler to fail")
	}
	if got, want := err.Error(), "authhttp: handler is nil"; got != want {
		t.Fatalf("expected error %q, got %q", want, got)
	}
}

func TestRegisterSupportsDynamicAuthBasePath(t *testing.T) {
	manager := authenticatedManager()
	opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
	opts.BasePath = new("/tenants/{tenantID}/auth")
	r := mustNewTestRouter(t, manager, opts)

	rec := serve(r, http.MethodDelete, "/tenants/acme/auth/sessions/sid-2", "", func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer access")
	})

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
	if manager.revokeSessionUserID != "user-1" || manager.revokeSessionID != "sid-2" {
		t.Fatalf("unexpected revoke session call: user=%q sid=%q", manager.revokeSessionUserID, manager.revokeSessionID)
	}
}

func TestRoutesSupportDynamicExternalMountPrefix(t *testing.T) {
	manager := authenticatedManager()
	handler := mustNewHandler(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))
	r := chi.NewRouter()
	list := routes.WithMiddleware(handler.Routes(), func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("sid", "sid-override")
			next.ServeHTTP(w, r)
		})
	})
	if err := routes.Mount(r, "/tenants/{tenantID}", list); err != nil {
		t.Fatalf("mount routes: %v", err)
	}

	rec := serve(r, http.MethodDelete, "/tenants/acme/auth/sessions/sid-2", "", func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer access")
	})

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
	if manager.revokeSessionUserID != "user-1" || manager.revokeSessionID != "sid-2" {
		t.Fatalf("unexpected revoke session call: user=%q sid=%q", manager.revokeSessionUserID, manager.revokeSessionID)
	}
}

func TestRoutesGenerateOpenAPI(t *testing.T) {
	opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
	opts.BasePath = new("/tenants/{tenantID}/auth")
	handler := mustNewHandler(t, &stubManager{}, opts)
	if _, err := openapi.Generate(handler.Routes(), openapi.Options{Title: "Auth API", Version: "1"}); err != nil {
		t.Fatalf("generate OpenAPI: %v", err)
	}
}

func TestRefreshCookiePath(t *testing.T) {
	tests := []struct {
		name            string
		options         authhttp.Options
		loginPath       string
		wantRefreshPath string
	}{
		{
			name: "defaults_to_base_path",
			options: authhttp.Options{
				LoginAuthenticator: stubAuthenticator("admin", "secret", "user-1"),
				RateLimit:          &authhttp.RateLimitOptions{Disabled: true},
			},
			wantRefreshPath: "/auth",
			loginPath:       "/auth/login",
		},
		{
			name: "matched_prefix",
			options: authhttp.Options{
				BasePath:           new("/tenants/{tenant}/auth"),
				LoginAuthenticator: stubAuthenticator("admin", "secret", "user-1"),
			},
			wantRefreshPath: "/tenants/acme/auth",
			loginPath:       "/tenants/acme/auth/login",
		},
		{
			name: "explicit_root",
			options: authhttp.Options{
				BasePath:           new(""),
				LoginAuthenticator: stubAuthenticator("admin", "secret", "user-1"),
				RateLimit:          &authhttp.RateLimitOptions{Disabled: true},
			},
			loginPath:       "/login",
			wantRefreshPath: "/",
		},
		{
			name: "uses_explicit_public_path",
			options: authhttp.Options{
				BasePath:           new("/auth"),
				RefreshCookiePath:  "/api/auth",
				LoginAuthenticator: stubAuthenticator("admin", "secret", "user-1"),
				RateLimit:          &authhttp.RateLimitOptions{Disabled: true},
			},
			wantRefreshPath: "/api/auth",
			loginPath:       "/auth/login",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			manager := issuingManager(now)
			r := mustNewTestRouter(t, manager, tc.options)

			rec := serve(r, http.MethodPost, tc.loginPath, `{"username":"admin","password":"secret","persistence":"persistent"}`, func(req *http.Request) {
				req.Header.Set("Content-Type", "application/json")
			})

			refresh := cookieByName(rec.Result().Cookies(), authsession.DefaultRefreshCookieName)
			if refresh == nil {
				t.Fatal("expected refresh cookie")
			}
			if got := refresh.Path; got != tc.wantRefreshPath {
				t.Fatalf("expected refresh cookie path %q, got %q", tc.wantRefreshPath, got)
			}
		})
	}
}

func TestHandlerValidatesAndOwnsBasePath(t *testing.T) {
	opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
	for _, path := range []string{"auth", "/auth/", "/", "//auth", " /auth", "/auth "} {
		opts.BasePath = new(path)
		if _, err := authhttp.NewHandler(&stubManager{}, opts); err == nil {
			t.Fatalf("accepted invalid BasePath %q", path)
		}
	}
	path := "/api/auth"
	opts.BasePath = &path
	h := mustNewHandler(t, &stubManager{}, opts)
	path = "changed"
	if got := h.Routes()[0].Path; got != "/api/auth/login" {
		t.Fatalf("BasePath changed after construction: %q", got)
	}
}

func TestCookieSameSiteOverride(t *testing.T) {
	now := time.Now().UTC()
	manager := issuingManager(now)
	opts := testOptions(stubAuthenticator("admin", "secret", "user-1"))
	opts.CookieSameSite = http.SameSiteLaxMode
	r := mustNewTestRouter(t, manager, opts)

	rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"persistent"}`, func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
		req.TLS = &tls.ConnectionState{}
	})

	refresh := cookieByName(rec.Result().Cookies(), authsession.DefaultRefreshCookieName)
	if refresh == nil {
		t.Fatal("expected refresh cookie")
	}
	if got := refresh.SameSite; got != http.SameSiteLaxMode {
		t.Fatalf("expected refresh cookie SameSite=%v, got %v", http.SameSiteLaxMode, got)
	}
	csrf := cookieByName(rec.Result().Cookies(), authsession.DefaultCSRFCookieName)
	if csrf == nil {
		t.Fatal("expected csrf cookie")
	}
	if got := csrf.SameSite; got != http.SameSiteLaxMode {
		t.Fatalf("expected csrf cookie SameSite=%v, got %v", http.SameSiteLaxMode, got)
	}
}

func TestRefresh(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		now := time.Now().UTC()
		manager := &stubManager{
			rotateResult: authcore.RefreshResult{
				Access:           "newaccess",
				Refresh:          "newrefresh",
				AccessExpiresAt:  now.Add(time.Hour),
				RefreshExpiresAt: now.Add(24 * time.Hour),
			},
			rotateOK: true,
		}
		r := mustNewTestRouter(t, manager, testOptions(mustNewStaticPassword(t, "dashboard-admin", "secret")))

		rec := serve(r, http.MethodPost, "/auth/refresh", "", func(req *http.Request) {
			req.AddCookie(&http.Cookie{Name: authsession.DefaultRefreshCookieName, Value: "oldrefresh"})
			req.AddCookie(&http.Cookie{Name: authsession.DefaultCSRFCookieName, Value: "csrf"})
			req.Header.Set(authsession.DefaultCSRFHeaderName, "csrf")
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
		}

		var payload map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if payload["access_token"] != "newaccess" {
			t.Fatalf("expected access_token newaccess, got %q", payload["access_token"])
		}
		if !hasCookie(rec.Result().Cookies(), authsession.DefaultRefreshCookieName) {
			t.Fatalf("expected refresh cookie")
		}
		assertPersistentCookie(t, cookieByName(rec.Result().Cookies(), authsession.DefaultRefreshCookieName))
		assertPersistentCookie(t, cookieByName(rec.Result().Cookies(), authsession.DefaultCSRFCookieName))
	})

	t.Run("session_only", func(t *testing.T) {
		now := time.Now().UTC()
		manager := &stubManager{
			rotateResult: authcore.RefreshResult{
				Access:           "newaccess",
				Refresh:          "newrefresh",
				AccessExpiresAt:  now.Add(time.Hour),
				RefreshExpiresAt: now.Add(24 * time.Hour),
				SessionOnly:      true,
			},
			rotateOK: true,
		}
		r := mustNewTestRouter(t, manager, testOptions(mustNewStaticPassword(t, "dashboard-admin", "secret")))

		rec := serve(r, http.MethodPost, "/auth/refresh", "", func(req *http.Request) {
			req.AddCookie(&http.Cookie{Name: authsession.DefaultRefreshCookieName, Value: "oldrefresh"})
			req.AddCookie(&http.Cookie{Name: authsession.DefaultCSRFCookieName, Value: "csrf"})
			req.Header.Set(authsession.DefaultCSRFHeaderName, "csrf")
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
		}
		assertSessionCookie(t, cookieByName(rec.Result().Cookies(), authsession.DefaultRefreshCookieName))
		assertSessionCookie(t, cookieByName(rec.Result().Cookies(), authsession.DefaultCSRFCookieName))
	})

	t.Run("error_responses", func(t *testing.T) {
		tests := []struct {
			name       string
			manager    *stubManager
			cookies    []*http.Cookie
			csrfHeader string
			wantStatus int
			wantCode   string
			wantMsg    string
		}{
			{
				name: "csrf_mismatch",
				cookies: []*http.Cookie{
					{Name: authsession.DefaultRefreshCookieName, Value: "oldrefresh"},
					{Name: authsession.DefaultCSRFCookieName, Value: "cookie-csrf"},
				},
				csrfHeader: "header-csrf",
				wantStatus: http.StatusUnauthorized,
				wantCode:   "unauthorized",
				wantMsg:    "csrf validation failed",
			},
			{
				name:    "missing_refresh_cookie",
				manager: &stubManager{},
				cookies: []*http.Cookie{
					{Name: authsession.DefaultCSRFCookieName, Value: "csrf"},
				},
				csrfHeader: "csrf",
				wantStatus: http.StatusUnauthorized,
				wantCode:   "unauthorized",
				wantMsg:    "refresh token missing",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				manager := tc.manager
				if manager == nil {
					manager = &stubManager{}
				}
				r := mustNewTestRouter(t, manager, testOptions(mustNewStaticPassword(t, "dashboard-admin", "secret")))
				rec := serve(r, http.MethodPost, "/auth/refresh", "", func(req *http.Request) {
					for _, cookie := range tc.cookies {
						req.AddCookie(cookie)
					}
					req.Header.Set(authsession.DefaultCSRFHeaderName, tc.csrfHeader)
				})
				assertErrorResponse(t, rec, tc.wantStatus, tc.wantCode, tc.wantMsg)
			})
		}
	})
}

func TestSessionEndpoints(t *testing.T) {
	t.Run("list_sessions", func(t *testing.T) {
		exp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		manager := authenticatedManager()
		manager.sessions = []authcore.SessionInfo{
			{ID: "sid-1", ExpiresAt: exp, SessionOnly: true},
			{ID: "sid-2", ExpiresAt: exp.Add(time.Hour)},
		}
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodGet, "/auth/sessions", "", func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer access")
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
		}
		if manager.sessionsUserID != "user-1" {
			t.Fatalf("expected sessions for user-1, got %q", manager.sessionsUserID)
		}
		var payload struct {
			Sessions []struct {
				ID          string `json:"id"`
				ExpiresAt   string `json:"expires_at"`
				SessionOnly bool   `json:"session_only"`
				Current     bool   `json:"current"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal sessions response: %v", err)
		}
		if got, want := len(payload.Sessions), 2; got != want {
			t.Fatalf("expected %d sessions, got %d", want, got)
		}
		if payload.Sessions[0].ID != "sid-1" || !payload.Sessions[0].Current || !payload.Sessions[0].SessionOnly {
			t.Fatalf("unexpected current session: %#v", payload.Sessions[0])
		}
		if got, want := payload.Sessions[0].ExpiresAt, exp.Format(time.RFC3339); got != want {
			t.Fatalf("expected expiration %q, got %q", want, got)
		}
	})

	t.Run("list_sessions_unsupported", func(t *testing.T) {
		manager := authenticatedManager()
		manager.sessionsErr = authcore.ErrSessionListUnsupported
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodGet, "/auth/sessions", "", func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer access")
		})

		assertErrorResponse(t, rec, http.StatusNotImplemented, "session_list_unsupported", "session listing is unsupported")
	})

	t.Run("logout_clears_cookies", func(t *testing.T) {
		r := mustNewTestRouter(t, &stubManager{}, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodPost, "/auth/logout", "", func(req *http.Request) {
			req.AddCookie(&http.Cookie{Name: authsession.DefaultRefreshCookieName, Value: "refresh"})
			req.AddCookie(&http.Cookie{Name: authsession.DefaultCSRFCookieName, Value: "csrf"})
			req.Header.Set(authsession.DefaultCSRFHeaderName, "csrf")
		})

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
		}
		if !hasCookie(rec.Result().Cookies(), authsession.DefaultRefreshCookieName) {
			t.Fatalf("expected refresh cookie")
		}
		if !hasCookie(rec.Result().Cookies(), authsession.DefaultCSRFCookieName) {
			t.Fatalf("expected csrf cookie")
		}
	})

	t.Run("delete_current_session", func(t *testing.T) {
		manager := authenticatedManager()
		manager.revokeSessionOK = true
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodDelete, "/auth/sessions/current", "", func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer access")
		})

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
		}
		if manager.revokeSessionUserID != "user-1" || manager.revokeSessionID != "sid-1" {
			t.Fatalf("unexpected revoke session call: user=%q sid=%q", manager.revokeSessionUserID, manager.revokeSessionID)
		}
		if got, want := manager.validateAccessCalls, 1; got != want {
			t.Fatalf("expected %d access token validation, got %d", want, got)
		}
		if got, want := manager.validateAccessToken, "access"; got != want {
			t.Fatalf("expected token %q, got %q", want, got)
		}
	})

	t.Run("delete_all_sessions", func(t *testing.T) {
		manager := authenticatedManager()
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodDelete, "/auth/sessions", "", func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer access")
		})

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
		}
		if manager.revokeAllUserID != "user-1" {
			t.Fatalf("expected revoke-all for user-1, got %q", manager.revokeAllUserID)
		}
	})

	t.Run("delete_specific_current_session_clears_cookies", func(t *testing.T) {
		manager := authenticatedManager()
		manager.revokeSessionOK = true
		r := mustNewTestRouter(t, manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))

		rec := serve(r, http.MethodDelete, "/auth/sessions/sid-1", "", func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer access")
		})

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
		}
		if !hasCookie(rec.Result().Cookies(), authsession.DefaultRefreshCookieName) {
			t.Fatalf("expected refresh cookie clear")
		}
	})

	t.Run("error_responses", func(t *testing.T) {
		tests := []struct {
			name       string
			manager    *stubManager
			path       string
			wantStatus int
			wantCode   string
			wantMsg    string
		}{
			{
				name: "missing_session_id",
				manager: &stubManager{
					validateAccessOK: true,
					validateAccessClaims: authjwt.Claims{
						SessionID:        "sid-1",
						RegisteredClaims: jwtRegisteredClaims("user-1"),
					},
				},
				path:       "/auth/sessions/%20",
				wantStatus: http.StatusBadRequest,
				wantCode:   "invalid_session",
				wantMsg:    "session id is required",
			},
			{
				name: "validator_unavailable",
				manager: &stubManager{
					validateAccessErr: authjwt.ErrStoreUnavailable,
				},
				path:       "/auth/sessions/current",
				wantStatus: http.StatusServiceUnavailable,
				wantCode:   "auth_unavailable",
				wantMsg:    "auth is unavailable",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				r := mustNewTestRouter(t, tc.manager, testOptions(stubAuthenticator("admin", "secret", "user-1")))
				rec := serve(r, http.MethodDelete, tc.path, "", func(req *http.Request) {
					req.Header.Set("Authorization", "Bearer access")
				})
				assertErrorResponse(t, rec, tc.wantStatus, tc.wantCode, tc.wantMsg)
			})
		}
	})
}

func TestLoginRateLimit(t *testing.T) {
	tests := []struct {
		name    string
		options authhttp.Options
		run     func(t *testing.T, r http.Handler)
	}{
		{
			name: "ignores_spoofed_forwarded_headers_by_default",
			options: authhttp.Options{
				LoginAuthenticator: stubAuthenticator("admin", "secret", "user-1"),
			},
			run: func(t *testing.T, r http.Handler) {
				var lastCode int
				for range 6 {
					rec := serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"persistent"}`, func(req *http.Request) {
						req.Header.Set("Content-Type", "application/json")
						req.Header.Set("X-Forwarded-For", "198.51.100.10, 198.51.100.11")
						req.RemoteAddr = "192.0.2.1:1234"
					})
					lastCode = rec.Code
				}
				if lastCode != http.StatusTooManyRequests {
					t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, lastCode)
				}
			},
		},
		{
			name: "trusted_proxy_uses_forwarded_headers",
			options: authhttp.Options{
				LoginAuthenticator: stubAuthenticator("admin", "secret", "user-1"),
				RateLimit: &authhttp.RateLimitOptions{
					Requests:       1,
					Window:         time.Minute,
					IPv4PrefixBits: 32,
					TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
				},
			},
			run: func(t *testing.T, r http.Handler) {
				request := func(xff string) int {
					return serve(r, http.MethodPost, "/auth/login", `{"username":"admin","password":"secret","persistence":"persistent"}`, func(req *http.Request) {
						req.Header.Set("Content-Type", "application/json")
						req.Header.Set("X-Forwarded-For", xff)
						req.RemoteAddr = "192.0.2.10:1234"
					}).Code
				}

				if got := request("198.51.100.7"); got != http.StatusOK {
					t.Fatalf("expected first trusted proxy request to succeed, got %d", got)
				}
				if got := request("198.51.100.8"); got != http.StatusOK {
					t.Fatalf("expected second trusted proxy request with different forwarded ip to succeed, got %d", got)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.run(t, mustNewTestRouter(t, issuingManager(time.Now().UTC()), tc.options))
		})
	}
}

func TestLoginClientIPHeaders(t *testing.T) {
	for _, tc := range []struct {
		name        string
		headers     []string
		rateHeaders []string
		lockout     bool
		want        []int
		wantCalls   int
	}{
		{"rate inherits", []string{"X-Real-IP"}, nil, false, []int{401, 429, 429, 401}, 2},
		{"rate overrides", []string{"X-Real-IP"}, []string{"Forwarded"}, false, []int{401, 401, 401, 401}, 4},
		{"rate disables", []string{"X-Real-IP"}, []string{}, false, []int{401, 429, 429, 429}, 1},
		{"parent disables", []string{}, nil, false, []int{401, 429, 429, 429}, 1},
		{"lockout selects", []string{"X-Real-IP"}, nil, true, []int{401, 401, 401, 401}, 3},
		{"lockout disables", []string{}, nil, true, []int{401, 401, 401, 401}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			opts := authhttp.Options{
				LoginAuthenticator: authhttp.LoginAuthenticatorFunc(func(context.Context, string, string) (string, bool, error) {
					calls++
					return "", false, nil
				}),
				TrustedProxies:  []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
				ClientIPHeaders: tc.headers,
				RateLimit: &authhttp.RateLimitOptions{
					Disabled: tc.lockout, Requests: 1, Window: time.Minute, IPv4PrefixBits: 32,
					ClientIPHeaders: tc.rateHeaders,
				},
			}
			if tc.lockout {
				opts.LoginLockout = authcore.NewMemoryLockout(authcore.MemoryLockoutOptions{MaxFailures: 2})
			}
			router := mustNewTestRouter(t, issuingManager(time.Now().UTC()), opts)
			if len(tc.headers) > 0 {
				tc.headers[0] = "X-Forwarded-For"
			}
			if len(tc.rateHeaders) > 0 {
				tc.rateHeaders[0] = "X-Real-IP"
			}
			for i, want := range tc.want {
				rec := serve(router, http.MethodPost, "/auth/login", `{"username":"admin","password":"wrong","persistence":"persistent"}`, func(req *http.Request) {
					req.Header.Set("Content-Type", "application/json")
					req.RemoteAddr = "192.0.2.10:1234"
					req.Header.Set("X-Forwarded-For", []string{"198.51.100.1", "198.51.100.2", "198.51.100.3", "198.51.100.4"}[i])
					req.Header.Set("X-Real-IP", []string{"203.0.113.1", "203.0.113.1", "203.0.113.1", "203.0.113.2"}[i])
					req.Header.Set("Forwarded", []string{"for=198.18.0.1", "for=198.18.0.2", "for=198.18.0.3", "for=198.18.0.4"}[i])
				})
				if rec.Code != want {
					t.Fatalf("attempt %d: got %d, want %d: %s", i, rec.Code, want, rec.Body.String())
				}
			}
			if calls != tc.wantCalls {
				t.Fatalf("verified %d requests, want %d", calls, tc.wantCalls)
			}
		})
	}
}

func jwtRegisteredClaims(userID string) jwt.RegisteredClaims {
	return jwt.RegisteredClaims{Subject: userID}
}

func hasCookie(cookies []*http.Cookie, name string) bool {
	return cookieByName(cookies, name) != nil
}

func cookieByName(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func assertPersistentCookie(t *testing.T, cookie *http.Cookie) {
	t.Helper()
	if cookie == nil {
		t.Fatal("expected cookie")
	}
	if cookie.MaxAge <= 0 {
		t.Fatalf("expected persistent cookie MaxAge > 0, got %d", cookie.MaxAge)
	}
	if cookie.Expires.IsZero() {
		t.Fatal("expected persistent cookie expiration")
	}
}

func assertSessionCookie(t *testing.T, cookie *http.Cookie) {
	t.Helper()
	if cookie == nil {
		t.Fatal("expected cookie")
	}
	if cookie.MaxAge != 0 {
		t.Fatalf("expected session cookie MaxAge=0, got %d", cookie.MaxAge)
	}
	if !cookie.Expires.IsZero() {
		t.Fatalf("expected session cookie without expiration, got %s", cookie.Expires.UTC().Format(time.RFC3339))
	}
}

func assertErrorResponse(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode, wantMsg string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("expected status %d, got %d", wantStatus, rec.Code)
	}

	var payload response.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}
	if payload.Code != wantCode {
		t.Fatalf("expected code %q, got %q", wantCode, payload.Code)
	}
	if payload.Message != wantMsg {
		t.Fatalf("expected message %q, got %q", wantMsg, payload.Message)
	}
}

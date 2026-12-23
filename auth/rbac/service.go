package rbac

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	authcore "github.com/Ithildur/EiluneKit/auth"
	"github.com/Ithildur/EiluneKit/auth/passkey"
	"github.com/Ithildur/EiluneKit/contextutil"
)

const eventRevokeTimeout = 5 * time.Second

// Service runs RBAC authentication flows without transport code.
// Service 执行与传输层无关的 RBAC 认证流程。
type Service struct {
	users     UserStore
	passwords PasswordVerifier
	tokens    TokenManager
	apiTokens APITokenStore
	lockout   authcore.Lockout
	events    Events
	logger    *slog.Logger
	now       func() time.Time
}

// ServiceOptions configures NewService.
// ServiceOptions 配置 NewService。
type ServiceOptions struct {
	Users     UserStore
	Passwords PasswordVerifier
	Tokens    TokenManager
	APITokens APITokenStore
	Lockout   authcore.Lockout
	Events    Events
	Now       func() time.Time
	// Logger records failed compensation after event errors. Nil uses slog.Default().
	// Logger 记录事件失败后的补偿错误。nil 时使用 slog.Default()。
	Logger *slog.Logger
}

// NewService returns a Service.
// APITokens is optional. Lockout defaults to auth.NewMemoryLockout.
// Login requires Users, Passwords, and Tokens.
// NewService 返回 Service。
// APITokens 可选。Lockout 默认使用 auth.NewMemoryLockout。
// 登录需要 Users、Passwords 和 Tokens。
func NewService(opts ServiceOptions) (*Service, error) {
	if opts.Users == nil {
		return nil, ErrUserStoreMissing
	}
	if opts.Passwords == nil {
		return nil, ErrPasswordVerifierMissing
	}
	if opts.Tokens == nil {
		return nil, ErrTokenManagerMissing
	}
	lockout := opts.Lockout
	if lockout == nil {
		lockout = authcore.NewMemoryLockout(authcore.MemoryLockoutOptions{})
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		users:     opts.Users,
		passwords: opts.Passwords,
		tokens:    opts.Tokens,
		apiTokens: opts.APITokens,
		lockout:   lockout,
		events:    opts.Events,
		logger:    cmp.Or(opts.Logger, slog.Default()),
		now:       now,
	}, nil
}

// Login verifies credentials and issues access and refresh tokens.
// ok reports whether credentials were accepted.
// Login 校验凭据并签发 access 与 refresh token。
// ok 表示凭据是否通过校验。
func (s *Service) Login(ctx context.Context, req LoginRequest) (Tokens, bool, error) {
	ctx = contextutil.Require(ctx)
	if err := s.requireTokens(); err != nil {
		return Tokens{}, false, err
	}
	req.Username = strings.TrimSpace(req.Username)
	req.LockoutKey = strings.TrimSpace(req.LockoutKey)
	if req.LockoutKey == "" {
		return Tokens{}, false, ErrLockoutKeyRequired
	}
	if req.Username == "" || req.Password == "" {
		return Tokens{}, false, s.rejectLogin(ctx, req, "", LoginFailureInvalidCredentials)
	}
	if until, locked, err := s.lockout.Check(ctx, req.LockoutKey); err != nil {
		if errors.Is(err, ErrLockoutCapacity) {
			if eventErr := s.emitLoginFailure(ctx, LoginFailure{
				Username: req.Username, Reason: LoginFailureInvalidCredentials, At: s.now(),
			}); eventErr != nil {
				return Tokens{}, false, eventErr
			}
		}
		return Tokens{}, false, fmt.Errorf("check login lockout: %w", err)
	} else if locked {
		if err := s.emitLoginFailure(ctx, LoginFailure{
			Username: req.Username,
			Reason:   LoginFailureLocked,
			At:       s.now(),
		}); err != nil {
			return Tokens{}, false, err
		}
		return Tokens{}, false, authcore.LockedError{Until: until}
	}

	user, ok, err := s.users.GetUserByUsername(ctx, req.Username)
	if err != nil {
		return Tokens{}, false, fmt.Errorf("load user by username: %w", err)
	}
	if !ok {
		return Tokens{}, false, s.rejectLogin(ctx, req, "", LoginFailureInvalidCredentials)
	}
	if strings.TrimSpace(user.ID) == "" {
		return Tokens{}, false, ErrUserIDRequired
	}
	if user.ID != strings.TrimSpace(user.ID) {
		return Tokens{}, false, ErrUserIDInvalid
	}
	if user.Disabled {
		return Tokens{}, false, s.rejectLogin(ctx, req, user.ID, LoginFailureDisabled)
	}
	passwordOK, err := s.passwords.VerifyPassword(ctx, user, req.Password)
	if err != nil {
		return Tokens{}, false, fmt.Errorf("verify password: %w", err)
	}
	if !passwordOK {
		return Tokens{}, false, s.rejectLogin(ctx, req, user.ID, LoginFailureInvalidCredentials)
	}
	if err := s.lockout.Clear(ctx, req.LockoutKey); err != nil {
		return Tokens{}, false, fmt.Errorf("clear login lockout: %w", err)
	}

	return s.issueTokens(ctx, user, req.SessionOnly)
}

// PasskeyUser loads an active account for passkey.Options.LookupUser.
// PasskeyUser 为 passkey.Options.LookupUser 加载有效账户。
func (s *Service) PasskeyUser(ctx context.Context, id string) (passkey.User, bool, error) {
	u, ok, err := s.users.GetUser(ctx, id)
	if err != nil || !ok || u.Disabled {
		return passkey.User{}, false, err
	}
	return passkey.User{ID: u.ID, Name: u.Username, DisplayName: u.Username}, true, nil
}

// LoginPasskey verifies an assertion and reloads the current user before issuing
// tokens and running the existing login event. It does not verify a password.
// The boolean reports whether login was accepted.
// LoginPasskey 验证断言后重新加载当前用户，再签发 token 并执行现有登录事件，不验证密码。
// 布尔值表示登录是否被接受。
func (s *Service) LoginPasskey(ctx context.Context, keys *passkey.Service, flowID string, response []byte) (Tokens, bool, error) {
	ctx = contextutil.Require(ctx)
	if err := s.requireTokens(); err != nil {
		return Tokens{}, false, err
	}
	if keys == nil {
		return Tokens{}, false, ErrServiceMisconfigured
	}
	result, err := keys.FinishLogin(ctx, flowID, response)
	if err != nil {
		return Tokens{}, false, err
	}
	user, ok, err := s.users.GetUser(ctx, result.User.ID)
	if err != nil {
		return Tokens{}, false, fmt.Errorf("load passkey user: %w", err)
	}
	if !ok || user.Disabled {
		return Tokens{}, false, nil
	}
	if user.ID != result.User.ID {
		return Tokens{}, false, ErrUserIDInvalid
	}
	return s.issueTokens(ctx, user, result.SessionOnly)
}

func (s *Service) issueTokens(ctx context.Context, user User, sessionOnly bool) (Tokens, bool, error) {
	access, accessExp, refresh, refreshExp, err := s.tokens.IssueSessionTokens(ctx, user.ID, IssueOptions{
		SessionOnly: sessionOnly,
	})
	if err != nil {
		return Tokens{}, false, fmt.Errorf("issue session tokens: %w", err)
	}
	principal := user.Principal()
	if err := s.events.loginSuccess(ctx, principal); err != nil {
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventRevokeTimeout)
		defer cancel()
		if revokeErr := s.tokens.RevokeRefresh(revokeCtx, refresh); revokeErr != nil {
			s.logger.ErrorContext(revokeCtx, "auth_login_event_revoke_failed", "user_id", user.ID, "error", revokeErr)
			return Tokens{}, false, fmt.Errorf("%w: login success hook failed: %w; revoke refresh: %w", ErrEventFailed, err, revokeErr)
		}
		return Tokens{}, false, fmt.Errorf("%w: login success hook failed: %w", ErrEventFailed, err)
	}
	return Tokens{
		Principal:        principal,
		AccessToken:      access,
		AccessExpiresAt:  accessExp,
		RefreshToken:     refresh,
		RefreshExpiresAt: refreshExp,
		SessionOnly:      sessionOnly,
	}, true, nil
}

// Refresh rotates a refresh token.
// ok reports whether the refresh token was accepted.
// Refresh 轮换 refresh token。
// ok 表示 refresh token 是否通过校验。
func (s *Service) Refresh(ctx context.Context, refresh string) (RefreshResult, bool, error) {
	ctx = contextutil.Require(ctx)
	if err := s.requireTokens(); err != nil {
		return RefreshResult{}, false, err
	}
	refresh = strings.TrimSpace(refresh)
	if refresh == "" {
		return RefreshResult{}, false, ErrRefreshTokenRequired
	}
	var principal authcore.Principal
	result, ok, err := s.tokens.RotateRefreshTokensIf(ctx, refresh, func(subject string) (bool, error) {
		var accepted bool
		var err error
		principal, accepted, err = s.principalForSubject(ctx, subject)
		return accepted, err
	})
	if err != nil {
		return RefreshResult{}, false, fmt.Errorf("rotate refresh token: %w", err)
	}
	if !ok {
		return RefreshResult{}, false, nil
	}
	return RefreshResult{
		Principal:        principal,
		AccessToken:      result.Access,
		AccessExpiresAt:  result.AccessExpiresAt,
		RefreshToken:     result.Refresh,
		RefreshExpiresAt: result.RefreshExpiresAt,
		SessionOnly:      result.SessionOnly,
	}, true, nil
}

// Logout revokes a refresh token.
// Logout 吊销 refresh token。
func (s *Service) Logout(ctx context.Context, refresh string) error {
	ctx = contextutil.Require(ctx)
	if err := s.requireTokens(); err != nil {
		return err
	}
	refresh = strings.TrimSpace(refresh)
	if refresh == "" {
		return ErrRefreshTokenRequired
	}
	if err := s.tokens.RevokeRefresh(ctx, refresh); err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

// AuthenticateBearer validates a user access token or API token and returns its principal.
// AuthenticateBearer 校验用户 access token 或 API token 并返回主体。
func (s *Service) AuthenticateBearer(ctx context.Context, token string) (authcore.Principal, bool, error) {
	ctx = contextutil.Require(ctx)
	if err := s.requireTokens(); err != nil {
		return authcore.Principal{}, false, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return authcore.Principal{}, false, ErrBearerTokenRequired
	}
	claims, ok, err := s.tokens.ValidateAccessToken(ctx, token)
	if err != nil {
		return authcore.Principal{}, false, fmt.Errorf("validate access token: %w", err)
	}
	if ok {
		return s.principalForSubject(ctx, claims.Subject)
	}
	if s.apiTokens == nil {
		return authcore.Principal{}, false, nil
	}
	return s.validateAPIToken(ctx, token)
}

// ValidateAPIToken validates an opaque API token.
// ValidateAPIToken 校验 opaque API token。
func (s *Service) ValidateAPIToken(ctx context.Context, raw string) (authcore.Principal, bool, error) {
	ctx = contextutil.Require(ctx)
	if s == nil {
		return authcore.Principal{}, false, ErrServiceMisconfigured
	}
	if s.apiTokens == nil {
		return authcore.Principal{}, false, ErrAPITokenStoreMissing
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return authcore.Principal{}, false, ErrBearerTokenRequired
	}
	return s.validateAPIToken(ctx, raw)
}

func (s *Service) validateAPIToken(ctx context.Context, raw string) (authcore.Principal, bool, error) {
	now := s.now()
	hash := HashToken(raw)
	token, ok, err := s.apiTokens.GetAPITokenByHash(ctx, hash)
	if err != nil {
		return authcore.Principal{}, false, fmt.Errorf("load api token: %w", err)
	}
	if !ok || token.Hash != hash || !validAPIToken(token, now) {
		return authcore.Principal{}, false, nil
	}
	if err := s.apiTokens.MarkAPITokenUsed(ctx, token.ID, now); err != nil {
		return authcore.Principal{}, false, fmt.Errorf("mark api token used: %w", err)
	}
	return token.Principal(), true, nil
}

// CreateAPIToken creates an opaque API token and stores only its hash.
// CreateAPIToken 创建 opaque API token，并且只存储 hash。
func (s *Service) CreateAPIToken(ctx context.Context, req CreateAPITokenRequest) (CreatedAPIToken, error) {
	if s == nil {
		return CreatedAPIToken{}, ErrServiceMisconfigured
	}
	ctx = contextutil.Require(ctx)
	if s.apiTokens == nil {
		return CreatedAPIToken{}, ErrAPITokenStoreMissing
	}
	raw, prefix, hash := createRawAPIToken()
	token, err := normalizeAPITokenForStore(req, prefix, hash, s.now())
	if err != nil {
		return CreatedAPIToken{}, err
	}
	if err := s.apiTokens.CreateAPIToken(ctx, token); err != nil {
		return CreatedAPIToken{}, fmt.Errorf("create api token: %w", err)
	}
	publicToken := publicAPIToken(token)
	if err := s.events.tokenCreated(ctx, publicToken); err != nil {
		deleteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventRevokeTimeout)
		defer cancel()
		if _, _, deleteErr := s.apiTokens.DeleteAPIToken(deleteCtx, token.ID); deleteErr != nil {
			s.logger.ErrorContext(deleteCtx, "auth_token_event_delete_failed", "token_id", token.ID, "error", deleteErr)
			return CreatedAPIToken{}, fmt.Errorf("%w: token created hook failed: %w; delete api token: %w", ErrEventFailed, err, deleteErr)
		}
		return CreatedAPIToken{}, fmt.Errorf("%w: token created hook failed: %w", ErrEventFailed, err)
	}
	return CreatedAPIToken{Token: publicToken, Raw: raw}, nil
}

// DeleteAPIToken deletes an API token and emits the revoke hook when a token existed.
// DeleteAPIToken 删除 API token，并在 token 存在时发送吊销 hook。
func (s *Service) DeleteAPIToken(ctx context.Context, id string) (bool, error) {
	if s == nil {
		return false, ErrServiceMisconfigured
	}
	ctx = contextutil.Require(ctx)
	if s.apiTokens == nil {
		return false, ErrAPITokenStoreMissing
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false, ErrAPITokenIDRequired
	}
	token, ok, err := s.apiTokens.DeleteAPIToken(ctx, id)
	if err != nil {
		return false, fmt.Errorf("delete api token: %w", err)
	}
	if !ok {
		return false, nil
	}
	if err := s.events.tokenRevoked(ctx, publicAPIToken(token)); err != nil {
		return true, fmt.Errorf("%w: token revoked hook failed: %w", ErrEventFailed, err)
	}
	return true, nil
}

func (s *Service) principalForSubject(ctx context.Context, subject string) (authcore.Principal, bool, error) {
	if subject == "" || subject != strings.TrimSpace(subject) {
		return authcore.Principal{}, false, nil
	}
	user, ok, err := s.users.GetUser(ctx, subject)
	if err != nil {
		return authcore.Principal{}, false, fmt.Errorf("load user: %w", err)
	}
	if !ok || user.Disabled || user.ID != subject {
		return authcore.Principal{}, false, nil
	}
	return user.Principal(), true, nil
}

func (s *Service) rejectLogin(ctx context.Context, req LoginRequest, userID, reason string) error {
	lockedUntil, locked, err := s.lockout.RecordFailure(ctx, req.LockoutKey)
	if err != nil && !errors.Is(err, ErrLockoutCapacity) {
		return fmt.Errorf("record login failure: %w", err)
	}
	if err := s.emitLoginFailure(ctx, LoginFailure{
		Username: req.Username,
		UserID:   userID,
		Reason:   reason,
		At:       s.now(),
	}); err != nil {
		return err
	}
	if err != nil {
		return fmt.Errorf("record login failure: %w", err)
	}
	if locked {
		return authcore.LockedError{Until: lockedUntil}
	}
	return nil
}

func (s *Service) emitLoginFailure(ctx context.Context, event LoginFailure) error {
	if err := s.events.loginFailure(ctx, event); err != nil {
		return fmt.Errorf("%w: login failure hook failed: %w", ErrEventFailed, err)
	}
	return nil
}

func (s *Service) requireTokens() error {
	switch {
	case s == nil:
		return ErrServiceMisconfigured
	case s.tokens == nil:
		return ErrTokenManagerMissing
	default:
		return nil
	}
}

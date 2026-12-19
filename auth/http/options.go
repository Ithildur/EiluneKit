package authhttp

import (
	"cmp"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	authcore "github.com/Ithildur/EiluneKit/auth"
	"github.com/Ithildur/EiluneKit/auth/passkey"
	authsession "github.com/Ithildur/EiluneKit/auth/session"
	captchahttp "github.com/Ithildur/EiluneKit/captcha/http"
	"github.com/Ithildur/EiluneKit/internal/authroute"
)

const defaultMaxBodyBytes int64 = 1 << 20
const defaultAuthBasePath = "/auth"

// Options configures NewHandler.
// Options 配置 NewHandler。
type Options struct {
	// Passkeys enables optional WebAuthn routes using the existing session cookies.
	// Passkeys 启用可选 WebAuthn 路由，使用现有会话 cookie。
	Passkeys *passkey.Service
	// LoginAuthenticator validates login credentials.
	// LoginAuthenticator 校验登录凭据。
	LoginAuthenticator LoginAuthenticator
	// BasePath is a route prefix. Nil defaults to "/auth"; new("") selects the root.
	// BasePath 是路由前缀；nil 默认使用 "/auth"，new("") 选择根目录。
	BasePath *string
	// RefreshCookiePath defaults to the absolute HTTP path for BasePath when empty.
	// RefreshCookiePath 为空时默认使用 BasePath 对应的绝对 HTTP 路径。
	RefreshCookiePath string
	// CSRFCookiePath defaults to "/".
	// CSRFCookiePath 默认为 "/"。
	CSRFCookiePath string

	// RefreshCookieName is the refresh cookie name.
	// RefreshCookieName 是 refresh cookie 名。
	RefreshCookieName string
	// CSRFCookieName is the CSRF cookie name.
	// CSRFCookieName 是 CSRF cookie 名。
	CSRFCookieName string
	// CSRFHeaderName is the CSRF request header name.
	// CSRFHeaderName 是 CSRF 请求头名。
	CSRFHeaderName string
	// CookieSameSite overrides the derived auth cookie SameSite mode when non-zero.
	// CookieSameSite 非零时覆盖认证 cookie 自动推导的 SameSite 模式。
	CookieSameSite http.SameSite
	// TrustedProxies enables forwarded-header trust.
	// TrustedProxies 启用转发头信任。
	TrustedProxies []netip.Prefix
	// ClientIPHeaders overrides clientip.Options.Headers for lockout and inherited rate-limit settings.
	// Nil uses the default order; an empty non-nil slice disables client IP headers.
	// ClientIPHeaders 覆盖锁定和继承的限流配置所用的 clientip.Options.Headers。
	// Nil 使用默认顺序；非 nil 空切片禁用客户端 IP 头。
	ClientIPHeaders []string

	// MaxBodyBytes limits password login and passkey request bodies.
	// MaxBodyBytes 限制密码登录及通行密钥请求体大小。
	MaxBodyBytes int64
	// RateLimit configures separate limiters for password login and passkey ceremonies.
	// RateLimit 分别配置密码登录和通行密钥流程的限流器。
	RateLimit *RateLimitOptions
	// Captcha optionally verifies password login requests before credential authentication.
	// Captcha 可选地在凭据认证前验证密码登录请求。
	Captcha captchahttp.Options
	// LoginLockout records failed logins and locks its key after too many failures.
	// LoginLockout 记录登录失败，并在失败过多后锁定对应 key。
	LoginLockout authcore.Lockout
	// LoginLockoutKeyFunc returns the lockout key for a login attempt.
	// The default key uses the client IP when LoginLockout is set.
	// When LoginLockout is set, the key must be non-empty.
	// LoginLockoutKeyFunc 返回一次登录尝试的锁定 key。
	// 设置 LoginLockout 时，默认 key 使用客户端 IP。
	// 设置 LoginLockout 时，key 不能为空。
	LoginLockoutKeyFunc func(*http.Request, string) string
	// Events configures auth lifecycle hooks.
	// Events 配置认证生命周期 hook。
	Events Events
	// Logger records auth lifecycle hook failures when set.
	// Logger 非空时记录认证生命周期 hook 失败。
	Logger *slog.Logger
}

// DefaultOptions returns the default handler options.
// DefaultOptions 返回默认 handler 选项。
func DefaultOptions() Options {
	return Options{
		BasePath:          new(defaultAuthBasePath),
		RefreshCookiePath: "",
		CSRFCookiePath:    "/",
		RefreshCookieName: authsession.DefaultRefreshCookieName,
		CSRFCookieName:    authsession.DefaultCSRFCookieName,
		CSRFHeaderName:    authsession.DefaultCSRFHeaderName,
		MaxBodyBytes:      defaultMaxBodyBytes,
		RateLimit:         new(DefaultRateLimitOptions()),
	}
}

func (opts Options) normalized() Options {
	defaults := DefaultOptions()
	opts.BasePath = new(*cmp.Or(opts.BasePath, defaults.BasePath))
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = defaults.MaxBodyBytes
	}
	opts.TrustedProxies = slices.Clone(opts.TrustedProxies)
	opts.ClientIPHeaders = slices.Clone(opts.ClientIPHeaders)

	rate := *cmp.Or(opts.RateLimit, defaults.RateLimit)
	rate.TrustedProxies, rate.ClientIPHeaders = authroute.RateLimitIP(
		rate.TrustedProxies, rate.ClientIPHeaders, opts.TrustedProxies, opts.ClientIPHeaders,
	)
	opts.RateLimit = &rate

	if strings.TrimSpace(opts.RefreshCookieName) == "" {
		opts.RefreshCookieName = defaults.RefreshCookieName
	}
	if strings.TrimSpace(opts.CSRFCookieName) == "" {
		opts.CSRFCookieName = defaults.CSRFCookieName
	}
	if strings.TrimSpace(opts.CSRFHeaderName) == "" {
		opts.CSRFHeaderName = defaults.CSRFHeaderName
	}
	if strings.TrimSpace(opts.RefreshCookiePath) == "" {
		opts.RefreshCookiePath = cmp.Or(*opts.BasePath, "/")
	} else {
		opts.RefreshCookiePath = normalizePath(opts.RefreshCookiePath)
	}
	opts.CSRFCookiePath = normalizePath(opts.CSRFCookiePath)
	return opts
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

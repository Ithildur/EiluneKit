// Package session provides cookie helpers for auth flows.
// Cookie writers only need Header() http.Header, as provided by
// http.ResponseWriter and routes.HTTP(ctx).
// Package session 提供认证流程的 cookie 辅助函数。
// 写入 Cookie 只需要 Header() http.Header，可直接传入 http.ResponseWriter 或 routes.HTTP(ctx)。
//
// Usage (Double-submit CSRF) / 用法（双提交 CSRF）:
//
//	csrf := uuid.New().String()
//	SetCSRFCookie(w, csrf, exp, CookieConfig{Name: DefaultCSRFCookieName, Path: "/"})
//	// Client sends header: X-CSRF-Token: <csrf>
//	ok := ValidateDoubleSubmit(r, DefaultCSRFCookieName, DefaultCSRFHeaderName)
package session

import (
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Ithildur/EiluneKit/clientip"
)

// CookieConfig configures auth cookies.
// CookieConfig 配置认证 cookie。
type CookieConfig struct {
	Name        string
	Path        string
	Domain      string
	Secure      bool
	SameSite    http.SameSite
	SessionOnly bool
}

const (
	DefaultRefreshCookieName = "refresh"
	DefaultCSRFCookieName    = "csrf"
	DefaultCSRFHeaderName    = "X-CSRF-Token"
)

// CookieTrustOptions configures forwarded-proto trust.
// CookieTrustOptions 配置转发协议头信任边界。
type CookieTrustOptions struct {
	TrustedProxies []netip.Prefix
}

type cookieWriter interface {
	Header() http.Header
}

// SetRefreshCookie writes an HttpOnly refresh token cookie.
// SetRefreshCookie 写入启用 HttpOnly 的刷新令牌 Cookie。
func SetRefreshCookie(w cookieWriter, token string, exp time.Time, cfg CookieConfig) {
	cfg.setTokenCookie(w, token, exp, true)
}

// SetCSRFCookie writes a CSRF token cookie readable by client scripts.
// SetCSRFCookie 写入客户端脚本可读取的 CSRF 令牌 Cookie。
func SetCSRFCookie(w cookieWriter, token string, exp time.Time, cfg CookieConfig) {
	cfg.setTokenCookie(w, token, exp, false)
}

// ClearCookie removes a cookie.
// ClearCookie 删除 cookie。
func ClearCookie(w cookieWriter, cfg CookieConfig) {
	c := cfg.cookie()
	c.MaxAge = -1
	writeCookie(w, c)
}

func (cfg CookieConfig) setTokenCookie(w cookieWriter, token string, exp time.Time, httpOnly bool) {
	if w == nil {
		return
	}
	c := cfg.cookie()
	c.Value = token
	c.HttpOnly = httpOnly
	if !cfg.SessionOnly {
		c.Expires = exp
		c.MaxAge = max(int(time.Until(exp).Seconds()), 0)
	}
	writeCookie(w, c)
}

func (cfg CookieConfig) cookie() *http.Cookie {
	return &http.Cookie{
		Name:     cfg.Name,
		Path:     cookiePath(cfg.Path),
		Domain:   cfg.Domain,
		Secure:   cfg.Secure,
		SameSite: cfg.SameSite,
	}
}

// ReadCookie returns the cookie value.
// Missing cookies return an empty string.
// ReadCookie 返回 cookie 值。
// 缺失 cookie 时返回空字符串。
func ReadCookie(r *http.Request, name string) string {
	if r == nil || name == "" {
		return ""
	}
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// ValidateDoubleSubmit compares the CSRF cookie and header.
// ValidateDoubleSubmit 比较 CSRF cookie 与 header。
func ValidateDoubleSubmit(r *http.Request, cookieName, headerName string) bool {
	cookie := ReadCookie(r, cookieName)
	return cookie != "" && strings.TrimSpace(r.Header.Get(headerName)) == cookie
}

// DefaultCookieConfig derives Secure and SameSite from r.
// TLS is always trusted. X-Forwarded-Proto is trusted only for TrustedProxies.
// DefaultCookieConfig 从 r 推导 Secure 与 SameSite。
// TLS 总是可信；X-Forwarded-Proto 仅对 TrustedProxies 生效。
func DefaultCookieConfig(r *http.Request, opts CookieTrustOptions) CookieConfig {
	if r != nil && (r.TLS != nil || isForwardedHTTPS(r, opts.TrustedProxies)) {
		return CookieConfig{Secure: true, SameSite: http.SameSiteNoneMode}
	}
	return CookieConfig{SameSite: http.SameSiteLaxMode}
}

func isForwardedHTTPS(r *http.Request, trusted []netip.Prefix) bool {
	if len(trusted) == 0 || !strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return false
	}
	ip, ok := clientip.FromRemote(r.RemoteAddr)
	if !ok {
		return false
	}
	for _, prefix := range trusted {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func writeCookie(w cookieWriter, c *http.Cookie) {
	if value := c.String(); value != "" {
		w.Header().Add("Set-Cookie", value)
	}
}

func cookiePath(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return "/" + path
}

package authhttp

import (
	stdhttp "net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Ithildur/EiluneKit/http/middleware"

	"github.com/go-chi/httprate"
)

// RateLimitOptions configures LoginRateLimit.
// RateLimitOptions 配置 LoginRateLimit。
type RateLimitOptions struct {
	Disabled       bool
	Requests       int
	Window         time.Duration
	IPv4PrefixBits int
	IPv6PrefixBits int
	TrustedProxies []netip.Prefix
	// ClientIPHeaders overrides clientip.Options.Headers; nil inherits the handler's setting.
	// Standalone LoginRateLimit uses the default order for nil.
	// ClientIPHeaders 覆盖 clientip.Options.Headers；nil 继承 handler 配置。
	// 单独调用 LoginRateLimit 时，nil 使用默认顺序。
	ClientIPHeaders []string
	KeyFunc         httprate.KeyFunc
}

// WithClientIPDefaults returns a copy that inherits missing proxy and header settings.
// A non-nil empty ClientIPHeaders disables forwarded headers.
// WithClientIPDefaults 返回继承缺省代理和请求头配置的副本。
// 非 nil 的空 ClientIPHeaders 禁用转发头。
func (opts RateLimitOptions) WithClientIPDefaults(proxies []netip.Prefix, headers []string) *RateLimitOptions {
	if len(opts.TrustedProxies) == 0 {
		opts.TrustedProxies = proxies
	}
	if opts.ClientIPHeaders == nil {
		opts.ClientIPHeaders = headers
	}
	opts.TrustedProxies = slices.Clone(opts.TrustedProxies)
	opts.ClientIPHeaders = slices.Clone(opts.ClientIPHeaders)
	return &opts
}

// DefaultRateLimitOptions returns the default login rate limit options.
// DefaultRateLimitOptions 返回默认登录限流选项。
func DefaultRateLimitOptions() RateLimitOptions {
	return RateLimitOptions{
		Requests:       5,
		Window:         time.Minute,
		IPv4PrefixBits: 24,
		IPv6PrefixBits: 40,
	}
}

// LoginRateLimit returns a login rate-limit middleware.
// Disabled or nil options return nil.
// LoginRateLimit 返回登录限流中间件。
// 传入 nil 或 Disabled 时返回 nil。
func LoginRateLimit(opts *RateLimitOptions) func(stdhttp.Handler) stdhttp.Handler {
	if opts == nil || opts.Disabled {
		return nil
	}
	effective := *opts
	defaults := DefaultRateLimitOptions()
	if effective.Requests <= 0 {
		effective.Requests = defaults.Requests
	}
	if effective.Window <= 0 {
		effective.Window = defaults.Window
	}
	if effective.KeyFunc == nil {
		if effective.IPv4PrefixBits <= 0 {
			effective.IPv4PrefixBits = defaults.IPv4PrefixBits
		}
		if effective.IPv6PrefixBits <= 0 {
			effective.IPv6PrefixBits = defaults.IPv6PrefixBits
		}
		effective.KeyFunc = middleware.RateLimitKeyByIP(
			effective.IPv4PrefixBits,
			effective.IPv6PrefixBits,
			middleware.RateLimitKeyOptions{
				TrustedProxies: effective.TrustedProxies,
				Headers:        effective.ClientIPHeaders,
			},
		)
	}
	return middleware.RateLimit(middleware.RateLimitOptions{
		Requests: effective.Requests,
		Window:   effective.Window,
		KeyFunc:  effective.KeyFunc,
	})
}

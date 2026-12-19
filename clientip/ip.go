// Package clientip provides client IP helpers.
// Package clientip 提供客户端 IP 辅助函数。
package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Options configures forwarded-header trust.
// Options 配置转发头信任边界。
type Options struct {
	TrustedProxies []netip.Prefix
	// Headers lists accepted client IP headers in priority order.
	// Nil uses X-Forwarded-For, X-Real-IP, Forwarded, True-Client-IP, then CF-Connecting-IP.
	// An empty non-nil slice disables forwarded headers. Other names accept a single IP.
	// Headers 按优先级列出接受的客户端 IP 头。
	// Nil 依次使用 X-Forwarded-For、X-Real-IP、Forwarded、True-Client-IP、CF-Connecting-IP。
	// 非 nil 空切片禁用转发头。其他头名称按单个 IP 解析。
	Headers []string
}

// FromRemote parses an IP from remoteAddr.
// FromRemote 从 remoteAddr 解析 IP。
func FromRemote(remoteAddr string) (netip.Addr, bool) {
	remote := strings.TrimSpace(remoteAddr)
	if strings.HasPrefix(remote, "[") || strings.Count(remote, ":") == 1 {
		host, _, err := net.SplitHostPort(remote)
		if err != nil {
			return netip.Addr{}, false
		}
		remote = strings.TrimSpace(host)
	}
	ip, err := netip.ParseAddr(remote)
	return ip, err == nil
}

// FromRequest returns the client IP for r.
// Only peers in TrustedProxies can supply forwarded IPs. Limit Headers to
// the fields your proxy sanitizes or overwrites.
// FromRequest 返回 r 的客户端 IP。
// 仅当直连方属于 TrustedProxies 时才读取转发头。Headers 应仅包含代理清理或重写的头。
//
// Example / 示例:
//
//	ip, ok := clientip.FromRequest(r, clientip.Options{})
func FromRequest(r *http.Request, opts Options) (netip.Addr, bool) {
	if r == nil {
		return netip.Addr{}, false
	}
	remote, ok := FromRemote(r.RemoteAddr)
	if !ok {
		return netip.Addr{}, false
	}
	if !opts.trusted(remote) {
		return remote, true
	}

	headers := opts.Headers
	if headers == nil {
		headers = []string{"X-Forwarded-For", "X-Real-IP", "Forwarded", "True-Client-IP", "CF-Connecting-IP"}
	}
	for _, name := range headers {
		name = http.CanonicalHeaderKey(name)
		raw := r.Header.Get(name)
		if raw == "" {
			continue
		}
		if ip := opts.headerIP(name, raw, remote); ip.IsValid() {
			return ip, true
		}
	}
	return remote, true
}

// Only an entirely invalid header allows a lower-priority header to be used.
// 仅当整个请求头没有有效地址时，才使用优先级更低的请求头。
func (opts Options) headerIP(name, raw string, remote netip.Addr) netip.Addr {
	list := name == "X-Forwarded-For" || name == "Forwarded"
	var fallback netip.Addr
	for raw != "" {
		rest, part, ok := strings.CutLast(raw, ",")
		if !list || !ok {
			rest, part = "", raw
		}
		raw = rest
		var ip netip.Addr
		if name == "Forwarded" {
			ip = forwardedFor(part)
		} else {
			ip, _ = netip.ParseAddr(strings.TrimSpace(part))
		}
		if !ip.IsValid() {
			continue
		}
		if !opts.trusted(ip) {
			return ip
		}
		fallback = remote
	}
	return fallback
}

func forwardedFor(part string) netip.Addr {
	for param := range strings.SplitSeq(part, ";") {
		key, val, ok := strings.Cut(strings.TrimSpace(param), "=")
		if !ok || !strings.EqualFold(key, "for") {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), "\"")
		if host, _, err := net.SplitHostPort(val); err == nil {
			val = host
		}
		val = strings.TrimPrefix(val, "[")
		val = strings.TrimSuffix(val, "]")
		if ip, err := netip.ParseAddr(val); err == nil {
			return ip
		}
	}
	return netip.Addr{}
}

func (opts Options) trusted(ip netip.Addr) bool {
	for _, p := range opts.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

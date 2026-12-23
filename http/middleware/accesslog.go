package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/Ithildur/EiluneKit/clientip"
)

// AccessLogOptions configures AccessLog.
// AccessLogOptions 配置 AccessLog。
type AccessLogOptions struct {
	Disabled bool
	Logger   *slog.Logger
	MinLevel slog.Level
	Skip     func(r *http.Request, status int) bool
	ClientIP clientip.Options
}

// AccessLog logs requests with method, path, status, and latency.
// A normal return after cancellation without a final response logs canceled=true and status=0.
// Aborted requests include aborted=true and status=0 when no final status was observed.
// Panics propagate unchanged. Skip and MinLevel also apply to aborted requests.
// AccessLog 记录请求的 method、path、status 和 latency。
// 请求取消后正常返回且未观察到最终响应时，记录 canceled=true 和 status=0。
// 中止请求包含 aborted=true；未观察到最终状态时 status=0。
// panic 原样传播；Skip 和 MinLevel 同样适用于中止请求。
//
// Example / 示例:
//
//	r.Use(middleware.AccessLog(middleware.AccessLogOptions{Logger: logger}))
func AccessLog(opts AccessLogOptions) func(http.Handler) http.Handler {
	if opts.Disabled || opts.Logger == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	opts.ClientIP.TrustedProxies = slices.Clone(opts.ClientIP.TrustedProxies)
	opts.ClientIP.Headers = slices.Clone(opts.ClientIP.Headers)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			var state responseState
			completed := false
			defer func() {
				status := state.status
				canceled := completed && status == 0 && state.conn == nil && r.Context().Err() == context.Canceled
				if status == 0 && completed && !canceled {
					status = http.StatusOK
				}
				if opts.Skip != nil && opts.Skip(r, status) {
					return
				}
				level := levelForStatus(status)
				if !completed {
					level = slog.LevelError
				}
				if level < opts.MinLevel || !opts.Logger.Enabled(r.Context(), level) {
					return
				}
				attrs := make([]slog.Attr, 0, 8)
				attrs = append(attrs,
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Int("status", status),
					slog.Int64("latency_ms", time.Since(start).Milliseconds()),
				)
				if !completed {
					attrs = append(attrs, slog.Bool("aborted", true))
				} else if canceled {
					attrs = append(attrs, slog.Bool("canceled", true))
				}
				if reqID := RequestIDFromContext(r.Context()); reqID != "" {
					attrs = append(attrs, slog.String("request_id", reqID))
				}
				if ip, ok := clientip.FromRequest(r, opts.ClientIP); ok {
					attrs = append(attrs, slog.String("remote_ip", ip.String()))
				}
				if ua := r.UserAgent(); ua != "" {
					attrs = append(attrs, slog.String("user_agent", ua))
				}
				opts.Logger.LogAttrs(r.Context(), level, "http_request", attrs...)
			}()
			next.ServeHTTP(state.wrap(w), r)
			completed = true
		})
	}
}

func levelForStatus(status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status >= 400:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

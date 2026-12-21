package proxy

import (
	"context"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"api-gateway/internal/limiter"
)

// TokenLimiter is the rate limiting service used by the HTTP transport layer.
type TokenLimiter interface {
	Allow(ctx context.Context, identity string) (limiter.Decision, error)
}

// RateLimitMiddleware applies the token bucket limiter before forwarding a request.
type RateLimitMiddleware struct {
	limiter TokenLimiter
	next    http.Handler
	metrics *Metrics
	logger  *slog.Logger
}

// NewRateLimitMiddleware creates the rate limiting HTTP middleware.
func NewRateLimitMiddleware(limiterService TokenLimiter, next http.Handler, metrics *Metrics, logger *slog.Logger) *RateLimitMiddleware {
	return &RateLimitMiddleware{
		limiter: limiterService,
		next:    next,
		metrics: metrics,
		logger:  logger,
	}
}

func (m *RateLimitMiddleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	decision, err := m.limiter.Allow(r.Context(), ClientIdentity(r))
	if err != nil {
		m.metrics.ObserveDecision("error")
		m.logger.Error("rate limit check failed", "error", err, "method", r.Method, "path", r.URL.Path)
		WriteProblem(
			w,
			r,
			http.StatusServiceUnavailable,
			problemTypeServiceUnavailable,
			"Service Unavailable",
			"The rate limiter is temporarily unavailable. Retry the request later.",
		)
		return
	}

	w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(decision.Limit, 10))
	w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(maxInt64(decision.Remaining, 0), 10))

	if !decision.Allowed {
		retrySeconds := retryAfterSeconds(decision.RetryAfter)
		w.Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
		m.metrics.ObserveDecision("denied")
		WriteProblem(
			w,
			r,
			http.StatusTooManyRequests,
			problemTypeRateLimited,
			"Too Many Requests",
			"The rate limit for this client has been exceeded. Retry after the interval specified in Retry-After.",
		)
		return
	}

	m.metrics.ObserveDecision("allowed")
	m.next.ServeHTTP(w, r)
}

// ClientIdentity builds a rate limit identity: API key when present, otherwise
// the client IP address. Forwarded headers are intentionally not trusted.
func ClientIdentity(r *http.Request) string {
	if apiKey := strings.TrimSpace(r.Header.Get("X-API-Key")); apiKey != "" {
		return "api-key:" + apiKey
	}

	host := strings.TrimSpace(r.RemoteAddr)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	if host == "" {
		host = "unknown"
	}
	return "ip:" + host
}

func retryAfterSeconds(delay time.Duration) int64 {
	if delay <= 0 {
		return 1
	}
	seconds := int64(math.Ceil(delay.Seconds()))
	if seconds < 1 {
		return 1
	}
	return seconds
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// LoggingMiddleware writes one structured access log entry per request.
func LoggingMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(recorder, r)

		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		logger.InfoContext(
			r.Context(),
			"http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", float64(time.Since(start).Microseconds())/1000.0,
		)
	})
}

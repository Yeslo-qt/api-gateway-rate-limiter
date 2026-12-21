package proxy

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
)

// RouterDependencies contains everything the transport layer needs.
type RouterDependencies struct {
	Limiter     TokenLimiter
	UpstreamURL *url.URL
	Metrics     *Metrics
	Logger      *slog.Logger
}

// NewRouter builds the gateway HTTP routes:
//   - /metrics: Prometheus exposition endpoint (not proxied, not rate limited)
//   - /: logging -> metrics -> rate limit -> reverse proxy
func NewRouter(deps RouterDependencies) (http.Handler, error) {
	if deps.Limiter == nil {
		return nil, fmt.Errorf("proxy: limiter is nil")
	}
	if deps.UpstreamURL == nil {
		return nil, fmt.Errorf("proxy: upstream URL is nil")
	}
	if deps.Metrics == nil {
		return nil, fmt.Errorf("proxy: metrics is nil")
	}
	if deps.Logger == nil {
		return nil, fmt.Errorf("proxy: logger is nil")
	}

	upstream, err := NewUpstreamProxy(deps.UpstreamURL, deps.Metrics, deps.Logger)
	if err != nil {
		return nil, err
	}

	rateLimited := NewRateLimitMiddleware(deps.Limiter, upstream, deps.Metrics, deps.Logger)
	observed := deps.Metrics.instrument(rateLimited)
	logged := LoggingMiddleware(deps.Logger, observed)

	mux := http.NewServeMux()
	mux.Handle("/", logged)
	mux.Handle("/metrics", deps.Metrics.Handler())
	return mux, nil
}

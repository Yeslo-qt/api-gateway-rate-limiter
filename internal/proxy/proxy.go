package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// UpstreamProxy forwards requests to the configured upstream service and
// converts proxy failures into RFC 7807 responses.
type UpstreamProxy struct {
	reverse *httputil.ReverseProxy
	metrics *Metrics
	logger  *slog.Logger
}

// NewUpstreamProxy creates a reverse proxy for target.
func NewUpstreamProxy(target *url.URL, metrics *Metrics, logger *slog.Logger) (*UpstreamProxy, error) {
	if target == nil {
		return nil, fmt.Errorf("proxy: upstream target is nil")
	}
	if metrics == nil {
		return nil, fmt.Errorf("proxy: metrics is nil")
	}
	if logger == nil {
		return nil, fmt.Errorf("proxy: logger is nil")
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}

	p := &UpstreamProxy{metrics: metrics, logger: logger}
	p.reverse = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
		},
		Transport: transport,
		ErrorLog:  slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				logger.Warn("upstream request canceled by client", "method", r.Method, "path", r.URL.Path, "error", err)
			} else {
				metrics.IncUpstreamError()
				logger.Error("upstream request failed", "method", r.Method, "path", r.URL.Path, "error", err)
			}
			WriteProblem(
				w,
				r,
				http.StatusBadGateway,
				problemTypeBadGateway,
				"Bad Gateway",
				"The upstream service is unavailable or returned an invalid response.",
			)
		},
	}

	return p, nil
}

// ServeHTTP implements http.Handler.
func (p *UpstreamProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.reverse.ServeHTTP(w, r)
}

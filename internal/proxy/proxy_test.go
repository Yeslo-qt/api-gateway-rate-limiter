package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"api-gateway/internal/limiter"
)

type funcLimiter func(ctx context.Context, identity string) (limiter.Decision, error)

func (f funcLimiter) Allow(ctx context.Context, identity string) (limiter.Decision, error) {
	return f(ctx, identity)
}

func TestUpstreamProxyForwardsRequest(t *testing.T) {
	var (
		gotPath   string
		gotQuery  string
		gotAPIKey string
		gotMethod string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAPIKey = r.Header.Get("X-API-Key")
		gotMethod = r.Method
		w.Header().Set("X-Upstream", "test-upstream")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	}))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	upstreamProxy, err := NewUpstreamProxy(target, NewMetrics(), testLogger())
	if err != nil {
		t.Fatalf("NewUpstreamProxy() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ping?source=test", strings.NewReader("payload"))
	req.Header.Set("X-API-Key", "forwarded-key")
	rec := httptest.NewRecorder()

	upstreamProxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201", rec.Code)
	}
	if rec.Body.String() != "created" {
		t.Errorf("body = %q, want created", rec.Body.String())
	}
	if got := rec.Header().Get("X-Upstream"); got != "test-upstream" {
		t.Errorf("X-Upstream response header = %q, want test-upstream", got)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("upstream method = %q, want POST", gotMethod)
	}
	if gotPath != "/api/v1/ping" {
		t.Errorf("upstream path = %q, want /api/v1/ping", gotPath)
	}
	if gotQuery != "source=test" {
		t.Errorf("upstream query = %q, want source=test", gotQuery)
	}
	if gotAPIKey != "forwarded-key" {
		t.Errorf("upstream X-API-Key = %q, want forwarded-key", gotAPIKey)
	}
}

func TestUpstreamProxyBadGateway(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	upstream.Close()

	metrics := NewMetrics()
	upstreamProxy, err := NewUpstreamProxy(target, metrics, testLogger())
	if err != nil {
		t.Fatalf("NewUpstreamProxy() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	rec := httptest.NewRecorder()
	upstreamProxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != ProblemContentType {
		t.Errorf("Content-Type = %q, want %q", got, ProblemContentType)
	}

	problem := decodeProblem(t, rec)
	if problem.Type != problemTypeBadGateway {
		t.Errorf("problem.Type = %q, want %q", problem.Type, problemTypeBadGateway)
	}
	if problem.Title != "Bad Gateway" {
		t.Errorf("problem.Title = %q, want Bad Gateway", problem.Title)
	}
	if problem.Status != http.StatusBadGateway {
		t.Errorf("problem.Status = %d, want 502", problem.Status)
	}
	if problem.Detail == "" {
		t.Error("problem.Detail is empty")
	}

	body := scrapeMetrics(t, metrics)
	if !strings.Contains(body, "gateway_upstream_errors_total 1") {
		t.Errorf("upstream error metric missing from:\n%s", body)
	}
}

func TestRouterRateLimitAndMetrics(t *testing.T) {
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if r.URL.Path != "/api/v1/ping" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Upstream", "router-test")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	}))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}

	metrics := NewMetrics()
	var limiterCalls int
	var seenIdentity string
	limiterFunc := funcLimiter(func(_ context.Context, identity string) (limiter.Decision, error) {
		limiterCalls++
		seenIdentity = identity
		if limiterCalls == 1 {
			return limiter.Decision{Allowed: true, Limit: 10, Remaining: 9}, nil
		}
		return limiter.Decision{Allowed: false, Limit: 10, Remaining: 0, RetryAfter: 1500 * time.Millisecond}, nil
	})

	router, err := NewRouter(RouterDependencies{
		Limiter:     limiterFunc,
		UpstreamURL: target,
		Metrics:     metrics,
		Logger:      testLogger(),
	})
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}

	allowedReq := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	allowedReq.Header.Set("X-API-Key", "router-key")
	allowedRec := httptest.NewRecorder()
	router.ServeHTTP(allowedRec, allowedReq)

	if allowedRec.Code != http.StatusOK {
		t.Fatalf("allowed status = %d, want 200", allowedRec.Code)
	}
	if allowedRec.Body.String() != "pong" {
		t.Errorf("allowed body = %q, want pong", allowedRec.Body.String())
	}
	if got := allowedRec.Header().Get("X-Upstream"); got != "router-test" {
		t.Errorf("X-Upstream = %q, want router-test", got)
	}
	if got := allowedRec.Header().Get("X-RateLimit-Limit"); got != "10" {
		t.Errorf("X-RateLimit-Limit = %q, want 10", got)
	}
	if got := allowedRec.Header().Get("X-RateLimit-Remaining"); got != "9" {
		t.Errorf("X-RateLimit-Remaining = %q, want 9", got)
	}
	if seenIdentity != "api-key:router-key" {
		t.Errorf("limiter identity = %q, want api-key:router-key", seenIdentity)
	}
	if got := upstreamCalls.Load(); got != 1 {
		t.Errorf("upstream calls after allowed request = %d, want 1", got)
	}

	deniedReq := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	deniedReq.Header.Set("X-API-Key", "router-key")
	deniedRec := httptest.NewRecorder()
	router.ServeHTTP(deniedRec, deniedReq)

	if deniedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("denied status = %d, want 429", deniedRec.Code)
	}
	if got := deniedRec.Header().Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want 2", got)
	}
	if got := upstreamCalls.Load(); got != 1 {
		t.Errorf("upstream calls after denied request = %d, want 1", got)
	}

	metricsReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metricsRec := httptest.NewRecorder()
	router.ServeHTTP(metricsRec, metricsReq)

	if metricsRec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", metricsRec.Code)
	}
	if got := metricsRec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("GET /metrics Content-Type = %q, want text/plain", got)
	}

	body := metricsRec.Body.String()
	for _, want := range []string{
		`gateway_http_requests_total{method="GET",status="200"} 1`,
		`gateway_http_requests_total{method="GET",status="429"} 1`,
		`gateway_http_request_duration_seconds_count{method="GET",status="200"} 1`,
		`gateway_rate_limit_decisions_total{decision="allowed"} 1`,
		`gateway_rate_limit_decisions_total{decision="denied"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metric %q missing from:\n%s", want, body)
		}
	}

	// Scraping /metrics must not be counted as an API request.
	secondScrape := httptest.NewRecorder()
	router.ServeHTTP(secondScrape, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if body := secondScrape.Body.String(); !strings.Contains(body, `gateway_http_requests_total{method="GET",status="200"} 1`) {
		t.Errorf("GET /metrics changed request counter:\n%s", body)
	}
}

func TestNewUpstreamProxyValidation(t *testing.T) {
	validTarget, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}

	if _, err := NewUpstreamProxy(nil, NewMetrics(), testLogger()); err == nil {
		t.Error("NewUpstreamProxy(nil target) error = nil, want error")
	}
	if _, err := NewUpstreamProxy(validTarget, nil, testLogger()); err == nil {
		t.Error("NewUpstreamProxy(nil metrics) error = nil, want error")
	}
	if _, err := NewUpstreamProxy(validTarget, NewMetrics(), nil); err == nil {
		t.Error("NewUpstreamProxy(nil logger) error = nil, want error")
	}
}

func TestNewRouterValidation(t *testing.T) {
	validTarget, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	validLimiter := funcLimiter(func(context.Context, string) (limiter.Decision, error) {
		return limiter.Decision{Allowed: true}, nil
	})

	tests := []struct {
		name string
		deps RouterDependencies
	}{
		{name: "nil limiter", deps: RouterDependencies{UpstreamURL: validTarget, Metrics: NewMetrics(), Logger: testLogger()}},
		{name: "nil upstream URL", deps: RouterDependencies{Limiter: validLimiter, Metrics: NewMetrics(), Logger: testLogger()}},
		{name: "nil metrics", deps: RouterDependencies{Limiter: validLimiter, UpstreamURL: validTarget, Logger: testLogger()}},
		{name: "nil logger", deps: RouterDependencies{Limiter: validLimiter, UpstreamURL: validTarget, Metrics: NewMetrics()}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewRouter(tt.deps); err == nil {
				t.Error("NewRouter() error = nil, want error")
			}
		})
	}
}

package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"api-gateway/internal/limiter"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

type mockLimiter struct {
	mu         sync.Mutex
	decision   limiter.Decision
	err        error
	identities []string
}

func (s *mockLimiter) Allow(_ context.Context, identity string) (limiter.Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.identities = append(s.identities, identity)
	return s.decision, s.err
}

func (s *mockLimiter) seenIdentities() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.identities...)
}

func scrapeMetrics(t *testing.T, metrics *Metrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	return rec.Body.String()
}

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) Problem {
	t.Helper()
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("failed to decode problem response %q: %v", rec.Body.String(), err)
	}
	return problem
}

func TestRateLimitMiddlewareAllowsRequest(t *testing.T) {
	metrics := NewMetrics()
	limiterMock := &mockLimiter{decision: limiter.Decision{
		Allowed:   true,
		Limit:     10,
		Remaining: 9,
	}}
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	middleware := NewRateLimitMiddleware(limiterMock, next, metrics, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.RemoteAddr = "192.0.2.10:4321"
	req.Header.Set("X-API-Key", "secret-key")
	rec := httptest.NewRecorder()

	middleware.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "ok" {
		t.Errorf("body = %q, want ok", rec.Body.String())
	}
	if got := rec.Header().Get("X-RateLimit-Limit"); got != "10" {
		t.Errorf("X-RateLimit-Limit = %q, want 10", got)
	}
	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "9" {
		t.Errorf("X-RateLimit-Remaining = %q, want 9", got)
	}
	if got := rec.Header().Get("Retry-After"); got != "" {
		t.Errorf("Retry-After = %q, want empty", got)
	}
	if nextCalls != 1 {
		t.Errorf("next calls = %d, want 1", nextCalls)
	}
	identities := limiterMock.seenIdentities()
	if len(identities) != 1 || identities[0] != "api-key:secret-key" {
		t.Errorf("limiter identities = %v, want [api-key:secret-key]", identities)
	}
	if body := scrapeMetrics(t, metrics); !strings.Contains(body, `gateway_rate_limit_decisions_total{decision="allowed"} 1`) {
		t.Errorf("allowed decision metric missing from:\n%s", body)
	}
}

func TestRateLimitMiddlewareDeniesRequest(t *testing.T) {
	metrics := NewMetrics()
	limiterMock := &mockLimiter{decision: limiter.Decision{
		Allowed:    false,
		Limit:      10,
		Remaining:  0,
		RetryAfter: 1500 * time.Millisecond,
	}}
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusOK)
	})
	middleware := NewRateLimitMiddleware(limiterMock, next, metrics, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	rec := httptest.NewRecorder()
	metrics.instrument(middleware).ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if nextCalls != 0 {
		t.Errorf("next calls = %d, want 0", nextCalls)
	}
	if got := rec.Header().Get("Content-Type"); got != ProblemContentType {
		t.Errorf("Content-Type = %q, want %q", got, ProblemContentType)
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want 2", got)
	}
	if got := rec.Header().Get("X-RateLimit-Limit"); got != "10" {
		t.Errorf("X-RateLimit-Limit = %q, want 10", got)
	}
	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "0" {
		t.Errorf("X-RateLimit-Remaining = %q, want 0", got)
	}

	problem := decodeProblem(t, rec)
	if problem.Type != problemTypeRateLimited {
		t.Errorf("problem.Type = %q, want %q", problem.Type, problemTypeRateLimited)
	}
	if problem.Title != "Too Many Requests" {
		t.Errorf("problem.Title = %q, want Too Many Requests", problem.Title)
	}
	if problem.Status != http.StatusTooManyRequests {
		t.Errorf("problem.Status = %d, want 429", problem.Status)
	}
	if problem.Detail == "" {
		t.Error("problem.Detail is empty")
	}
	if problem.Instance != "/api/v1/ping" {
		t.Errorf("problem.Instance = %q, want /api/v1/ping", problem.Instance)
	}

	body := scrapeMetrics(t, metrics)
	for _, want := range []string{
		`gateway_rate_limit_decisions_total{decision="denied"} 1`,
		`gateway_http_requests_total{method="GET",status="429"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metric %q missing from:\n%s", want, body)
		}
	}
}

func TestRateLimitMiddlewareLimiterError(t *testing.T) {
	metrics := NewMetrics()
	limiterMock := &mockLimiter{err: errors.New("redis connection refused")}
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusOK)
	})
	middleware := NewRateLimitMiddleware(limiterMock, next, metrics, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	rec := httptest.NewRecorder()
	metrics.instrument(middleware).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if nextCalls != 0 {
		t.Errorf("next calls = %d, want 0", nextCalls)
	}
	if got := rec.Header().Get("Content-Type"); got != ProblemContentType {
		t.Errorf("Content-Type = %q, want %q", got, ProblemContentType)
	}

	problem := decodeProblem(t, rec)
	if problem.Type != problemTypeServiceUnavailable {
		t.Errorf("problem.Type = %q, want %q", problem.Type, problemTypeServiceUnavailable)
	}
	if problem.Status != http.StatusServiceUnavailable {
		t.Errorf("problem.Status = %d, want 503", problem.Status)
	}
	if strings.Contains(rec.Body.String(), "redis connection refused") {
		t.Errorf("problem response leaks internal error: %s", rec.Body.String())
	}

	body := scrapeMetrics(t, metrics)
	for _, want := range []string{
		`gateway_rate_limit_decisions_total{decision="error"} 1`,
		`gateway_http_requests_total{method="GET",status="503"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metric %q missing from:\n%s", want, body)
		}
	}
}

func TestRateLimitMiddlewareClampsNegativeRemaining(t *testing.T) {
	metrics := NewMetrics()
	limiterMock := &mockLimiter{decision: limiter.Decision{Allowed: true, Limit: 3, Remaining: -2}}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	middleware := NewRateLimitMiddleware(limiterMock, next, metrics, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	middleware.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "0" {
		t.Errorf("X-RateLimit-Remaining = %q, want 0", got)
	}
}

func TestClientIdentity(t *testing.T) {
	tests := []struct {
		name       string
		apiKey     string
		remoteAddr string
		want       string
	}{
		{
			name:       "API key takes priority over IP",
			apiKey:     "  client-key  ",
			remoteAddr: "192.0.2.10:4321",
			want:       "api-key:client-key",
		},
		{
			name:       "IPv4 address without API key",
			remoteAddr: "192.0.2.10:4321",
			want:       "ip:192.0.2.10",
		},
		{
			name:       "IPv6 address without port",
			remoteAddr: "2001:db8::1",
			want:       "ip:2001:db8::1",
		},
		{
			name:       "IPv6 address with port",
			remoteAddr: "[2001:db8::1]:443",
			want:       "ip:2001:db8::1",
		},
		{
			name:       "blank API key falls back to IP",
			apiKey:     "   ",
			remoteAddr: "203.0.113.7:80",
			want:       "ip:203.0.113.7",
		},
		{
			name:       "unknown remote address",
			remoteAddr: "",
			want:       "ip:unknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.apiKey != "" {
				req.Header.Set("X-API-Key", tt.apiKey)
			}
			if got := ClientIdentity(req); got != tt.want {
				t.Errorf("ClientIdentity() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	tests := []struct {
		name  string
		delay time.Duration
		want  int64
	}{
		{name: "zero", delay: 0, want: 1},
		{name: "negative", delay: -time.Second, want: 1},
		{name: "sub-second rounds up", delay: time.Millisecond, want: 1},
		{name: "fractional seconds round up", delay: 1500 * time.Millisecond, want: 2},
		{name: "whole seconds stay exact", delay: 3 * time.Second, want: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := retryAfterSeconds(tt.delay); got != tt.want {
				t.Errorf("retryAfterSeconds(%v) = %d, want %d", tt.delay, got, tt.want)
			}
		})
	}
}

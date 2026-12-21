package proxy

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds Prometheus collectors owned by the gateway.
type Metrics struct {
	registry            *prometheus.Registry
	requestsTotal       *prometheus.CounterVec
	requestDuration     *prometheus.HistogramVec
	rateLimitDecisions  *prometheus.CounterVec
	upstreamErrorsTotal prometheus.Counter
}

// NewMetrics creates and registers gateway Prometheus metrics.
func NewMetrics() *Metrics {
	registry := prometheus.NewRegistry()

	requestsTotal := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "gateway",
		Name:      "http_requests_total",
		Help:      "Total number of HTTP requests handled by the gateway.",
	}, []string{"method", "status"})

	requestDuration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "gateway",
		Name:      "http_request_duration_seconds",
		Help:      "HTTP request latency in seconds.",
		Buckets:   []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
	}, []string{"method", "status"})

	rateLimitDecisions := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "gateway",
		Name:      "rate_limit_decisions_total",
		Help:      "Rate limiter decisions grouped by outcome (allowed, denied, error).",
	}, []string{"decision"})

	upstreamErrorsTotal := prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "gateway",
		Name:      "upstream_errors_total",
		Help:      "Total number of upstream proxy errors.",
	})

	registry.MustRegister(requestsTotal, requestDuration, rateLimitDecisions, upstreamErrorsTotal)

	return &Metrics{
		registry:            registry,
		requestsTotal:       requestsTotal,
		requestDuration:     requestDuration,
		rateLimitDecisions:  rateLimitDecisions,
		upstreamErrorsTotal: upstreamErrorsTotal,
	}
}

// Handler exposes metrics in the Prometheus text exposition format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// ObserveRequest records request count and latency for a completed request.
func (m *Metrics) ObserveRequest(method string, status int, duration time.Duration) {
	statusLabel := strconv.Itoa(status)
	m.requestsTotal.WithLabelValues(method, statusLabel).Inc()
	m.requestDuration.WithLabelValues(method, statusLabel).Observe(duration.Seconds())
}

// ObserveDecision records a rate limiter outcome.
func (m *Metrics) ObserveDecision(decision string) {
	m.rateLimitDecisions.WithLabelValues(decision).Inc()
}

// IncUpstreamError records a failed upstream proxy attempt.
func (m *Metrics) IncUpstreamError() {
	m.upstreamErrorsTotal.Inc()
}

func (m *Metrics) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(recorder, r)

		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		m.ObserveRequest(r.Method, status, time.Since(start))
	})
}

// statusWriter captures the response status and keeps optional interfaces
// available to ReverseProxy through Unwrap.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 && (status >= http.StatusOK || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

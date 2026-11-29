package server

import (
	"net/http"
	"strconv"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/logging"
	"github.com/siddharthadhyani/gatehouse/internal/metrics"
)

// Metrics owns every series the gateway exports and implements proxy.Observer.
//
// Series cardinality is bounded by construction: backend names come from
// configuration, methods and status classes are small fixed sets, and no label
// value is ever taken from client input. That is a deliberate constraint - see
// docs/adr/0004-cardinality.md.
type Metrics struct {
	registry *metrics.Registry

	requests   *metrics.CounterVec
	duration   *metrics.HistogramVec
	attempts   *metrics.CounterVec
	attemptDur *metrics.HistogramVec
	retries    *metrics.CounterVec
	limited    *metrics.CounterVec
	inflight   *metrics.GaugeVec
	evictions  *metrics.CounterVec
}

// NewMetrics registers the gateway families on reg.
func NewMetrics(reg *metrics.Registry) *Metrics {
	return &Metrics{
		registry:   reg,
		requests:   reg.Counter("gatehouse_http_requests_total", "Requests handled, by status class.", "method", "status"),
		duration:   reg.Histogram("gatehouse_http_request_duration_seconds", "End-to-end request duration.", nil, "status"),
		attempts:   reg.Counter("gatehouse_upstream_attempts_total", "Upstream attempts, by backend and outcome.", "backend", "outcome"),
		attemptDur: reg.Histogram("gatehouse_upstream_attempt_duration_seconds", "Duration of a single upstream attempt.", nil, "backend"),
		retries:    reg.Counter("gatehouse_retries_total", "Retries, by reason.", "reason"),
		limited:    reg.Counter("gatehouse_rate_limited_total", "Requests rejected by the rate limiter.", "key_type"),
		inflight:   reg.Gauge("gatehouse_inflight_requests", "Requests currently being handled."),
		evictions:  reg.Counter("gatehouse_ratelimit_evictions_total", "Rate-limit buckets evicted under memory pressure."),
	}
}

// Registry exposes the underlying registry for the exposition handler.
func (m *Metrics) Registry() *metrics.Registry { return m.registry }

// Attempt implements proxy.Observer.
func (m *Metrics) Attempt(upstream, method string, status int, err error, d time.Duration) {
	outcome := "ok"
	switch {
	case err != nil:
		outcome = "transport_error"
	case status >= 500:
		outcome = "server_error"
	case status == 0:
		outcome = "no_response"
	}
	m.attempts.With(upstream, outcome).Inc()
	m.attemptDur.With(upstream).Observe(d.Seconds())
}

// Retry implements proxy.Observer.
func (m *Metrics) Retry(reason string) {
	m.retries.With(reason).Inc()
}

// Middleware records request count, status class and end-to-end duration.
func (m *Metrics) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			m.inflight.With().Inc()
			defer func() {
				m.inflight.With().Dec()
				class := statusClass(rec.status)
				m.requests.With(r.Method, class).Inc()
				m.duration.With(class).Observe(time.Since(start).Seconds())
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// Handler serves the Prometheus exposition.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("X-Request-Id", logging.RequestID(r.Context()))
		if err := m.registry.WritePrometheus(w); err != nil {
			http.Error(w, "metrics unavailable", http.StatusInternalServerError)
		}
	})
}

func statusClass(code int) string {
	if code < 100 || code > 599 {
		return "0xx"
	}
	return strconv.Itoa(code/100) + "xx"
}

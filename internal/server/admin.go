package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/health"
	"github.com/siddharthadhyani/gatehouse/internal/logging"
)

// Status is the operator view of the running gateway.
type Status struct {
	Version       string           `json:"version"`
	UptimeSeconds float64          `json:"uptime_seconds"`
	Strategy      string           `json:"strategy"`
	Backends      int              `json:"backends"`
	Healthy       int              `json:"healthy_backends"`
	Upstreams     []UpstreamStatus `json:"upstreams"`
	RateLimit     *RateLimitStatus `json:"rate_limit,omitempty"`
}

// UpstreamStatus is one backend's runtime state.
type UpstreamStatus struct {
	Name     string           `json:"name"`
	URL      string           `json:"url"`
	Weight   int              `json:"weight"`
	Healthy  bool             `json:"healthy"`
	Inflight int64            `json:"inflight"`
	Breaker  string           `json:"breaker,omitempty"`
	Health   *health.Snapshot `json:"health,omitempty"`
}

// RateLimitStatus reports limiter counters so an operator can tell "the limit
// is too low" from "one client is abusing the limit".
type RateLimitStatus struct {
	Allowed   uint64 `json:"allowed"`
	Denied    uint64 `json:"denied"`
	Evictions uint64 `json:"evictions"`
	Buckets   int    `json:"buckets"`
}

// AdminHandler is the private surface. It is bound to admin_listen, which must
// not be the public address (enforced by config validation).
func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		// Liveness only: the process is answering, so it is alive. Readiness is
		// a different question and a different endpoint.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		balancer := s.balancer
		s.mu.RUnlock()

		if balancer == nil || balancer.HealthyCount() == 0 {
			writeProblem(w, http.StatusServiceUnavailable, "no_healthy_upstream",
				"every configured upstream is unhealthy", logging.RequestID(r.Context()))
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ready\n"))
	})

	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(s.snapshot())
	})

	mux.HandleFunc("POST /reload", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Reload(); err != nil {
			s.logger.Warn("reload rejected", slog.String("error", err.Error()))
			writeProblem(w, http.StatusConflict, "reload_failed", err.Error(), logging.RequestID(r.Context()))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"reloaded":true}` + "\n"))
	})

	cfg := s.currentConfig()
	if cfg.Metrics.Enabled {
		path := cfg.Metrics.Path
		if path == "" {
			path = "/metrics"
		}
		mux.Handle("GET "+path, s.metrics.Handler())
	}

	return Chain(mux, Recover(s.logger), RequestID)
}

// snapshot builds the status document under the read lock.
func (s *Server) snapshot() Status {
	s.mu.RLock()
	cfg := s.cfg
	balancer := s.balancer
	limiter := s.limiter
	targets := append([]*health.Target(nil), s.targets...)
	s.mu.RUnlock()

	byName := make(map[string]*health.Target, len(targets))
	for _, t := range targets {
		byName[t.Name()] = t
	}

	st := Status{
		Version:       s.version,
		UptimeSeconds: time.Since(s.started).Seconds(),
		Strategy:      string(cfg.Routing.Strategy),
		Backends:      len(cfg.Backends),
	}
	if balancer != nil {
		for _, up := range balancer.Upstreams() {
			entry := UpstreamStatus{
				Name:     up.Name,
				URL:      up.URL.String(),
				Weight:   up.Weight,
				Healthy:  up.Healthy(),
				Inflight: up.Inflight(),
			}
			if up.Breaker != nil {
				entry.Breaker = up.Breaker.State().String()
			}
			if t := byName[up.Name]; t != nil {
				snap := t.Snapshot()
				entry.Health = &snap
			}
			if entry.Healthy {
				st.Healthy++
			}
			st.Upstreams = append(st.Upstreams, entry)
		}
	}
	if limiter != nil {
		allowed, denied, evicted := limiter.limiter.Stats()
		st.RateLimit = &RateLimitStatus{
			Allowed:   allowed,
			Denied:    denied,
			Evictions: evicted,
			Buckets:   limiter.limiter.Size(),
		}
	}
	return st
}

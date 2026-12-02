package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/config"
	"github.com/siddharthadhyani/gatehouse/internal/logging"
	"github.com/siddharthadhyani/gatehouse/internal/proxy"
	"github.com/siddharthadhyani/gatehouse/internal/ratelimit"
)

// RateLimiter applies a token bucket per client before the proxy sees the
// request. Rejecting here keeps a abusive client from consuming upstream
// capacity at all, which is the point of limiting at the edge.
type RateLimiter struct {
	limiter  *ratelimit.Limiter
	keyType  string // "ip" or the header name to bucket by
	resolver *proxy.IPResolver
	exempt   []string
	metrics  *Metrics
}

// NewRateLimiter builds the middleware from configuration. A key of
// "header:X-Foo" buckets by that header; an absent header falls back to the
// client IP so one request cannot dodge the limiter by omitting it.
func NewRateLimiter(cfg config.RateLimit, resolver *proxy.IPResolver, m *Metrics) *RateLimiter {
	keyType := cfg.Key
	if strings.HasPrefix(keyType, "header:") {
		keyType = strings.TrimSpace(strings.TrimPrefix(keyType, "header:"))
	}
	return &RateLimiter{
		limiter:  ratelimit.New(cfg.RequestsPerSecond, cfg.Burst),
		keyType:  keyType,
		resolver: resolver,
		exempt:   append([]string(nil), cfg.ExemptPaths...),
		metrics:  m,
	}
}

// Middleware enforces the limit.
func (r *RateLimiter) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			for _, prefix := range r.exempt {
				if strings.HasPrefix(req.URL.Path, prefix) {
					next.ServeHTTP(w, req)
					return
				}
			}

			key := r.key(req)
			ok, wait := r.limiter.Allow(key)
			if !ok {
				if r.metrics != nil {
					r.metrics.limited.With(r.label()).Inc()
				}
				w.Header().Set("Retry-After", strconv.Itoa(int(wait.Round(time.Second)/time.Second)+1))
				writeProblem(w, http.StatusTooManyRequests, "rate_limited",
					"request rate exceeded for this client", logging.RequestID(req.Context()))
				return
			}
			next.ServeHTTP(w, req)
		})
	}
}

// Run sweeps idle buckets until ctx ends. Without it a gateway that sees many
// distinct clients keeps a bucket per client for the process lifetime.
func (r *RateLimiter) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.limiter.Sweep()
			if r.metrics != nil {
				_, _, evicted := r.limiter.Stats()
				r.metrics.evictions.With().Add(float64(evicted))
			}
		}
	}
}

// key derives the bucket identity.
func (r *RateLimiter) key(req *http.Request) string {
	if r.keyType != "" && r.keyType != "ip" {
		if v := req.Header.Get(r.keyType); v != "" {
			return "h:" + v
		}
	}
	ip, _ := r.resolver.ClientIP(req.RemoteAddr, req.Header)
	return "ip:" + ip
}

func (r *RateLimiter) label() string {
	if r.keyType == "" || r.keyType == "ip" {
		return "ip"
	}
	return "header"
}

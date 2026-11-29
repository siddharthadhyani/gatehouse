// Package config defines the on-disk configuration of the gateway and the
// rules that keep it safe to load at runtime.
//
// The schema is deliberately boring: plain JSON, no includes, no environment
// interpolation. Anything that can change behaviour of a production proxy
// should be visible in one file that can be reviewed and diffed.
package config

import "time"

// Strategy selects how the balancer picks an upstream.
type Strategy string

const (
	// StrategyRoundRobin walks the healthy upstream list in order. Cheap and
	// predictable when request costs are uniform.
	StrategyRoundRobin Strategy = "round_robin"
	// StrategyLeastConn picks the healthy upstream with the fewest in-flight
	// requests. Better when backend latency varies.
	StrategyLeastConn Strategy = "least_conn"
)

// Config is the root document.
type Config struct {
	// Listen is the address the public listener binds to, e.g. ":8080".
	Listen string `json:"listen"`
	// AdminListen is the address of the private listener that serves
	// health probes for the gateway itself and operator endpoints.
	AdminListen string `json:"admin_listen"`

	Server    Server    `json:"server"`
	Routing   Routing   `json:"routing"`
	Metrics   Metrics   `json:"metrics"`
	RateLimit RateLimit `json:"rate_limit"`
	Breaker   Breaker   `json:"breaker"`
	Health    Health    `json:"health"`
	Log       Log       `json:"log"`

	Backends []Backend `json:"backends"`
}

// Server holds transport-level tunables.
type Server struct {
	// ShutdownGraceSeconds is how long in-flight requests may finish after
	// SIGTERM before the listener is torn down.
	ShutdownGraceSeconds int `json:"shutdown_grace_seconds"`
	// ReadHeaderTimeoutSeconds protects against slowloris style clients that
	// open a socket and dribble headers.
	ReadHeaderTimeoutSeconds int `json:"read_header_timeout_seconds"`
	// IdleTimeoutSeconds bounds keep-alive connection reuse.
	IdleTimeoutSeconds int `json:"idle_timeout_seconds"`
	// MaxHeaderBytes caps request header size.
	MaxHeaderBytes int `json:"max_header_bytes"`
	// TrustedProxies lists CIDRs whose X-Forwarded-For entries are believed.
	// Anything outside this list has its forwarded headers ignored, so a
	// client cannot spoof its own address.
	TrustedProxies []string `json:"trusted_proxies"`
}

// Routing holds request-level policy.
type Routing struct {
	Strategy Strategy `json:"strategy"`
	// MaxRetries is the number of *additional* attempts after the first one.
	MaxRetries int `json:"max_retries"`
	// AttemptTimeoutMillis bounds a single upstream attempt.
	AttemptTimeoutMillis int `json:"attempt_timeout_ms"`
	// BackendTimeoutMillis bounds the whole request across all attempts,
	// including retries. Must be >= AttemptTimeoutMillis when retries > 0.
	BackendTimeoutMillis int `json:"backend_timeout_ms"`
	// RetryOnStatus lists status codes that are safe to retry on a different
	// upstream, e.g. 502 and 503.
	RetryOnStatus []int `json:"retry_on_status"`
}

// Metrics toggles the Prometheus exposition endpoint.
type Metrics struct {
	Enabled bool `json:"enabled"`
	// Path is served on the admin listener.
	Path string `json:"path"`
}

// RateLimit configures the per-client token bucket.
type RateLimit struct {
	Enabled bool `json:"enabled"`
	// RequestsPerSecond is the sustained refill rate per client key.
	RequestsPerSecond float64 `json:"requests_per_second"`
	// Burst is bucket capacity, i.e. how far a client may spike ahead of the
	// sustained rate.
	Burst int `json:"burst"`
	// Key controls the bucket identity: "ip" or "header:X-Api-Key".
	Key string `json:"key"`
	// ExemptPaths are matched by exact prefix and always allowed.
	ExemptPaths []string `json:"exempt_paths"`
}

// Breaker configures the per-upstream circuit breaker.
type Breaker struct {
	Enabled bool `json:"enabled"`
	// FailureThreshold consecutive failures opens the circuit.
	FailureThreshold int `json:"failure_threshold"`
	// OpenForMillis is how long the circuit stays open before a trial.
	OpenForMillis int `json:"open_for_ms"`
	// HalfOpenPermits is how many trial requests are allowed through while
	// probing a recovering upstream.
	HalfOpenPermits int `json:"half_open_permits"`
}

// Health configures active upstream probing.
type Health struct {
	Enabled bool `json:"enabled"`
	// IntervalMillis is the probe period.
	IntervalMillis int `json:"interval_ms"`
	// TimeoutMillis bounds a single probe.
	TimeoutMillis int `json:"timeout_ms"`
	// HealthyThreshold is the number of consecutive successes required to
	// re-admit an upstream.
	HealthyThreshold int `json:"healthy_threshold"`
	// UnhealthyThreshold is the number of consecutive failures required to
	// eject an upstream.
	UnhealthyThreshold int `json:"unhealthy_threshold"`
}

// Log configures the structured access log.
type Log struct {
	// Level is one of debug, info, warn, error.
	Level string `json:"level"`
	// Format is "json" or "text".
	Format string `json:"format"`
}

// Backend is one upstream service instance.
type Backend struct {
	// Name is a stable identifier used in metrics and logs.
	Name string `json:"name"`
	// URL is the scheme and authority of the upstream, e.g.
	// "http://127.0.0.1:9001".
	URL string `json:"url"`
	// Weight biases load balancing; zero means 1.
	Weight int `json:"weight"`
	// HealthPath overrides "/healthz" for active probes.
	HealthPath string `json:"health_path"`
}

// Duration helpers keep call sites free of int-to-time casts sprinkled
// everywhere. All of them assume defaults have been applied.

func (s Server) ShutdownGrace() time.Duration {
	return time.Duration(s.ShutdownGraceSeconds) * time.Second
}

func (s Server) ReadHeaderTimeout() time.Duration {
	return time.Duration(s.ReadHeaderTimeoutSeconds) * time.Second
}

func (s Server) IdleTimeout() time.Duration {
	return time.Duration(s.IdleTimeoutSeconds) * time.Second
}

func (r Routing) AttemptTimeout() time.Duration {
	return time.Duration(r.AttemptTimeoutMillis) * time.Millisecond
}

func (r Routing) BackendTimeout() time.Duration {
	return time.Duration(r.BackendTimeoutMillis) * time.Millisecond
}

func (b Breaker) OpenFor() time.Duration {
	return time.Duration(b.OpenForMillis) * time.Millisecond
}

func (h Health) Interval() time.Duration {
	return time.Duration(h.IntervalMillis) * time.Millisecond
}

func (h Health) Timeout() time.Duration {
	return time.Duration(h.TimeoutMillis) * time.Millisecond
}

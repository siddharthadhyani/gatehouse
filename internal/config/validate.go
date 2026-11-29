package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Validation limits. These are not arbitrary politeness: each one exists to
// stop a configuration that would either fail to start, hang under load, or
// quietly weaken a protection.
const (
	maxHeaderBytesMax = 1 << 20
	maxRetriesMax     = 10
	maxBackends       = 512
)

// Validate returns every problem found, joined, instead of failing on the
// first one. Fixing a config should not be a game of whack-a-mole.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	if strings.TrimSpace(c.Listen) == "" {
		add("listen must be set")
	}
	if strings.TrimSpace(c.AdminListen) == "" {
		add("admin_listen must be set")
	}
	if c.Listen != "" && c.Listen == c.AdminListen {
		add("listen and admin_listen must differ so operator endpoints are not publicly reachable")
	}

	// server
	if c.Server.ShutdownGraceSeconds <= 0 {
		add("server.shutdown_grace_seconds must be > 0")
	}
	if c.Server.ReadHeaderTimeoutSeconds <= 0 {
		add("server.read_header_timeout_seconds must be > 0 (slowloris protection)")
	}
	if c.Server.IdleTimeoutSeconds <= 0 {
		add("server.idle_timeout_seconds must be > 0")
	}
	if c.Server.MaxHeaderBytes < 4096 || c.Server.MaxHeaderBytes > maxHeaderBytesMax {
		add("server.max_header_bytes must be within [4096, %d]", maxHeaderBytesMax)
	}
	for _, cidr := range c.Server.TrustedProxies {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			if net.ParseIP(cidr) == nil {
				add("server.trusted_proxies: %q is neither an IP nor a CIDR", cidr)
			}
		}
	}

	// routing
	switch c.Routing.Strategy {
	case StrategyRoundRobin, StrategyLeastConn:
	default:
		add("routing.strategy %q must be one of %q, %q", c.Routing.Strategy, StrategyRoundRobin, StrategyLeastConn)
	}
	if c.Routing.MaxRetries < 0 || c.Routing.MaxRetries > maxRetriesMax {
		add("routing.max_retries must be within [0, %d]", maxRetriesMax)
	}
	if c.Routing.AttemptTimeoutMillis < 10 {
		add("routing.attempt_timeout_ms must be >= 10")
	}
	if c.Routing.BackendTimeoutMillis < c.Routing.AttemptTimeoutMillis {
		add("routing.backend_timeout_ms (%d) must be >= routing.attempt_timeout_ms (%d), otherwise retries can never run",
			c.Routing.BackendTimeoutMillis, c.Routing.AttemptTimeoutMillis)
	}
	for _, code := range c.Routing.RetryOnStatus {
		if code < 100 || code > 599 {
			add("routing.retry_on_status: %d is not an HTTP status code", code)
			continue
		}
		if code < 500 {
			add("routing.retry_on_status: %d is not safe to retry blindly; only 5xx is accepted", code)
		}
	}

	// metrics
	if c.Metrics.Enabled && !strings.HasPrefix(c.Metrics.Path, "/") {
		add("metrics.path must start with /")
	}

	// rate limit
	if c.RateLimit.Enabled {
		if c.RateLimit.RequestsPerSecond <= 0 {
			add("rate_limit.requests_per_second must be > 0 when enabled")
		}
		if c.RateLimit.Burst < 1 {
			add("rate_limit.burst must be >= 1 when enabled")
		}
		if !validRateLimitKey(c.RateLimit.Key) {
			add("rate_limit.key %q must be \"ip\" or \"header:<Name>\"", c.RateLimit.Key)
		}
	}

	// breaker
	if c.Breaker.Enabled {
		if c.Breaker.FailureThreshold < 1 {
			add("breaker.failure_threshold must be >= 1 when enabled")
		}
		if c.Breaker.OpenForMillis < 10 {
			add("breaker.open_for_ms must be >= 10 when enabled")
		}
		if c.Breaker.HalfOpenPermits < 1 {
			add("breaker.half_open_permits must be >= 1 when enabled")
		}
	}

	// health
	if c.Health.Enabled {
		if c.Health.IntervalMillis < 50 {
			add("health.interval_ms must be >= 50 when enabled")
		}
		if c.Health.TimeoutMillis < 10 {
			add("health.timeout_ms must be >= 10 when enabled")
		}
		if c.Health.TimeoutMillis > c.Health.IntervalMillis {
			add("health.timeout_ms (%d) must be <= health.interval_ms (%d)", c.Health.TimeoutMillis, c.Health.IntervalMillis)
		}
		if c.Health.HealthyThreshold < 1 || c.Health.UnhealthyThreshold < 1 {
			add("health thresholds must be >= 1")
		}
	}

	// log
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		add("log.level %q must be one of debug, info, warn, error", c.Log.Level)
	}
	switch c.Log.Format {
	case "json", "text":
	default:
		add("log.format %q must be json or text", c.Log.Format)
	}

	errs = append(errs, c.validateBackends()...)
	return errors.Join(errs...)
}

func (c Config) validateBackends() []error {
	var errs []error
	if len(c.Backends) == 0 {
		return []error{errors.New("backends: at least one upstream is required")}
	}
	if len(c.Backends) > maxBackends {
		return []error{fmt.Errorf("backends: at most %d upstreams are supported", maxBackends)}
	}
	seen := make(map[string]bool, len(c.Backends))
	for i, b := range c.Backends {
		where := fmt.Sprintf("backends[%d]", i)
		if strings.TrimSpace(b.Name) == "" {
			errs = append(errs, fmt.Errorf("%s: name must be set", where))
		} else if seen[b.Name] {
			errs = append(errs, fmt.Errorf("%s: duplicate name %q", where, b.Name))
		}
		seen[b.Name] = true

		u, err := url.Parse(b.URL)
		if err != nil {
			// "127.0.0.1:9001" is the mistake people actually make; the raw
			// url.Parse error for it is about path segments and helps nobody.
			if !strings.Contains(b.URL, "://") {
				errs = append(errs, fmt.Errorf("%s: url %q must use http or https (the scheme is missing)", where, b.URL))
			} else {
				errs = append(errs, fmt.Errorf("%s: url %q is invalid: %w", where, b.URL, err))
			}
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			errs = append(errs, fmt.Errorf("%s: url %q must use http or https", where, b.URL))
		}
		if u.Host == "" {
			errs = append(errs, fmt.Errorf("%s: url %q is missing a host", where, b.URL))
		}
		if u.RawQuery != "" || strings.HasSuffix(b.URL, "/") {
			errs = append(errs, fmt.Errorf("%s: url %q must not carry a query or trailing slash; paths are preserved from the request", where, b.URL))
		}
		if b.Weight < 0 {
			errs = append(errs, fmt.Errorf("%s: weight must be >= 0", where))
		}
		if b.HealthPath != "" && !strings.HasPrefix(b.HealthPath, "/") {
			errs = append(errs, fmt.Errorf("%s: health_path must start with /", where))
		}
	}
	return errs
}

func validRateLimitKey(key string) bool {
	if key == "ip" {
		return true
	}
	name, ok := strings.CutPrefix(key, "header:")
	return ok && strings.TrimSpace(name) != ""
}

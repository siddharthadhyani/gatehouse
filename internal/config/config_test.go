package config

import (
	"strings"
	"testing"
	"time"
)

const minimalDoc = `{
  "listen": ":8080",
  "admin_listen": "127.0.0.1:9090",
  "backends": [{"name": "primary", "url": "http://127.0.0.1:9001"}]
}`

func TestParseAppliesDefaults(t *testing.T) {
	cfg, err := Parse([]byte(minimalDoc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// The document only sets addresses and one backend; everything else must
	// arrive from Defaults(), not as a zero value.
	if got, want := cfg.Server.ShutdownGrace(), 15*time.Second; got != want {
		t.Errorf("shutdown grace = %v, want %v", got, want)
	}
	if got, want := cfg.Routing.Strategy, StrategyRoundRobin; got != want {
		t.Errorf("strategy = %q, want %q", got, want)
	}
	if got, want := cfg.Routing.BackendTimeout(), 10*time.Second; got != want {
		t.Errorf("backend timeout = %v, want %v", got, want)
	}
	if !cfg.Metrics.Enabled || cfg.Metrics.Path != "/metrics" {
		t.Errorf("metrics defaults not applied: %+v", cfg.Metrics)
	}
	if cfg.Breaker.FailureThreshold == 0 {
		t.Error("breaker failure threshold is zero; defaults were not applied")
	}
	if cfg.Health.IntervalMillis == 0 {
		t.Error("health interval is zero; defaults were not applied")
	}
	if cfg.Log.Level != "info" || cfg.Log.Format != "json" {
		t.Errorf("log defaults not applied: %+v", cfg.Log)
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{
			name: "unknown field catches typos",
			doc:  `{"listen_addr": ":8080", "backends": [{"name": "a", "url": "http://127.0.0.1:9001"}]}`,
			want: "unknown field",
		},
		{
			name: "trailing document",
			doc:  minimalDoc + `{"listen": ":8081"}`,
			want: "trailing data",
		},
		{
			name: "no backends",
			doc:  `{"listen": ":8080"}`,
			want: "at least one upstream",
		},
		{
			name: "public and admin share an address",
			doc:  `{"listen": ":8080", "admin_listen": ":8080", "backends": [{"name": "a", "url": "http://127.0.0.1:9001"}]}`,
			want: "must differ",
		},
		{
			name: "unknown strategy",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}], "routing": {"strategy": "magic"}}`,
			want: "routing.strategy",
		},
		{
			name: "retries can never run",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}], "routing": {"max_retries": 2, "attempt_timeout_ms": 5000, "backend_timeout_ms": 1000}}`,
			want: "must be >= routing.attempt_timeout_ms",
		},
		{
			name: "retry on client error duplicates side effects",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}], "routing": {"retry_on_status": [429]}}`,
			want: "not safe to retry",
		},
		{
			name: "duplicate backend names",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}, {"name": "a", "url": "http://127.0.0.1:9002"}]}`,
			want: "duplicate name",
		},
		{
			name: "backend without scheme",
			doc:  `{"backends": [{"name": "a", "url": "127.0.0.1:9001"}]}`,
			want: "must use http or https",
		},
		{
			name: "backend with trailing slash loses path joins",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001/"}]}`,
			want: "trailing slash",
		},
		{
			name: "health probe budget exceeds interval",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}], "health": {"interval_ms": 100, "timeout_ms": 500}}`,
			want: "health.timeout_ms",
		},
		{
			name: "rate limit key is not addressable",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}], "rate_limit": {"enabled": true, "key": "cookie"}}`,
			want: "rate_limit.key",
		},
		{
			name: "unparseable trusted proxy",
			doc:  `{"backends": [{"name": "a", "url": "http://127.0.0.1:9001"}], "server": {"trusted_proxies": ["not-a-network"]}}`,
			want: "neither an IP nor a CIDR",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil {
				t.Fatalf("expected an error containing %q, got none", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestValidateReportsAllProblems(t *testing.T) {
	cfg := Defaults()
	cfg.Listen = ""
	cfg.Server.ReadHeaderTimeoutSeconds = 0
	cfg.Log.Level = "loud"

	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation errors")
	}
	// One pass should surface every independent problem.
	for _, want := range []string{"listen must be set", "read_header_timeout_seconds", "log.level", "at least one upstream"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("joined error is missing %q; got:\n%v", want, err)
		}
	}
}

func TestDefaultsValidWithOneBackend(t *testing.T) {
	cfg := Defaults()
	cfg.Backends = []Backend{{Name: "a", URL: "http://127.0.0.1:9001"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("shipped defaults must be valid: %v", err)
	}
}

func TestRateLimitKey(t *testing.T) {
	for key, want := range map[string]bool{
		"ip":               true,
		"header:X-Api-Key": true,
		"header: ":         false,
		"header:":          false,
		"cookie":           false,
		"":                 false,
	} {
		if got := validRateLimitKey(key); got != want {
			t.Errorf("validRateLimitKey(%q) = %v, want %v", key, got, want)
		}
	}
}

package config

// Defaults is the baseline configuration. Parsing starts from this value and
// overlays the document, so an omitted field is never a zero value that
// silently disables a safety limit.
func Defaults() Config {
	return Config{
		Listen:      ":8080",
		AdminListen: "127.0.0.1:9090",
		Server: Server{
			ShutdownGraceSeconds:     15,
			ReadHeaderTimeoutSeconds: 10,
			IdleTimeoutSeconds:       60,
			MaxHeaderBytes:           1 << 20,
		},
		Routing: Routing{
			Strategy:             StrategyRoundRobin,
			MaxRetries:           0,
			AttemptTimeoutMillis: 5000,
			BackendTimeoutMillis: 10000,
			RetryOnStatus:        []int{502, 503},
		},
		Metrics: Metrics{
			Enabled: true,
			Path:    "/metrics",
		},
		RateLimit: RateLimit{
			Enabled:           false,
			RequestsPerSecond: 10,
			Burst:             20,
			Key:               "ip",
			ExemptPaths:       []string{"/healthz", "/-/"},
		},
		Breaker: Breaker{
			Enabled:          true,
			FailureThreshold: 5,
			OpenForMillis:    5000,
			HalfOpenPermits:  1,
		},
		Health: Health{
			Enabled:            true,
			IntervalMillis:     2000,
			TimeoutMillis:      1000,
			HealthyThreshold:   2,
			UnhealthyThreshold: 3,
		},
		Log: Log{
			Level:  "info",
			Format: "json",
		},
	}
}

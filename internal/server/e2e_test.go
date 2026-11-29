package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/config"
)

// freePort reserves an ephemeral port and releases it for the server to bind.
// A tiny race is unavoidable without passing listeners in, and a collision
// shows up as a failed listen rather than a flaky assertion.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := l.Addr().(*net.TCPAddr)
	_ = l.Close()
	return fmt.Sprintf("127.0.0.1:%d", addr.Port)
}

// TestEndToEndLifecycle exercises the real listeners over TCP: request
// forwarding, health-driven ejection of a dead backend, the admin surface, and
// a shutdown that returns rather than hanging.
func TestEndToEndLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end test binds real sockets")
	}

	var healthyHits atomic.Int64
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyHits.Add(1)
		fmt.Fprintf(w, "backend saw %s %s", r.Method, r.URL.Path)
	}))
	defer backendSrv.Close()

	deadPort := freePort(t) // reserved and released: nothing listens there

	cfg := config.Defaults()
	cfg.Listen = freePort(t)
	cfg.AdminListen = freePort(t)
	cfg.Health.Enabled = true
	cfg.Health.IntervalMillis = 50
	cfg.Health.TimeoutMillis = 40
	cfg.Health.UnhealthyThreshold = 1
	cfg.Health.HealthyThreshold = 1
	cfg.Routing.MaxRetries = 1
	cfg.Routing.AttemptTimeoutMillis = 500
	cfg.Routing.BackendTimeoutMillis = 2000
	cfg.Backends = []config.Backend{
		{Name: "dead", URL: "http://" + deadPort},
		{Name: "live", URL: backendSrv.URL},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config: %v", err)
	}

	srv, err := New(Options{Config: cfg, Logger: slog.New(slog.DiscardHandler), Version: "e2e"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()

	client := &http.Client{Timeout: 3 * time.Second}
	base := "http://" + cfg.Listen
	admin := "http://" + cfg.AdminListen

	waitFor(t, 5*time.Second, func() error {
		resp, err := client.Get(admin + "/readyz")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("readyz = %d", resp.StatusCode)
		}
		return nil
	})

	// Ten requests must all succeed even though one backend is dead: retries
	// cover the first attempts and health checks eject it shortly after.
	for i := 0; i < 10; i++ {
		resp, err := client.Get(base + "/v1/ping")
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d body=%q", i, resp.StatusCode, body)
		}
		if !strings.Contains(string(body), "backend saw GET /v1/ping") {
			t.Fatalf("request %d reached an unexpected body: %q", i, body)
		}
	}

	// Health probes run every 30ms with a threshold of one failure, so the
	// dead backend must be ejected by now.
	waitFor(t, 3*time.Second, func() error {
		resp, err := client.Get(admin + "/status")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var st Status
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			return err
		}
		if st.Healthy != 1 {
			return fmt.Errorf("healthy backends = %d, want 1", st.Healthy)
		}
		for _, u := range st.Upstreams {
			if u.Name == "dead" && u.Healthy {
				return fmt.Errorf("dead backend is still healthy")
			}
		}
		return nil
	})

	resp, err := client.Get(admin + "/metrics")
	if err != nil {
		t.Fatalf("metrics: %v", err)
	}
	metricsBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{
		"gatehouse_http_requests_total",
		"gatehouse_upstream_attempts_total",
		"gatehouse_http_request_duration_seconds",
	} {
		if !strings.Contains(string(metricsBody), want) {
			t.Errorf("metrics missing %q", want)
		}
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run returned an error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown did not complete within the grace period")
	}
}

func waitFor(t *testing.T, timeout time.Duration, check func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		if last = check(); last == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v: %v", timeout, last)
}

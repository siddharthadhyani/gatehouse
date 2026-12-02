package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siddharthadhyani/gatehouse/internal/config"
)

func testConfig(t *testing.T, mutate func(*config.Config)) config.Config {
	t.Helper()
	cfg := config.Defaults()
	cfg.Listen = ":18080"
	cfg.AdminListen = "127.0.0.1:19090"
	cfg.Backends = []config.Backend{{Name: "a", URL: "http://127.0.0.1:9001"}}
	if mutate != nil {
		mutate(&cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("test config is invalid: %v", err)
	}
	return cfg
}

func newTestServer(t *testing.T, cfg config.Config, path string) *Server {
	t.Helper()
	// Discard by default; individual tests supply their own logger.
	logger := slog.New(slog.DiscardHandler)
	srv, err := New(Options{Config: cfg, ConfigPath: path, Logger: logger, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestRequestIDAdoptsWellFormedAndReplacesInvalid(t *testing.T) {
	cfg := testConfig(t, nil)
	srv := newTestServer(t, cfg, "")

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-Id", "abc-123_ok")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "abc-123_ok" {
		t.Fatalf("well-formed request id = %q, want it echoed", got)
	}

	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-Id", "bad id with spaces\ninjection")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	got := rec.Header().Get("X-Request-Id")
	if got == "" || strings.ContainsAny(got, " \n") {
		t.Fatalf("invalid request id was not replaced: %q", got)
	}
	if got == "bad id with spaces\ninjection" {
		t.Fatal("hostile request id was echoed back")
	}
}

func TestRecoverTurnsPanicIntoJSON500(t *testing.T) {
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}), Recover(slog.New(slog.DiscardHandler)), RequestID)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type = %q", ct)
	}
	if strings.Contains(rec.Body.String(), "boom") {
		t.Fatal("panic value leaked to the client")
	}
}

func TestAccessLogRecordsOutcome(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("short and stout"))
	}), RequestID, AccessLog(logger))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/brew", nil))

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatalf("access log is not one JSON object: %v (%q)", err, buf.String())
	}
	if line["status"] != float64(http.StatusTeapot) {
		t.Fatalf("status = %v, want 418", line["status"])
	}
	if line["bytes"] != float64(len("short and stout")) {
		t.Fatalf("bytes = %v", line["bytes"])
	}
	if line["path"] != "/brew" || line["method"] != "GET" {
		t.Fatalf("unexpected line: %v", line)
	}
	if id, _ := line["request_id"].(string); id == "" {
		t.Fatal("access log line has no request id")
	}
}

func TestRateLimiterRejectsAndExempts(t *testing.T) {
	cfg := testConfig(t, func(c *config.Config) {
		c.RateLimit.Enabled = true
		c.RateLimit.RequestsPerSecond = 0.001
		c.RateLimit.Burst = 1
		c.RateLimit.ExemptPaths = []string{"/healthz"}
	})
	srv := newTestServer(t, cfg, "")

	call := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}

	// The upstream is dead, so the first request reaches the proxy and 502s;
	// the second is rejected by the limiter before it gets there.
	first := call("/api")
	if first.Code != http.StatusBadGateway {
		t.Fatalf("first status = %d, want 502 from the proxy", first.Code)
	}
	second := call("/api")
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.Code)
	}
	if second.Header().Get("Retry-After") == "" {
		t.Fatal("429 must advertise Retry-After")
	}
	if got := srv.metrics.limited.With("ip").Value(); got != 1 {
		t.Fatalf("rate-limit counter = %v, want 1 (only the rejected request)", got)
	}

	for i := 0; i < 3; i++ {
		if rec := call("/healthz/extra"); rec.Code == http.StatusTooManyRequests {
			t.Fatal("exempt path must not be rate limited")
		}
	}
}

func TestAdminLivenessReadinessAndStatus(t *testing.T) {
	cfg := testConfig(t, nil)
	srv := newTestServer(t, cfg, "")
	h := srv.AdminHandler()

	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}

	if rec := get("/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", rec.Code)
	}
	if rec := get("/readyz"); rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d, want 200 with one healthy upstream", rec.Code)
	}

	rec := get("/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Backends != 1 || st.Healthy != 1 || len(st.Upstreams) != 1 {
		t.Fatalf("unexpected status document: %+v", st)
	}
	if st.Upstreams[0].Breaker != "closed" {
		t.Fatalf("breaker state = %q", st.Upstreams[0].Breaker)
	}
}

func TestAdminMetricsExposesCounters(t *testing.T) {
	cfg := testConfig(t, nil)
	srv := newTestServer(t, cfg, "")

	// One forwarded request, which fails because the backend is not running.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api", nil))

	rec = httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()

	if !strings.Contains(body, "gatehouse_http_requests_total") {
		t.Fatalf("metrics body missing request counter:\n%s", body)
	}
	if !strings.Contains(body, `gatehouse_upstream_attempts_total{backend="a",outcome="transport_error"} 1`) {
		t.Fatalf("metrics body missing attempt counter:\n%s", body)
	}
}

func TestReloadSwapsBackendsAndRejectsListenerChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gatehouse.json")

	cfg := testConfig(t, nil)
	write := func(c config.Config) {
		t.Helper()
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}
	write(cfg)
	srv := newTestServer(t, cfg, path)

	next := testConfig(t, func(c *config.Config) {
		c.Backends = []config.Backend{
			{Name: "a", URL: "http://127.0.0.1:9001"},
			{Name: "b", URL: "http://127.0.0.1:9002"},
		}
	})
	write(next)
	if err := srv.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := len(srv.snapshot().Upstreams); got != 2 {
		t.Fatalf("upstreams after reload = %d, want 2", got)
	}

	moved := testConfig(t, func(c *config.Config) { c.Listen = ":19999" })
	write(moved)
	if err := srv.Reload(); err == nil {
		t.Fatal("reload must refuse to rebind a listener")
	} else if !strings.Contains(err.Error(), "restart required") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Drop the backends after validation so the file on disk is the invalid
	// part, which is exactly what a bad deploy looks like.
	broken := testConfig(t, nil)
	broken.Backends = nil
	data, _ := json.Marshal(broken)
	_ = os.WriteFile(path, data, 0o600)
	if err := srv.Reload(); err == nil {
		t.Fatal("reload must reject an invalid document and keep the running config")
	}
	if got := len(srv.snapshot().Upstreams); got != 2 {
		t.Fatalf("a failed reload changed the fleet: %d upstreams", got)
	}
}

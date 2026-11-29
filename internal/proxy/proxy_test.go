package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/breaker"
	"github.com/siddharthadhyani/gatehouse/internal/config"
)

type recordingObserver struct {
	mu       sync.Mutex
	retries  []string
	attempts []string
}

func (o *recordingObserver) Attempt(upstream, method string, status int, err error, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.attempts = append(o.attempts, upstream)
}

func (o *recordingObserver) Retry(reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.retries = append(o.retries, reason)
}

func (o *recordingObserver) retryReasons() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.retries...)
}

func routing(maxRetries int) config.Routing {
	r := config.Defaults().Routing
	r.MaxRetries = maxRetries
	r.AttemptTimeoutMillis = 300
	r.BackendTimeoutMillis = 2000
	return r
}

func backend(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func upstreamFor(t *testing.T, name, rawURL string) *Upstream {
	t.Helper()
	u, err := NewUpstream(name, rawURL, 1, http.DefaultTransport)
	if err != nil {
		t.Fatalf("NewUpstream(%q): %v", rawURL, err)
	}
	return u
}

func newTestProxy(t *testing.T, ups []*Upstream, rt config.Routing, obs Observer) *Proxy {
	t.Helper()
	return New(Options{
		Routing:  rt,
		Balancer: NewBalancer(ups, rt.Strategy),
		Observer: obs,
	})
}

func TestForwardsRequestAndStampsForwardedHeaders(t *testing.T) {
	var got struct {
		Method string
		Path   string
		Query  string
		Body   string
		XFF    string
		RealIP string
		Proto  string
		Via    string
	}
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got.Method = r.Method
		got.Path = r.URL.Path
		got.Query = r.URL.RawQuery
		got.Body = string(body)
		got.XFF = r.Header.Get("X-Forwarded-For")
		got.RealIP = r.Header.Get("X-Real-IP")
		got.Proto = r.Header.Get("X-Forwarded-Proto")
		w.Header().Set("X-Upstream", "primary")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	p := newTestProxy(t, []*Upstream{upstreamFor(t, "primary", be.URL)}, routing(0), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/items?page=2", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Upstream"); got != "primary" {
		t.Fatalf("upstream response header lost: %q", got)
	}
	if resp.Header.Get("Via") == "" {
		t.Fatal("gateway must stamp a Via header")
	}
	if got.Method != http.MethodPost || got.Path != "/v1/items" || got.Query != "page=2" {
		t.Fatalf("forwarded %s %s?%s", got.Method, got.Path, got.Query)
	}
	if got.Body != `{"name":"x"}` {
		t.Fatalf("body = %q", got.Body)
	}
	if got.XFF != "127.0.0.1" || got.RealIP != "127.0.0.1" {
		t.Fatalf("XFF=%q X-Real-IP=%q, want the socket peer", got.XFF, got.RealIP)
	}
	if got.Proto != "http" {
		t.Fatalf("X-Forwarded-Proto = %q", got.Proto)
	}
}

func TestStripsHopByHopResponseHeaders(t *testing.T) {
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Keep-Alive", "timeout=99")
		w.Header().Set("X-End-To-End", "kept")
		w.WriteHeader(http.StatusOK)
	})
	p := newTestProxy(t, []*Upstream{upstreamFor(t, "a", be.URL)}, routing(0), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	resp, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Keep-Alive"); got != "" {
		t.Fatalf("hop-by-hop response header forwarded: %q", got)
	}
	if got := resp.Header.Get("X-End-To-End"); got != "kept" {
		t.Fatalf("end-to-end header dropped: %q", got)
	}
}

func TestRetriesConnectionFailureOnAnotherUpstream(t *testing.T) {
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("second"))
	})
	// 127.0.0.1:1 refuses immediately, which is the most common real failure.
	dead := upstreamFor(t, "dead", "http://127.0.0.1:1")
	live := upstreamFor(t, "live", be.URL)
	obs := &recordingObserver{}

	p := newTestProxy(t, []*Upstream{dead, live}, routing(1), obs)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	resp, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK || string(body) != "second" {
		t.Fatalf("status=%d body=%q, want 200 from the live upstream", resp.StatusCode, body)
	}
	if reasons := obs.retryReasons(); len(reasons) != 1 || reasons[0] != "idempotent" {
		t.Fatalf("retry reasons = %v, want one idempotent retry", reasons)
	}
}

func TestRetriesRetryableStatusForGet(t *testing.T) {
	var hits int
	flaky := backend(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusBadGateway)
	})
	healthy := backend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	p := newTestProxy(t, []*Upstream{upstreamFor(t, "flaky", flaky.URL), upstreamFor(t, "healthy", healthy.URL)}, routing(1), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	resp, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("status=%d body=%q, want a retry onto the healthy upstream", resp.StatusCode, body)
	}
	if hits != 1 {
		t.Fatalf("flaky upstream received %d requests, want 1", hits)
	}
}

func TestDoesNotRetryNonIdempotentPost(t *testing.T) {
	var hits int
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	p := newTestProxy(t, []*Upstream{upstreamFor(t, "a", be.URL), upstreamFor(t, "b", be.URL)}, routing(2), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	resp, err := http.Post(gw.URL+"/charge", "application/json", strings.NewReader(`{"amount":10}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 passed through untouched", resp.StatusCode)
	}
	if hits != 1 {
		t.Fatalf("upstream saw %d POSTs; a non-idempotent request must not be replayed", hits)
	}
}

func TestIdempotencyKeyAllowsPostReplayWithBody(t *testing.T) {
	var firstBody, secondBody string
	failing := backend(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		firstBody = string(b)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	ok := backend(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		secondBody = string(b)
		_, _ = w.Write([]byte("charged once"))
	})
	p := newTestProxy(t, []*Upstream{upstreamFor(t, "a", failing.URL), upstreamFor(t, "b", ok.URL)}, routing(1), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/charge", strings.NewReader(`{"amount":10}`))
	req.Header.Set("Idempotency-Key", "key-123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if firstBody != `{"amount":10}` || secondBody != `{"amount":10}` {
		t.Fatalf("body was not replayed intact: first=%q second=%q", firstBody, secondBody)
	}
}

func TestLargeBodyIsNotBufferedForReplay(t *testing.T) {
	var hits int
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	p := newTestProxy(t, []*Upstream{upstreamFor(t, "a", be.URL)}, routing(2), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	big := bytes.Repeat([]byte("x"), int(maxReplayBody)+1024)
	req, _ := http.NewRequest(http.MethodPut, gw.URL+"/upload", bytes.NewReader(big))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if hits != 1 {
		t.Fatalf("upstream saw %d attempts; an oversized body must not be retried", hits)
	}
}

func TestBreakerRejectsWithoutTouchingUpstream(t *testing.T) {
	var hits int
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	})
	up := upstreamFor(t, "a", be.URL)
	up.Breaker = breaker.New(breaker.Options{FailureThreshold: 1, OpenFor: time.Minute, HalfOpenPermits: 1})

	p := newTestProxy(t, []*Upstream{up}, routing(0), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	first, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	first.Body.Close()
	if first.StatusCode != http.StatusInternalServerError {
		t.Fatalf("first status = %d, want 500 from upstream", first.StatusCode)
	}

	second, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer second.Body.Close()
	if second.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d, want 503 from an open circuit", second.StatusCode)
	}
	if hits != 1 {
		t.Fatalf("upstream saw %d requests; an open circuit must not forward", hits)
	}
}

func TestUpstreamTimeoutBecomesGatewayTimeout(t *testing.T) {
	release := make(chan struct{})
	be := backend(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)

	rt := routing(0)
	rt.AttemptTimeoutMillis = 30
	rt.BackendTimeoutMillis = 500

	p := newTestProxy(t, []*Upstream{upstreamFor(t, "slow", be.URL)}, rt, nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	resp, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", resp.StatusCode)
	}
	var problem struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Error.Code != "upstream_timeout" {
		t.Fatalf("error code = %q, want upstream_timeout", problem.Error.Code)
	}
}

func TestNoHealthyUpstreamReturns503(t *testing.T) {
	up := upstreamFor(t, "a", "http://127.0.0.1:1")
	up.SetHealthy(false)
	p := newTestProxy(t, []*Upstream{up}, routing(1), nil)
	gw := backend(t, p.ServeHTTP)
	defer gw.Close()

	resp, err := http.Get(gw.URL + "/")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("503 should carry Retry-After")
	}
}

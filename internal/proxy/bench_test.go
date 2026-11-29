package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/siddharthadhyani/gatehouse/internal/config"
)

// BenchmarkForward measures the cost of one proxied request: balancer pick,
// header rewrite, a real loopback round trip and a response copy into an
// in-memory recorder. The recorder and the loopback socket are part of the
// number, which is why this is an overhead benchmark rather than a throughput
// claim.
func BenchmarkForward(b *testing.B) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("pong"))
	}))
	defer backend.Close()

	// Use the same connection-pool shape as production. http.DefaultTransport
	// caps idle connections at two per host, which turns a long benchmark into
	// a connection storm against the loopback backend rather than a proxy
	// measurement.
	tr := &http.Transport{
		MaxIdleConns:        1024,
		MaxIdleConnsPerHost: 256,
		IdleConnTimeout:     90 * time.Second,
	}
	defer tr.CloseIdleConnections()

	up, err := NewUpstream("bench", backend.URL, 1, tr)
	if err != nil {
		b.Fatalf("NewUpstream: %v", err)
	}
	rt := config.Defaults().Routing
	p := New(Options{
		Routing:  rt,
		Balancer: NewBalancer([]*Upstream{up}, rt.Strategy),
	})

	base := httptest.NewRequest(http.MethodGet, "http://gateway.local/bench?q=1", nil)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := base.Clone(context.Background())
			rec := httptest.NewRecorder()
			p.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})
}

// BenchmarkPick isolates selection cost, which is the only part of the hot path
// that touches mutable shared state.
func BenchmarkPick(b *testing.B) {
	ups := make([]*Upstream, 8)
	for i := range ups {
		up, err := NewUpstream(fmt.Sprintf("b%d", i), fmt.Sprintf("http://10.0.0.%d:80", i+1), 1, nil)
		if err != nil {
			b.Fatalf("NewUpstream: %v", err)
		}
		ups[i] = up
	}
	bal := NewBalancer(ups, config.StrategyRoundRobin)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if bal.Pick(nil) == nil {
				b.Fatal("nil pick")
			}
		}
	})
}

// BenchmarkPickLeastConn uses in-flight counts that differ, so the comparison
// loop is actually exercised rather than short-circuiting on a tie.
func BenchmarkPickLeastConn(b *testing.B) {
	ups := make([]*Upstream, 8)
	for i := range ups {
		up, err := NewUpstream(fmt.Sprintf("b%d", i), fmt.Sprintf("http://10.0.0.%d:80", i+1), 1, nil)
		if err != nil {
			b.Fatalf("NewUpstream: %v", err)
		}
		up.inflight.Store(int64(i))
		ups[i] = up
	}
	bal := NewBalancer(ups, config.StrategyLeastConn)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if bal.Pick(nil) == nil {
			b.Fatal("nil pick")
		}
	}
}

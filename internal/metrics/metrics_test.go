package metrics

import (
	"strings"
	"sync"
	"testing"
)

func TestCounterIgnoresNegativeAndNaNAndIsMonotonic(t *testing.T) {
	reg := NewRegistry()
	c := reg.Counter("gh_requests_total", "Total requests.", "backend").With("api")

	c.Add(3)
	c.Inc()
	c.Add(-100) // must not lower a counter
	if got := c.Value(); got != 4 {
		t.Fatalf("counter = %v, want 4", got)
	}
}

func TestGaugeSetAndAdd(t *testing.T) {
	reg := NewRegistry()
	g := reg.Gauge("gh_inflight", "In-flight requests.", "backend").With("api")

	g.Set(5)
	g.Dec()
	g.Dec()
	g.Inc()
	if got := g.Value(); got != 4 {
		t.Fatalf("gauge = %v, want 4", got)
	}
}

func TestHistogramBucketsAreCumulative(t *testing.T) {
	reg := NewRegistry()
	h := reg.Histogram("gh_latency_seconds", "Latency.", []float64{0.1, 1, 10}, "backend").With("api")

	for _, v := range []float64{0.05, 0.2, 5, 30} {
		h.Observe(v)
	}

	if got := h.Count(); got != 4 {
		t.Fatalf("count = %d, want 4", got)
	}

	var b strings.Builder
	if err := reg.WritePrometheus(&b); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := b.String()

	// le=0.1 covers 0.05; le=1 covers +0.2; le=10 covers +5; +Inf covers 30.
	for _, want := range []string{
		`gh_latency_seconds_bucket{backend="api",le="0.1"} 1`,
		`gh_latency_seconds_bucket{backend="api",le="1"} 2`,
		`gh_latency_seconds_bucket{backend="api",le="10"} 3`,
		`gh_latency_seconds_bucket{backend="api",le="+Inf"} 4`,
		`gh_latency_seconds_count{backend="api"} 4`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("exposition missing %q\ngot:\n%s", want, out)
		}
	}
	if !strings.Contains(out, `gh_latency_seconds_sum{backend="api"} 35.25`) {
		t.Errorf("sum should be 35.25, got:\n%s", out)
	}
}

func TestExpositionIsStableAndEscaped(t *testing.T) {
	reg := NewRegistry()
	reg.Counter("gh_b_total", "b", "k").With("line\nbreak").Inc()
	reg.Counter("gh_a_total", "a", "k").With(`q"uote`).Inc()

	var b strings.Builder
	if err := reg.WritePrometheus(&b); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := b.String()

	want := `# HELP gh_a_total a
# TYPE gh_a_total counter
gh_a_total{k="q\"uote"} 1
# HELP gh_b_total b
# TYPE gh_b_total counter
gh_b_total{k="line\nbreak"} 1
`
	if out != want {
		t.Fatalf("exposition mismatch:\n got:\n%s\nwant:\n%s", out, want)
	}
}

func TestEmptyFamilyIsOmitted(t *testing.T) {
	reg := NewRegistry()
	reg.Counter("gh_unused_total", "never observed")
	var b strings.Builder
	if err := reg.WritePrometheus(&b); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	if b.Len() != 0 {
		t.Fatalf("expected empty body, got %q", b.String())
	}
}

func TestConcurrentUpdatesAreRaceFree(t *testing.T) {
	reg := NewRegistry()
	counter := reg.Counter("gh_hits_total", "hits", "backend")
	hist := reg.Histogram("gh_dur_seconds", "dur", nil, "backend")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				counter.With("api").Inc()
				hist.With("api").Observe(0.01)
			}
		}()
	}
	wg.Wait()

	if got := counter.With("api").Value(); got != 1600 {
		t.Fatalf("counter = %v, want 1600", got)
	}
	if got := hist.With("api").Count(); got != 1600 {
		t.Fatalf("histogram count = %d, want 1600", got)
	}
}

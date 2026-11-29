// Package metrics is a small, dependency-free metric registry that speaks the
// Prometheus text exposition format.
//
// Go's ecosystem already has client_golang. This package deliberately does not
// use it: the gateway exports four metric shapes, and a hand-rolled registry is
// auditable in one sitting, has no background goroutines, and keeps the binary
// dependency-free. The trade-off is recorded in docs/adr/0003-metrics.md.
package metrics

import (
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Registry owns a set of metric families and their label combinations.
type Registry struct {
	mu       sync.RWMutex
	families map[string]*family
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{families: make(map[string]*family)}
}

type family struct {
	name       string
	help       string
	kind       string
	labelNames []string
	buckets    []float64

	mu     sync.RWMutex
	series map[string]*series
}

type series struct {
	labelValues []string
	// value holds a float64 in its bit pattern, updated with CAS so readers
	// never observe a torn write.
	value   atomic.Uint64
	sum     atomic.Uint64
	count   atomic.Uint64
	buckets []atomic.Uint64 // len(buckets)+1; the last slot is +Inf
}

func (r *Registry) family(name, help, kind string, labelNames []string, buckets []float64) *family {
	r.mu.Lock()
	defer r.mu.Unlock()
	if f, ok := r.families[name]; ok {
		// Registering the same name twice with different meaning is a
		// programming error; keep the first definition so metrics never
		// silently change type mid-process.
		return f
	}
	f := &family{
		name:       name,
		help:       help,
		kind:       kind,
		labelNames: append([]string(nil), labelNames...),
		buckets:    append([]float64(nil), buckets...),
		series:     make(map[string]*series),
	}
	r.families[name] = f
	return f
}

// get returns the series for the given label values, creating it on first use.
// Values are copied, so callers may pass slices backed by pooled buffers.
//
// The number of distinct series is unbounded by design: the proxy only creates
// label values from configuration (backend names) and a fixed status-class set,
// never from client input. See docs/adr/0004-cardinality.md.
func (f *family) get(values []string) *series {
	key := strings.Join(values, "\x00")
	f.mu.RLock()
	s := f.series[key]
	f.mu.RUnlock()
	if s != nil {
		return s
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.series[key]; s != nil {
		return s
	}
	s = &series{labelValues: append([]string(nil), values...)}
	if f.kind == kindHistogram {
		s.buckets = make([]atomic.Uint64, len(f.buckets)+1)
	}
	f.series[key] = s
	return s
}

const (
	kindCounter   = "counter"
	kindGauge     = "gauge"
	kindHistogram = "histogram"
)

// CounterVec is a counter with a fixed set of label names.
type CounterVec struct {
	f *family
}

// Counter registers (or returns) a counter family.
func (r *Registry) Counter(name, help string, labelNames ...string) *CounterVec {
	return &CounterVec{f: r.family(name, help, kindCounter, labelNames, nil)}
}

// With selects one label combination.
func (v *CounterVec) With(values ...string) *Counter {
	return &Counter{s: v.f.get(values)}
}

// Counter is one label combination of a counter family.
type Counter struct{ s *series }

// Inc adds one.
func (c *Counter) Inc() { c.Add(1) }

// Add adds a non-negative delta. Negative deltas are ignored: Prometheus
// requires counters to be monotonic, and a counter that silently goes down
// breaks every rate() query built on it.
func (c *Counter) Add(delta float64) {
	if delta < 0 || math.IsNaN(delta) {
		return
	}
	addFloat(&c.s.value, delta)
}

// Value returns the current count, for tests and admin endpoints.
func (c *Counter) Value() float64 { return math.Float64frombits(c.s.value.Load()) }

// GaugeVec is a gauge with a fixed set of label names.
type GaugeVec struct {
	f *family
}

// Gauge registers (or returns) a gauge family.
func (r *Registry) Gauge(name, help string, labelNames ...string) *GaugeVec {
	return &GaugeVec{f: r.family(name, help, kindGauge, labelNames, nil)}
}

// With selects one label combination.
func (v *GaugeVec) With(values ...string) *Gauge {
	return &Gauge{s: v.f.get(values)}
}

// Gauge is one label combination of a gauge family.
type Gauge struct{ s *series }

// Set replaces the value.
func (g *Gauge) Set(v float64) { g.s.value.Store(math.Float64bits(v)) }

// Add adjusts the value by delta.
func (g *Gauge) Add(delta float64) { addFloat(&g.s.value, delta) }

// Inc adds one.
func (g *Gauge) Inc() { g.Add(1) }

// Dec subtracts one.
func (g *Gauge) Dec() { g.Add(-1) }

// Value returns the current value.
func (g *Gauge) Value() float64 { return math.Float64frombits(g.s.value.Load()) }

// HistogramVec is a histogram with a fixed set of label names.
type HistogramVec struct {
	f *family
}

// DefaultBuckets covers the latency range a proxy actually sees: sub-ms cache
// hits through multi-second upstream timeouts.
var DefaultBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// Histogram registers (or returns) a histogram family. Buckets are sorted and
// deduplicated; an empty slice falls back to DefaultBuckets.
func (r *Registry) Histogram(name, help string, buckets []float64, labelNames ...string) *HistogramVec {
	if len(buckets) == 0 {
		buckets = DefaultBuckets
	}
	b := append([]float64(nil), buckets...)
	sort.Float64s(b)
	b = dedupe(b)
	return &HistogramVec{f: r.family(name, help, kindHistogram, labelNames, b)}
}

// With selects one label combination.
func (v *HistogramVec) With(values ...string) *Histogram {
	return &Histogram{h: v.f, s: v.f.get(values)}
}

// Histogram is one label combination of a histogram family.
type Histogram struct {
	h *family
	s *series
}

// Observe records one sample.
func (h *Histogram) Observe(v float64) {
	if math.IsNaN(v) {
		return
	}
	if v < 0 {
		v = 0
	}
	// Only the first bucket that covers v is incremented; the exposition sums
	// prefixes to produce cumulative buckets, so no bucket is counted twice.
	idx := sort.SearchFloat64s(h.h.buckets, v)
	h.s.buckets[idx].Add(1)
	h.s.count.Add(1)
	addFloat(&h.s.sum, v)
}

// Count returns the number of observations.
func (h *Histogram) Count() uint64 { return h.s.count.Load() }

func addFloat(a *atomic.Uint64, delta float64) {
	for {
		old := a.Load()
		next := math.Float64bits(math.Float64frombits(old) + delta)
		if a.CompareAndSwap(old, next) {
			return
		}
	}
}

func dedupe(sorted []float64) []float64 {
	out := sorted[:0]
	for i, v := range sorted {
		if i == 0 || v != sorted[i-1] {
			out = append(out, v)
		}
	}
	return out
}

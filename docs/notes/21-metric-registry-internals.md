# Metric registry internals

`internal/metrics` is a small registry that renders the Prometheus text format
without `client_golang`. The trade-off is recorded in ADR 0003; this page is
about how the implementation actually works.

## Structure

```text
Registry
  families map[string]*family
    family  name, help, kind, labelNames, bucket bounds
            series map[string]*series          (guarded by mu)
      series  labelValues []string
              value / sum / count atomic.Uint64   (float64 bit patterns)
              buckets []atomic.Uint64             (non-cumulative)
```

Series are keyed by joining label values with a NUL byte. NUL cannot appear in a
label value written through the public API, so the key is unambiguous. (A NUL in
a label value would still escape correctly at render time; the key collision is
the only reason it matters.)

## Registration is first-wins

`Registry.family` returns the existing family when a name is already
registered, ignoring the new help text, kind, labels, and buckets. Registering
the same name with a different type is a programming error, but panicking in a
constructor is worse than keeping the first definition: a metric whose type
changes mid-process would break every query built on it.

`NewMetrics` registers all families at startup, so this path runs once in
production. Tests create fresh registries per case.

## Series lookup

`family.get` is double-checked: read-lock lookup, then write-lock re-check
before inserting. The common case after warm-up is read-only, which is why the
registry does not serialize every metric update behind one mutex.

Label values are copied on insert. The proxy passes values that may be backed by
reused buffers, so storing the slice without copying would let a later request
rewrite a sample's labels.

## Float atomics

Counters and gauges store a `float64` as its `uint64` bit pattern. Addition is a
compare-and-swap loop:

```go
old := a.Load()
next := math.Float64bits(math.Float64frombits(old) + delta)
a.CompareAndSwap(old, next)
```

That is correct but not free under heavy contention; it is still cheaper than a
mutex per series, and the labels are few. `Counter.Add` ignores negative and NaN
deltas because Prometheus counters must be monotonic. `Histogram.Observe` clamps
negative observations to zero and ignores NaN, so a clock jump cannot produce a
negative latency sample.

## Histograms store non-cumulative buckets

`Observe` finds the first bucket whose bound is ≥ the sample
(`sort.SearchFloat64s`) and increments only that slot. The last slot is the
overflow bucket.

The exposition, not the storage, is cumulative: `writeFamily` walks the buckets
in order, adding each count to a running total before printing. This makes the
`+Inf` bucket equal to `_count` by construction — a property Prometheus requires
and a hand-rolled exporter can easily violate.

`_sum` and `_count` are separate atomics, updated once per observation. They are
not derived from bucket counts, because bucket bounds are lossy.

## Bucket configuration

With no explicit bounds, histograms use `DefaultBuckets`:

```text
0.001 0.005 0.01 0.025 0.05 0.1 0.25 0.5 1 2.5 5 10
```

The range covers sub-millisecond cache hits through multi-second upstream
timeouts. Bounds are sorted and deduplicated at registration, so `Observe`'s
binary search is valid even if a caller passes them out of order. Duplicate
bounds would otherwise make one bucket unreachable.

## Label count is the caller's contract

`With(values...)` does not validate the number of values. Rendering indexes
`values[i]` for each registered label name, so passing too few panics inside the
exposition handler. That is acceptable because every call site is compile-time
constant, and the admin chain has `Recover` around the mux. It is still the one
invariant to check when adding a metric: the number of `With` arguments must
equal the number of label names.

## Empty families are omitted

A family with no series produces no output at all, not even `HELP`/`TYPE`. This
keeps an idle process's `/metrics` clean and makes "the metric is missing" an
honest signal that no observation has been recorded yet.

## Output stability

Families are sorted by name, series by key, and label names by registration
order. Two scrapes of unchanged state are byte-identical. That matters for
diffs and for tests such as `TestExpositionIsStableAndEscaped`, which compares
exact output rather than parsing it.

`escapeLabelValue` and `escapeHelp` handle backslash, quote, and newline. A
label value with a literal newline is the case that silently breaks a scrape if
it is forgotten.

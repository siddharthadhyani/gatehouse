# Performance notes

This page records what has actually been measured and where the costs come from.
It intentionally avoids throughput claims: a loopback benchmark measures gateway
overhead, not capacity.

## Recorded numbers

From the README, on an Apple M4 (darwin/arm64), Go 1.25.4, with
`make bench` (`-count=3 -benchmem`):

| Benchmark | Result | Allocations |
| --- | --- | --- |
| `BenchmarkForward` | ~11.2 µs/op | 111 allocs/op |
| `BenchmarkPick` | ~89 ns/op | 0 allocs/op |
| `BenchmarkPickLeastConn` | ~39 ns/op | 1 alloc/op |

`BenchmarkForward` includes a real TCP round trip to a loopback `httptest`
backend and a recorder, so most of the 11 µs is not gateway logic.
`BenchmarkPick` is the pure selection cost; at 89 ns it is negligible against
any network call.

Reproduce with:

```bash
go test ./internal/proxy -run '^$' -bench . -benchmem -count=3
```

## Where the allocations come from

111 allocs for one forwarded request is higher than it looks, and the sources
are known:

| Source | Rough share | Why it exists |
| --- | --- | --- |
| `http.Request.Clone` | Large | Each attempt needs an independent request; mutating the inbound one would corrupt a retry |
| `Header.Clone` | Large | The same reason, for headers |
| `url.URL` copy | Small | Scheme/host/path rewriting |
| Attempt context | Small | Timeout per attempt |
| Body snapshot reader | Small | Replay support |
| Response buffer | Amortized | Pooled 32 KiB slice; not counted after warm-up |
| Log attributes | Varies | One line per request; fields are built even if the level filters them |

The clone cost is the price of clean retries. Sharing the inbound request and
undoing mutations would save allocations and add a class of bug that only
appears on the second attempt.

## What is pooled

- Response copy buffers (32 KiB) come from `Proxy.buffers`.
- Connections are pooled by `http.Transport`.
- Nothing else. Request objects, headers, and contexts are allocated per
  attempt and left to the GC.

Pooling request objects would require a reset discipline that is easy to get
wrong (retaining a reference to client data). The current design prefers
obvious correctness at ~11 µs/op.

## Lock contention

Under concurrency, the shared points are:

1. `Balancer.mu`, held for O(backends) arithmetic per attempt.
2. `ratelimit.mu`, held for one map lookup and a refill per request.
3. `breaker.mu`, held twice per attempt.
4. `metrics.family.mu` read lock per observation, write lock only on a new
   label set.

All are short and allocation-free. None is held across I/O. The balancer lock is
the first to show contention at very high request rates with many backends,
because every attempt serializes on it. Sharding per backend would help and
would complicate the weighted accumulator; there is no measurement showing it is
needed for this project's scale.

## Benchmark caveats

- `httptest` and loopback remove real network latency, TLS, and packet loss.
- `-benchtime` defaults to one second, which is enough for a stable number on
  an idle machine and not enough to expose GC pressure from a long run.
- The numbers move with Go version, CPU frequency scaling, and background load.
  Compare runs on the same machine, not across machines.
- Allocation counts are more portable than timings. A change that adds 50
  allocs/op is worth questioning even if the microbenchmark looks faster.

## Load testing instead

For capacity, use a real load generator against a real backend and watch:

- `gatehouse_inflight_requests` for concurrency,
- `gatehouse_http_request_duration_seconds` p99,
- `gatehouse_upstream_attempt_duration_seconds` per backend,
- process RSS and GC pause time.

A gateway that is CPU-bound in header cloning will show high CPU with low
upstream latency. A gateway that is connection-bound will show dial latency in
the attempt histogram. The two need different fixes.

## Not optimized, deliberately

- No zero-copy body forwarding. Buffering the body is required for replay, and
  streaming responses already avoid buffering.
- No `sync.Pool` for `http.Request`. The reset surface is too large.
- No custom HTTP parser. The standard library's server is the right trade-off
  for a project that values auditability.
- No per-route metrics. Cardinality is bounded on purpose (ADR 0004).

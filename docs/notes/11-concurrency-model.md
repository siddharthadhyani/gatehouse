# Concurrency model

The gateway is a shared-nothing design at the request level and a shared-state
design at the fleet level. Two rules cover almost every field in the codebase:

1. **A mutex guards an invariant that spans more than one field.**
2. **An atomic guards one scalar that readers poll constantly.**

Anything that does not fit either rule is immutable after construction.

## What the locks protect

| Lock | Guards | Held during |
| --- | --- | --- |
| `Balancer.mu` | Upstream slice, round-robin accumulator | One `Pick` |
| `Server.mu` (`RWMutex`) | Config, handler, balancer, limiter, targets, health cancel | A pointer read on the request path |
| `breaker.mu` | State, failure streak, trial permits, cooldown timestamp | One `Allow` / `Done` / `State` |
| `ratelimit.mu` | Bucket map and per-bucket tokens | One `AllowN` or `Sweep` |
| `metrics.family.mu` | Series map for one metric family | Lookup or insertion, never rendering |
| `health.Target.mu` | Streaks, last status, healthy flag | One `Check` update |

Single scalars use atomics instead:

- `Upstream.healthy` and `Upstream.inflight` are read by the balancer on every
  attempt and written by the health callback and the proxy.
- Limiter counters (`allowed`, `denied`, `evictions`) are written on the hot
  path and read only by `/status` and metrics.
- Every metric sample is an `atomic.Uint64` holding a float bit pattern, updated
  with compare-and-swap so a reader never sees a torn `float64`.

## No lock is held across I/O

This is the property that makes the design safe under load, and it is easy to
lose in review:

- `Balancer.Pick` computes and returns before any `RoundTrip`.
- `Breaker.Allow` and `Breaker.Done` are separate calls around the round trip,
  so the mutex is not held while a slow upstream times out.
- `health.Target.Check` releases its lock before invoking `onChange`, because
  the callback touches the balancer and could block.
- `Server.apply` builds the entire new graph — resolver, upstreams, balancer,
  proxy, limiter — before taking the write lock to swap pointers.

## Reader/writer asymmetry

`Server.mu` is an `RWMutex` because every public request takes it for read just
to load the current handler and release it. The write side happens on reload, a
rare operator action. `Balancer.mu` is a plain `Mutex` because selection
mutates the accumulator, so there is nothing for a second reader to share.

The metric registry uses a read-lock fast path for existing series: the common
case is a lookup of a label set created during warm-up. Insertion takes the
write lock and re-checks, so two goroutines registering the same labels cannot
create two series.

## Why the exclusion set is pointer-keyed

Retries pass `map[*Upstream]struct{}`. Pointer identity is deliberate: backend
names are unique by validation, but names can be reused across a reload, and the
exclusion must apply to the instance that actually failed, not to whatever later
holds the same name.

## Cost on the hot path

A forwarded request acquires, in order: the server read lock (briefly), the
limiter mutex when enabled, the balancer mutex, and the breaker mutex twice per
attempt. All four critical sections are O(backends) or O(1) arithmetic with no
allocation. At the measured ~11 µs per proxied request they are not the
bottleneck; the network round trip is.

## Invariants worth preserving

- No code path holds two of the locks in the table at once. If one ever must,
  the ordering has to be written down here first.
- `Upstream` fields other than `healthy` and `inflight` are immutable; mutating
  `Name` or `URL` after construction would be a data race with the admin
  surface.
- `sync.Pool` buffers in `proxy` are never retained after the response copy.
  Returning a slice with a stale length would leak request data into the next
  response.

# Architecture

## Component graph

```text
                     ┌──────────────────────────────┐
 client ──HTTP/1.1──▶│ public listener (:8080)       │
                     │ Recover → RequestID → Access  │
                     │ → Metrics → [RateLimit]       │
                     │ → Proxy                       │
                     └───────────────┬──────────────┘
                                     │ attempts
                                     ▼
                     ┌──────────────────────────────┐
                     │ Balancer                     │
                     │ round_robin / least_conn     │
                     │ excludes tried upstreams     │
                     └───────────────┬──────────────┘
                                     ▼
              ┌──────────────┬──────────────┬──────────────┐
              │ upstream A   │ upstream B   │ upstream C   │
              │ breaker      │ breaker      │ breaker      │
              │ health flag  │ health flag  │ health flag  │
              └──────┬───────┴──────┬───────┴──────┬───────┘
                     │              │              │
                     └──── shared http.Transport ──┘

 operator ─HTTP──▶ admin listener (127.0.0.1:9090)
                   /healthz /readyz /status /metrics /reload
```

## Package responsibilities

| Package | Responsibility | Depends on |
| --- | --- | --- |
| `cmd/gatehouse` | Flags, signals, wiring | `config`, `logging`, `server` |
| `internal/config` | Schema, defaults, strict parse, validation | standard library |
| `internal/proxy` | Balancer, forwarding, retries, headers, client IP | `breaker`, `config`, `logging` |
| `internal/server` | Middleware, admin mux, reload, shutdown | `breaker`, `config`, `health`, `metrics`, `proxy` |
| `internal/breaker` | Per-upstream state machine | standard library |
| `internal/health` | Active probes, hysteresis, runner | standard library |
| `internal/ratelimit` | Token bucket with bounded map | standard library |
| `internal/metrics` | Registry and Prometheus exposition | standard library |
| `internal/logging` | `slog` setup and request IDs | standard library |

There are no external modules, and the dependency graph has no cycles. The
`proxy` package does not import `server`; the observer interface is how metrics
reach the forwarding path without a reverse dependency.

## Request path

1. `net/http` accepts the connection and calls the public handler.
2. `Server.Handler` loads the current chain pointer under a read lock.
3. `Recover` installs a panic boundary.
4. `RequestID` validates or generates an ID and puts it in the context.
5. `AccessLog` wraps the writer to capture status and bytes.
6. `Metrics` increments in-flight and records the status class and duration.
7. `RateLimiter` consumes a token for the client key, or returns `429`.
8. `Proxy.ServeHTTP` resolves the client address, snapshots the body, and loops
   over attempts until one succeeds or the policy stops it.
9. The response is copied header by header, stripped of hop-by-hop fields,
   stamped with `Via`, and streamed.
10. Middleware unwinds: metrics observe, access log writes one line.

## State ownership

| State | Owner | Lifetime |
| --- | --- | --- |
| Config | `Server.cfg` | Replaced on reload |
| Handler graph | `Server.handler` | Rebuilt on reload |
| Upstream fleet | `Balancer.upstreams` | Rebuilt on reload |
| Health verdict | `Upstream.healthy`, `health.Target` | Rebuilt on reload |
| Breaker state | `breaker.Breaker` per upstream | Rebuilt on reload |
| Limiter buckets | `ratelimit.Limiter` | Rebuilt on reload |
| Metrics | `metrics.Registry` | Process lifetime |
| Transport | `Server.transport` | Process lifetime |

The split is deliberate: operational state (health, breaker, limiter) is
configuration-scoped, while metrics and connection pools are process-scoped.

## Concurrency

- One goroutine per connection from `net/http`; the proxy does not fan out.
- Health runner probes all targets concurrently each interval, with a wait.
- One limiter sweeper goroutine.
- Two listener goroutines plus a signal loop.
- Shared state is protected by short-lived mutexes or atomics; no lock is held
  across a network call. See `docs/notes/11-concurrency-model.md` and
  `docs/notes/20-goroutine-inventory.md`.

## Failure model

A request fails at exactly one of four layers, and the error code names it:

| Layer | Code |
| --- | --- |
| Rate limiter | `rate_limited` |
| Upstream selection | `all_upstreams_unavailable`, `upstream_unreachable`, `circuit_open` |
| Transport | `bad_gateway`, `upstream_timeout`, `client_closed_request` |
| Handler | `internal_error` |

Each layer is documented with its failure modes in
`docs/notes/26-failure-isolation.md`.

## What is intentionally absent

No service discovery, no routing table, no shared state between replicas, no
control plane, no dynamic certificate loading, no plugin system. One process,
one backend pool, one config file.

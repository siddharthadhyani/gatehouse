# gatehouse

A reverse proxy and API gateway written in Go with the standard library only.

It forwards HTTP traffic to a pool of backends and adds the pieces that decide whether a
proxy stays up when those backends do not: health-driven ejection, retries that respect
idempotency, per-upstream circuit breakers, edge rate limiting, structured logs and
Prometheus metrics.

```
client ──▶ gatehouse ──▶ backend pool
              │
              ├── health probes (active, hysteretic)
              ├── balancer (round robin / least connections)
              ├── retry policy (idempotency + status code)
              ├── circuit breaker per upstream
              └── admin listener: /healthz /readyz /status /metrics /reload
```

## Why this exists

Most "gateway" side projects are a single `httputil.ReverseProxy` with a config file.
That shows you can call a library. This repository is an attempt at the layer underneath:
connection-scoped header handling, retry safety, failure isolation, and the operational
surface a service needs before anyone is on call for it.

## Quickstart

```bash
make build

# two throwaway backends
mkdir -p /tmp/be1 /tmp/be2
echo hello-from-1 > /tmp/be1/index.html; echo ok > /tmp/be1/healthz
echo hello-from-2 > /tmp/be2/index.html; echo ok > /tmp/be2/healthz
(cd /tmp/be1 && python3 -m http.server 9001) &
(cd /tmp/be2 && python3 -m http.server 9002) &

./bin/gatehouse -config config/gatehouse.json
curl -s localhost:8080/            # hello-from-1 or hello-from-2
curl -s localhost:9090/status | jq
curl -s localhost:9090/metrics | head
```

`curl -X POST localhost:9090/reload` (or `kill -HUP <pid>`) applies backend, routing and
rate-limit changes without dropping connections. Listener changes require a restart and are
rejected with an explanation rather than half-applied.

## What it does

| Area | Behaviour |
| --- | --- |
| Load balancing | Smooth weighted round robin, or least-connections with tie rotation; unhealthy upstreams are skipped |
| Health checks | Active HTTP probes per backend, separate thresholds for ejection and re-admission, concurrent across backends |
| Retries | Only idempotent methods (or an explicit `Idempotency-Key`), only configured 5xx codes, never onto the backend that just failed |
| Timeouts | Per-attempt timeout and one overall budget shared by all attempts |
| Circuit breaker | Closed → open → half-open, bounded trial permits, cooldown restarts on a failed trial |
| Rate limiting | Per-client token bucket (`ip` or a header), bounded bucket map, `429` with `Retry-After` |
| Header hygiene | RFC 7230 hop-by-hop stripping including `Connection`-nominated headers; `X-Forwarded-*` only extended for trusted peers |
| Observability | JSON access logs with request IDs, Prometheus exposition, `/status` runtime document |
| Lifecycle | `SIGTERM`/`SIGINT` drain within a configured grace period, `SIGHUP` reloads config |

## Configuration

One JSON document, validated on load with every problem reported at once. See
[`config/gatehouse.json`](config/gatehouse.json) for a complete annotated example. Highlights:

```json
{
  "listen": ":8080",
  "admin_listen": "127.0.0.1:9090",
  "routing": { "strategy": "least_conn", "max_retries": 1 },
  "rate_limit": { "enabled": true, "requests_per_second": 50, "burst": 100, "key": "ip" },
  "breaker": { "enabled": true, "failure_threshold": 5, "open_for_ms": 5000 },
  "backends": [{ "name": "api-1", "url": "http://127.0.0.1:9001", "weight": 1 }]
}
```

Validation rejects configurations that cannot work, not just malformed JSON: a
`backend_timeout_ms` below `attempt_timeout_ms` makes retries impossible, retrying on 4xx
duplicates side effects, and an admin address equal to the public one exposes operator
endpoints to the internet.

## Operating it

| Endpoint | Purpose |
| --- | --- |
| `GET /healthz` | Liveness: the process is answering |
| `GET /readyz` | Readiness: at least one upstream is healthy |
| `GET /status` | Backends, health snapshots, breaker states, limiter counters |
| `GET /metrics` | Prometheus text exposition |
| `POST /reload` | Re-read the config file |

`docs/runbook.md` covers the failure modes this gateway actually has and what each metric
means. Design decisions and their trade-offs live in [`docs/adr/`](docs/adr/).

## Tests

```bash
make test        # unit + integration
make test-race   # everything under the race detector
make cover
make bench
```

- Unit tests cover the config validator, metric exposition, breaker state machine, token
  bucket, health hysteresis, header rewriting, retry policy, balancer distribution and
  client-address resolution.
- Integration tests run real `httptest` backends through the real forwarding path,
  including retry-on-connection-refused, body replay, circuit opening and 504 mapping.
- `TestEndToEndLifecycle` binds real sockets, drives traffic, watches a dead backend get
  ejected by health probes, then verifies shutdown returns inside the grace period.
- `FuzzParse` asserts that arbitrary bytes either fail to parse or produce a configuration
  that validates — never a panic, never a config that would have been rejected.

## Benchmarks

Measured on an Apple M4 (darwin/arm64), Go 1.25.4, `make bench` (`-count=3`, `-benchmem`):

| Benchmark | Result | Allocations |
| --- | --- | --- |
| `BenchmarkForward` — one proxied request, loopback backend, in-memory recorder | ~11.2 µs/op | 111 allocs/op |
| `BenchmarkPick` — round-robin selection over 8 backends | ~89 ns/op | 0 allocs/op |
| `BenchmarkPickLeastConn` — least-connections over 8 backends | ~39 ns/op | 1 alloc/op |

`BenchmarkForward` includes a real TCP round trip and the recorder, so it is an overhead
number, not a throughput claim. Reproduce with `go test ./internal/proxy -run '^$' -bench . -benchmem`.

## Limits, and what I would do next

Written down because a portfolio project that claims to be production-ready is not
credible:

- **No TLS termination and no HTTP/2 client-facing listener.** Upstreams can use HTTP/2
  (`ForceAttemptHTTP2`), clients speak HTTP/1.1.
- **No WebSocket upgrade support.** `Upgrade` is stripped as hop-by-hop, so upgraded
  connections do not work yet.
- **No path routing or header-based rules.** One backend pool per process, by design;
  routing tables are the next real feature.
- **Rate limiting and breakers are per process.** With N replicas the effective limit is
  N × configured, and state resets on reload.
- **Reload rebuilds upstreams**, so breaker and health state start fresh; the trade-off is
  a reload never leaves a half-initialised fleet.
- **Buffered request bodies cap retries at 256 KiB.** Larger uploads are streamed once.

## Layout

```
cmd/gatehouse        binary: flags, signals, wiring
internal/config      schema, defaults, strict loading, validation
internal/proxy       balancer, forwarding, retries, header hygiene, client IP
internal/server      middleware chain, admin surface, reload, shutdown
internal/breaker     circuit breaker state machine
internal/health      active probes and hysteresis
internal/ratelimit   bounded token bucket
internal/metrics     registry and Prometheus exposition
internal/logging     slog setup and request IDs
```

## License

MIT — see [LICENSE](LICENSE).

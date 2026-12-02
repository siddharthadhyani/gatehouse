# Glossary

**Admin listener** — The private HTTP server (`admin_listen`) serving health,
status, metrics, and reload. Distinct from the public listener and
unauthenticated.

**Attempt** — One upstream round trip. A request may have several attempts when
retries are permitted. Each attempt has its own timeout.

**Backend / upstream** — One configured instance of the service behind the
gateway. Used interchangeably; "backend" appears in config, "upstream" in code
and metrics.

**Base path** — The path portion of a backend URL. It is prepended to the inbound
request path. `http://host/api` + `/users` → `/api/users`.

**Budget** (`backend_timeout_ms`) — The total time allowed for a request,
including every attempt and retry.

**Burst** — The bucket capacity in the rate limiter, i.e. how far a client may
spike ahead of the sustained rate.

**Circuit breaker** — Per-upstream state machine that rejects traffic after
consecutive failures, then probes recovery with bounded trial permits.

**Closed** — Breaker state where traffic flows normally.

**Cold start** — The period after process start before health probes have
produced a verdict. Upstreams are treated as healthy during it.

**Drain** — Graceful shutdown: stop accepting connections, let in-flight
requests finish within `shutdown_grace_seconds`, then close.

**Ejection** — Removing an upstream from selection after
`unhealthy_threshold` consecutive failed probes.

**Exclusion set** — The set of upstreams already tried for a request. Retries
never select one of them.

**Half-open** — Breaker state after the cooldown, where a bounded number of
trial requests are allowed.

**Health hysteresis** — Separate consecutive-failure and consecutive-success
thresholds for ejection and re-admission, which prevents flapping.

**Hop-by-hop header** — A header that applies to one connection, not end to end
(`Connection`, `Transfer-Encoding`, `Upgrade`, and the fields nominated by
`Connection`). Stripped in both directions.

**Idempotent request** — A request whose replay is safe: `GET`, `HEAD`,
`OPTIONS`, `TRACE`, `PUT`, `DELETE`, or `POST`/`PATCH` with an
`Idempotency-Key`.

**In-flight** — Requests currently being forwarded to an upstream. Used by
`least_conn` and exposed per backend in `/status`.

**Label** — A Prometheus metric dimension. Values come from configuration or
fixed enumerations, never from client input.

**Least connections** (`least_conn`) — Strategy that picks the healthy upstream
with the fewest in-flight requests, rotating on ties.

**Liveness** — `GET /healthz`. The process is answering. It never depends on
upstream health.

**Open** — Breaker state where all requests are rejected without contacting the
upstream.

**Readiness** — `GET /readyz`. At least one upstream is healthy. Returns `503`
when the fleet is empty.

**Reload** — Re-reading the config file on `SIGHUP` or `POST /reload`. Builds a
new handler graph and resets breaker, health, and limiter state. Listener,
logging, metrics-path, and server-timeout changes require a restart.

**Replayable body** — A request body small enough (≤ 256 KiB) to be buffered so
a retry can resend it.

**Retry** — A second (or later) attempt on a different upstream, permitted only
for idempotent requests, configured 5xx statuses, and replayable bodies, within
the budget.

**Round robin** (`round_robin`) — Smooth weighted round-robin selection.
Weights bias the distribution; unhealthy upstreams are skipped.

**Series** — One label combination of a metric family.

**Status class** — `1xx` … `5xx`, used as the `status` metric label to keep
cardinality bounded.

**Token bucket** — Rate-limiter algorithm with a sustained refill rate and a
burst capacity. One bucket per client key.

**Trusted proxy** — A peer IP or CIDR in `server.trusted_proxies` whose
`X-Forwarded-For` entries are believed.

**Upstream attempt metric** — `gatehouse_upstream_attempts_total`, labelled by
backend and outcome (`ok`, `server_error`, `transport_error`, `no_response`).

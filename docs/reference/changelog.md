# Changelog

All notable changes to gatehouse. Format follows Keep a Changelog; versions use
semantic versioning once tagged.

## Unreleased

### Added

- Documentation set: implementation notes 11–30, task guides, and reference
  pages covering concurrency, timeouts, error taxonomy, reload semantics,
  shutdown, memory, security, testing, deployment, and operations.
- `docs/reference/configuration.md`, `error-codes.md`, `metrics.md`,
  `admin-api.md`, `architecture.md`, `glossary.md`, `faq.md`, `limits.md`.
- `docs/guides/` for local development, testing, timeout tuning, 502 diagnosis,
  containers, load testing, backend onboarding, incident response,
  contributing, and releases.
- Quickstart backends now serve `/healthz`, so active probing does not eject
  them after three intervals.

### Changed

- Retry metric documentation now states that only permitted retries are
  recorded, so the `reason` label is always `idempotent`.
- Reload documentation enumerates the settings that are accepted but require a
  restart (logging, metrics exposition, server timeouts).

### Fixed

- `gatehouse_rate_limited_total` incremented for every request evaluated by the
  limiter, not only for rejected ones. With rate limiting enabled, the rejection
  rate looked permanently saturated. The counter now increments only on a `429`,
  and the limiter test asserts it.

## 0.1.0 — unreleased

### Added

- Reverse proxy with smooth weighted round-robin and least-connections
  balancing, excluding already-tried upstreams on retry.
- Retry policy gated by method idempotency, `Idempotency-Key`, configured 5xx
  statuses, and a 256 KiB replayable body cap, under one request budget.
- Per-upstream circuit breaker with closed/open/half-open states, bounded trial
  permits, and cooldown restart on a failed trial.
- Active health checks with separate ejection and re-admission thresholds,
  concurrent probes, and optimistic startup.
- Edge token-bucket rate limiting by IP or header, bounded bucket map, sweep and
  eviction, `429` with `Retry-After`.
- RFC 7230 hop-by-hop header handling, trusted-proxy-aware client IP
  resolution, and `X-Forwarded-*` stamping.
- Hand-rolled Prometheus registry and exposition with bounded label cardinality.
- JSON access logs with validated request IDs and UTC timestamps.
- Admin surface: `/healthz`, `/readyz`, `/status`, `/metrics`, `/reload`.
- Graceful `SIGTERM`/`SIGINT` drain and `SIGHUP`/`POST /reload` configuration
  reload that refuses listener changes.
- Strict configuration loading: defaults, unknown-field rejection, trailing-data
  rejection, and aggregate validation.
- Docker image running as UID 10001, and CI for gofmt, vet, build, race tests,
  fuzzing, and the container build.

### Known limitations

- No client-facing TLS, HTTP/2, WebSocket upgrades, or routing tables.
- Breaker, health, and limiter state are per process and reset on reload.
- Rate limiting and breakers do not coordinate across replicas.
- No admin authentication; the bind address is the control.
- No request-body inspection, WAF, or per-route policy.

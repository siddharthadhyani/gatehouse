# Metrics and logs

Everything is exposed on the admin listener; nothing is instrumented twice by a
sidecar. The registry is hand-rolled (standard library only), renders
Prometheus text format `0.0.4`, and sorts output for stable scrapes.

## Request metrics

| Metric | Type | Labels |
| --- | --- | --- |
| `gatehouse_http_requests_total` | counter | `method`, `status` |
| `gatehouse_http_request_duration_seconds` | histogram | `status` |
| `gatehouse_inflight_requests` | gauge | - |

`status` is the status **class**, not the exact code: `2xx`, `4xx`, `5xx`. That
bounds cardinality by construction. A code outside `[100, 599]` is reported as
`0xx` rather than dropped, so a broken handler still shows up.

Duration is end-to-end from the middleware, including the limiter and the proxy,
and is observed after the response has been produced. `inflight_requests` covers
everything the public listener is currently handling, so a slow client and a
slow upstream are initially indistinguishable — use the attempt histogram to
tell them apart.

## Upstream metrics

| Metric | Type | Labels |
| --- | --- | --- |
| `gatehouse_upstream_attempts_total` | counter | `backend`, `outcome` |
| `gatehouse_upstream_attempt_duration_seconds` | histogram | `backend` |
| `gatehouse_retries_total` | counter | `reason` |

Outcomes:

| Outcome | Meaning |
| --- | --- |
| `ok` | Response below 500. |
| `server_error` | Response 500 or above. |
| `transport_error` | The round trip failed. |
| `no_response` | No status and no error; used for breaker rejections. |

The attempt histogram measures the round trip itself, so its p99 compared with
`attempt_timeout_ms` answers whether an upstream is slow or hanging. Durations
clustered exactly at the timeout mean hanging, not slow.

Retry reasons are the policy's own labels — `idempotent`,
`attempts_exhausted`, `non_idempotent`, `body_not_replayable` — which is why the
metric answers "why was this not retried" as well as "how many retries".

## Limiter and memory metrics

| Metric | Type | Labels |
| --- | --- | --- |
| `gatehouse_rate_limited_total` | counter | `key_type` (`ip`, `header`) |
| `gatehouse_ratelimit_evictions_total` | counter | - |

`key_type` is the coarse label, never the header value or client IP: those are
client-controlled and would blow up cardinality. The number of live buckets is
in `/status`, not in a metric, because a gauge that changes with every new
client is a poor alerting signal.

Evictions climbing means more distinct clients than the 100 000-bucket cap and
that limits are being silently forgotten for idle keys. Treat it as a capacity
signal, not as normal operation.

## Cardinality rule

No label value comes from client input. Backend names come from configuration,
methods are a small fixed set, statuses are classes, and retry reasons are
compile-time constants. See `docs/adr/0004-cardinality.md` for the reasoning; the
practical consequence is that a scrape never grows with traffic.

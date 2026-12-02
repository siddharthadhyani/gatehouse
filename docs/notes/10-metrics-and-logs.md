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

The retry policy computes four reasons — `idempotent`, `attempts_exhausted`,
`non_idempotent`, `body_not_replayable` — but the proxy records only the
permitted retries, so the observed label value is always `idempotent`. Refusals
are not exported as a metric; the access log and the attempt outcome are where
to look when a retry did not happen.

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

## Access log

One structured line per request, after the response, so the fields describe what
the client actually received:

| Field | Source |
| --- | --- |
| `request_id` | Context, from `RequestID`. |
| `method`, `path` | Request line; path only, query strings are not logged. |
| `status` | What the handler wrote, defaulting to `200`. |
| `bytes` | Body bytes written. |
| `duration_ms` | Wall time across the whole handler chain. |
| `remote_addr` | Socket peer, **not** the resolved client IP. |
| `user_agent` | Truncated to 200 characters. |

Level is `info`, or `warn` for `5xx`, and the message is always `access`. Logging
the socket peer rather than the resolved address is deliberate: the forwarding
chain can be spoofed if it is misconfigured, and the log is the place to see
that.

## Request IDs and lifecycle lines

An inbound `X-Request-Id` is adopted only when it matches
`^[A-Za-z0-9._-]{1,64}$`; otherwise 128 bits of `crypto/rand` are used. The ID is
echoed on the response and stamped on log lines, so a client can quote it. It is
never taken from an untrusted header unchecked.

Important lifecycle lines, all through the same JSON logger with UTC timestamps:

`starting gatehouse` · `configuration applied` ·
`SIGHUP received, reloading configuration` ·
`reload failed, keeping the previous configuration` · `shutdown requested` ·
`listener did not drain cleanly` · `shutdown complete` · `panic recovered`.

`path` is `r.URL.Path`, so tokens in query strings do not end up in logs by
default. That is a small privacy decision made once rather than per handler.

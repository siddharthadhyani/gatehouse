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

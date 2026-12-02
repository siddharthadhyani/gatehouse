# Metrics reference

Served on the admin listener at `metrics.path` (default `/metrics`), Prometheus
text format `0.0.4`. A family with no series is omitted entirely.

## Request metrics

| Family | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `gatehouse_http_requests_total` | counter | `method`, `status` | Requests handled by the public listener |
| `gatehouse_http_request_duration_seconds` | histogram | `status` | End-to-end handler duration |
| `gatehouse_inflight_requests` | gauge | — | Requests currently inside the chain |

`status` is a class: `1xx` through `5xx`. A code outside `[100, 599]` is reported
as `0xx`. `method` is the request method as sent.

Duration includes the limiter, the proxy, and response copying. It is observed
after the response has been produced, so a streaming response is measured for
its full duration.

## Upstream metrics

| Family | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `gatehouse_upstream_attempts_total` | counter | `backend`, `outcome` | One per attempt |
| `gatehouse_upstream_attempt_duration_seconds` | histogram | `backend` | Round-trip duration of one attempt |
| `gatehouse_retries_total` | counter | `reason` | Retries, by policy reason |

Outcomes:

| Value | Meaning |
| --- | --- |
| `ok` | Response below 500 |
| `server_error` | Response 500 or above |
| `transport_error` | Round trip failed |
| `no_response` | No status and no error; breaker rejection |

`reason` is reserved for the retry policy's decision. The proxy records only
permitted retries, so every value observed today is `idempotent`. The refusal
reasons (`attempts_exhausted`, `non_idempotent`, `body_not_replayable`) are
computed by the policy but not exported. To find out why a request was not
retried, use the access log and the attempt outcome, not this label.

## Rate-limit metrics

| Family | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `gatehouse_rate_limited_total` | counter | `key_type` | Requests rejected with 429 |
| `gatehouse_ratelimit_evictions_total` | counter | — | Buckets evicted under the key cap |

`key_type` is `ip` or `header`; the actual key never appears.

Both families exist only when rate limiting has been enabled at some point and
has produced an observation. The eviction counter appears after the first
eviction.

## Deliberate omissions

- **No path, URL, client address, user agent, or header value labels.** Series
  count cannot be driven by traffic.
- **No per-route metrics.** There are no routes.
- **No bucket-count gauge.** Live bucket count is in `/status`; a gauge driven
  by distinct clients is a poor alerting signal.
- **No `_created` series.** The registry does not track creation timestamps.
- **No exemplars or native histograms.**

## Example scrape

```text
# HELP gatehouse_http_requests_total Requests handled, by status class.
# TYPE gatehouse_http_requests_total counter
gatehouse_http_requests_total{method="GET",status="2xx"} 42
gatehouse_http_requests_total{method="POST",status="5xx"} 3
# HELP gatehouse_inflight_requests Requests currently being handled.
# TYPE gatehouse_inflight_requests gauge
gatehouse_inflight_requests 2
```

Histogram families print cumulative `_bucket` lines, then `_sum` and `_count`:

```text
gatehouse_http_request_duration_seconds_bucket{status="2xx",le="0.01"} 30
gatehouse_http_request_duration_seconds_bucket{status="2xx",le="+Inf"} 42
gatehouse_http_request_duration_seconds_sum{status="2xx"} 0.51
gatehouse_http_request_duration_seconds_count{status="2xx"} 42
```

Output is sorted by family name and series key, so unchanged state produces a
byte-identical body.

## Useful queries

```promql
# request rate by status class
sum by (status) (rate(gatehouse_http_requests_total[5m]))

# 5xx ratio
sum(rate(gatehouse_http_requests_total{status="5xx"}[5m]))
  / sum(rate(gatehouse_http_requests_total[5m]))

# p99 end-to-end latency
histogram_quantile(0.99,
  sum by (le) (rate(gatehouse_http_request_duration_seconds_bucket[5m])))

# attempt latency per backend
histogram_quantile(0.99,
  sum by (le, backend) (rate(gatehouse_upstream_attempt_duration_seconds_bucket[5m])))

# retry rate by reason
sum by (reason) (rate(gatehouse_retries_total[5m]))

# rejections by key type
sum by (key_type) (rate(gatehouse_rate_limited_total[5m]))
```

## Alerting notes

- A `gatehouse_retries_total` rate higher than the request rate means retries are
  masking a persistent failure.
- `gatehouse_ratelimit_evictions_total` increasing means the 100 000-bucket cap
  is being hit; limits are being forgotten for idle clients.
- Attempt duration clustered at `attempt_timeout_ms` means hanging, not slow.
- `/readyz` is a better all-up alert than any single metric; it is `503` exactly
  when every upstream is ejected.

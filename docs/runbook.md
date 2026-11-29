# Runbook

Operational notes for gatehouse. Written for the person who gets paged, not for the person
who wrote the code.

## Lifecycle

```bash
./bin/gatehouse -config /etc/gatehouse/gatehouse.json   # start

kill -HUP $(pgrep -f 'gatehouse -config')                # reload config, no dropped connections
curl -fsS -X POST localhost:9090/reload                 # same, from a script

kill -TERM $(pgrep -f 'gatehouse -config')               # drain and exit
```

On `SIGTERM` the gateway stops accepting new connections, lets in-flight requests finish
within `server.shutdown_grace_seconds`, then exits. If a listener does not drain in time it
is closed forcibly and the event is logged at `warn`.

`SIGHUP` and `POST /reload` re-read the file. Backends, routing, breaker, rate-limit and health
settings apply. Changing `listen` or `admin_listen` is rejected with `restart required`
because the old listener would have to be closed.

## Health endpoints

| Endpoint | 200 means | 503 means |
| --- | --- | --- |
| `GET /healthz` | Process is alive | Never returned by a healthy process |
| `GET /readyz` | At least one upstream is healthy | Every upstream is ejected; send no traffic |

Liveness should **not** depend on upstream health. Restarting the gateway cannot fix a dead
backend and will only drop in-flight requests.

## Alerts worth having

| Alert | Expression (sketch) | What it means |
| --- | --- | --- |
| All upstreams ejected | `gatehouse_readyz` is 503 for 30s, or every `health.healthy` false in `/status` | Gateway is up, backends are not |
| Error ratio | `sum(rate(gatehouse_http_requests_total{status=~"5.."}[5m])) / sum(rate(gatehouse_http_requests_total[5m])) > 0.05` | Upstream failures reaching clients |
| Retry storm | `sum(rate(gatehouse_retries_total[5m])) > 10 * sum(rate(gatehouse_http_requests_total[5m]))` | Retries are masking a persistent backend problem |
| Breaker open | `changes` in `/status` shows `open`, or attempt outcome `transport_error` climbing | An upstream is being skipped deliberately |
| Rate-limit rejections | `rate(gatehouse_rate_limited_total[5m]) > 0` sustained | A client is being throttled — confirm it is intentional |
| p99 latency | `histogram_quantile(0.99, rate(gatehouse_http_request_duration_seconds_bucket[5m]))` | Compare against `backend_timeout_ms`; if close, timeouts are the real error source |
| Bucket growth | `gatehouse_ratelimit_evictions_total` increasing | More distinct clients than the bucket cap; limits may be silently forgotten |

## Failure modes and first checks

### Clients see 503 `no_healthy_upstream` / `circuit_open`

1. `curl localhost:9090/status` — is each backend `healthy: true`?
2. Check `health.last_error` in the same document. Typical values: `connection refused`,
   `probe returned 503`, `context deadline exceeded`.
3. If health probes pass but breakers are open, requests are failing while probes succeed:
   look at `gatehouse_upstream_attempts_total{outcome="server_error"}` and the upstream's own
   logs. The probe path and the real path disagree — often a dependency only the real path
   touches.
4. Ejection uses `unhealthy_threshold` consecutive failures. A single blip will not eject.

### Clients see 504 `upstream_timeout`

- `routing.attempt_timeout_ms` expired. Compare `gatehouse_upstream_attempt_duration_seconds`
  with the configured value.
- If durations cluster exactly at the timeout, the upstream is hanging rather than slow.
- Retries only help when the budget allows another attempt; `backend_timeout_ms` must exceed
  `attempt_timeout_ms` × attempts.

### Clients see 502 `bad_gateway`

- Transport-level failure: refused connection, TLS error, reset mid-response.
- Check `gatehouse_upstream_attempts_total{outcome="transport_error"}` per backend, then DNS
  and the upstream's own listener.
- 502 does not mean the request did not reach the upstream. For non-idempotent requests the
  gateway deliberately does **not** retry; the caller must reconcile.

### 429 from the rate limiter

- The 429 body carries `code: rate_limited` and `Retry-After`.
- Confirm the bucket key: `rate_limit.key` of `ip` behind a load balancer buckets by the
  balancer's address unless its range is in `server.trusted_proxies`. This is the single most
  common misconfiguration — one shared bucket for the whole internet.
- Per-process limits mean N replicas allow N × `requests_per_second`.

### Memory grows without a matching request-rate rise

- Rate-limit bucket count is capped (`DefaultMaxKeys`, 100k) and evicts; watch
  `gatehouse_ratelimit_evictions_total`.
- In-flight requests hold response buffers from a pooled 32 KiB slice; a spike in
  `gatehouse_inflight_requests` is the cause, not a leak.
- Body buffering is capped at 256 KiB per request for replay.

### Reload did not take effect

- The log line `configuration applied` confirms a successful swap; `reload failed, keeping the
  previous configuration` means the new file was rejected and the old one is still live.
- `POST /reload` returns 409 with the validation error text. It is safe to retry after fixing
  the file; a failed reload never partially applies.

## Deliberate limitations

- No WebSocket/upgrade support (`Upgrade` is stripped).
- No TLS termination in-process; put a TLS terminator in front or use a service mesh.
- Breaker and limiter state are per process and reset on reload.

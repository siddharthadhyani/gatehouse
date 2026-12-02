# Limits

## Hard limits

| Limit | Value | Enforced by | Consequence |
| --- | --- | --- | --- |
| Backends per process | 512 | Validation | Startup/reload rejected |
| Retries per request | 10 | Validation | Startup/reload rejected |
| Request header bytes | 1 MiB | `server.max_header_bytes` range | Larger values rejected at startup |
| Replayable request body | 256 KiB | `maxReplayBody` constant | Larger bodies stream once and are not retried |
| Rate-limit buckets | 100 000 | `DefaultMaxKeys` | Idle keys evicted; limits forgotten |
| Minimum attempt timeout | 10 ms | Validation | Smaller values rejected |
| Minimum health interval | 50 ms | Validation | Smaller values rejected |
| Health timeout vs interval | ≤ interval | Validation | Startup/reload rejected |
| Health-probe redirects | 10 | Go `http.Client` default | Probe stops with an error |
| Idle upstream connections | 1024 total, 128/host | Transport | New connections opened instead of reused |
| Upstream response size | unbounded | Streamed | No gateway memory growth, connection held |
| Client request rate | per limiter config | Token bucket | `429` above burst/rate |

## Timeouts

| Timeout | Default | Configurable |
| --- | --- | --- |
| Shutdown grace | 15 s | Yes, applied at shutdown |
| Read header | 10 s | Yes, restart required |
| Idle keep-alive | 60 s | Yes, restart required |
| Attempt | 5000 ms | Yes, reload |
| Whole request | 10000 ms | Yes, reload |
| Health probe | 1000 ms | Yes, reload |
| Dial (backstop) | 5 s | No |
| TLS handshake | 10 s | No |
| Idle upstream connection | 90 s | No |
| `Expect: 100-continue` | 1 s | No |

## Not supported

| Capability | Detail |
| --- | --- |
| Client-facing TLS | No certificate loading; terminate in front |
| HTTP/2 to clients | Listener is HTTP/1.1 |
| WebSocket / upgrades | `Upgrade` stripped as hop-by-hop |
| Path or header routing | One backend pool per process |
| Request/response body transformation | Byte-for-byte forwarding |
| Compression | Negotiated end to end; not modified |
| Response caching | None |
| Authentication/authorization | Forwards `Authorization` unchanged |
| Admin authentication | Bind address is the only control |
| Distributed rate limiting | Per process |
| Distributed breaker state | Per process |
| Dynamic certificate reload | No certificates in-process |
| Service discovery | Static backend list, reload to change |
| pprof endpoints | Not registered on the admin mux |
| Access-log rotation | Writes to stdout; the platform rotates |
| Config includes/env expansion | One plain JSON file |

## Cardinality bounds

| Dimension | Bound |
| --- | --- |
| Backend label | ≤ 512 configured names |
| Method label | Methods actually seen |
| Status label | ≤ 6 classes |
| Outcome label | 4 values |
| Retry reason | 1 observed value today |
| Key-type label | 2 values |
| Metric families | 8 |

No URL, address, header value, or user agent appears in a label.

## Behavioural limits

- Retries never reuse an upstream already tried for the request.
- A request's total time is bounded by `backend_timeout_ms`, not by
  `attempt_timeout_ms × attempts`.
- A buffered body becomes a fixed-length upstream request; a streamed body keeps
  its original framing.
- Health probes start immediately, but upstreams are healthy before the first
  result.
- A reload rebuilds breaker, health, and limiter state.
- Reload rejects `listen`/`admin_listen` changes and silently does not apply
  logging, metrics-path, or server-timeout changes.
- `SIGTERM` drains for the configured grace period; a second signal exits
  immediately.
- A 5xx from an upstream is forwarded unchanged when retries are not permitted.

## Capacity planning rule of thumb

```text
memory ≈ inflight × (body buffer + response buffer) + bucket map + Go runtime
```

with a 256 KiB body buffer only for buffered uploads and a 32 KiB pooled
response buffer per active copy. The bucket map is capped by count, not by key
length; see `docs/notes/24-memory-budget.md`.

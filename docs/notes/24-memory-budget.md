# Memory budget

Every structure that grows with traffic has a cap. Nothing here is a proof of a
hard RSS limit — Go's allocator and the runtime's own overhead are outside the
gateway's control — but the per-request and per-client quantities are bounded.

## Per request

| Allocation | Bound | Notes |
| --- | --- | --- |
| Request body buffer | 256 KiB | Only when the body is buffered for replay |
| Response copy buffer | 32 KiB | Borrowed from a `sync.Pool`, one per active copy |
| Request clone and header clone | Size of headers | Bounded by `max_header_bytes` (1 MiB default) |
| Per-attempt context and request | Small | Freed when the attempt ends |

Worst-case concurrent memory is therefore roughly:

```text
inflight × (256 KiB + 32 KiB) + header overhead
```

A thousand concurrent uploads at the cap is ~288 MiB of buffers. That is the
number to plan against; it is also why the cap is a constant and not a config
field.

The body buffer is released when the snapshot's scope ends. The response buffer
is returned to the pool in a `defer`, including on a copy error. Neither is
retained by the connection.

## Rate limiter buckets

`DefaultMaxKeys` is 100 000. Each entry is a map key plus a small struct
(tokens, two timestamps) plus map overhead. The key is either `ip:<addr>` or
`h:<header value>`.

The count is capped; the **key length is not**. A `rate_limit.key` of
`header:X-Api-Key` buckets by a client-supplied value, and a client can send a
long one. Validation only checks that the header name is non-empty. With 100 000
buckets of long keys, the map can be larger than the count suggests.

Practical guidance: use `ip`, or a header whose values are known to be short
opaque tokens. If that cannot be guaranteed, the cap should be lowered in code,
because a config-file cap would be set optimistically and forgotten.

## Metric series

Series count is bounded by:

```text
families × label combinations
```

Labels come from configuration and fixed enumerations:

| Label | Values |
| --- | --- |
| `backend` | One per configured backend, at most 512 |
| `method` | HTTP methods seen, a small set |
| `status` | `1xx` … `5xx` |
| `outcome` | `ok`, `server_error`, `transport_error`, `no_response` |
| `reason` | Retry policy constants |
| `key_type` | `ip`, `header` |

No label contains a URL, client address, user agent, or header value. A scrape
cannot grow with hostile traffic. The trade-off is that "which path is slow" is
answered by logs, not metrics.

## Connections

| Pool | Bound |
| --- | --- |
| Idle upstream connections | 1024 total, 128 per host |
| Inbound connections | Bounded by the OS and `ReadHeaderTimeout` |
| Idle inbound keep-alives | Closed by `IdleTimeout` (60 s default) |

Slowloris protection is `read_header_timeout_seconds`. A client that opens a
connection and dribbles headers is closed rather than holding a slot forever.

## What is not bounded

- **Concurrent request count.** There is no global concurrency limiter. The
  process can be driven to its memory limit by enough simultaneous uploads,
  which is why the per-request cap matters more than the total.
- **Access-log volume.** One line per request, written synchronously to stdout.
  A log pipeline that blocks will slow requests; there is no async queue or
  drop policy.
- **Upstream response size.** Responses are streamed, not buffered, so a huge
  download does not consume gateway memory — but it does consume a connection
  and a 32 KiB buffer for its duration.

## Measuring

```bash
go test ./internal/proxy -run '^$' -bench BenchmarkForward -benchmem
```

The benchmark reports 111 allocs/op for one forwarded request, dominated by
cloning the request and headers. `BenchmarkPick` is allocation-free, so load
balancing is not the source.

For a live process, the standard library's `runtime/metrics` would be the
source of truth; the admin surface does not expose it today. `/status` reports
the bucket count, which is the only gateway-managed structure that grows with
distinct clients.

## If memory becomes the problem

1. Check `gatehouse_inflight_requests` and the rate of 256 KiB uploads.
2. Check the live bucket count in `/status`.
3. Lower `DefaultMaxKeys` or the replay cap in code, not in config.
4. Only then consider a global concurrency limit, which adds queueing latency
   to every request and is a policy change, not a bug fix.

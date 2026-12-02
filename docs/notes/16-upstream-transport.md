# Upstream transport

All upstreams share one `http.Transport`, built once in `server.New`. Sharing is
deliberate: a per-upstream transport would multiply idle connection pools and
defeat keep-alive reuse. The proxy passes a narrower `transport` interface to
`Upstream`, so tests can inject a fake round tripper without a network.

## Settings and why

| Setting | Value | Reason |
| --- | --- | --- |
| `Proxy` | `http.ProxyFromEnvironment` | Honours `HTTP_PROXY` / `NO_PROXY`; outbound proxies are common in locked-down networks |
| `DialContext` timeout | 5 s | Backstop for dials; the request context is the real limit |
| `DialContext` keep-alive | 30 s | Keeps idle TCP connections warm without holding them indefinitely |
| `ForceAttemptHTTP2` | true | HTTPS upstreams negotiate h2 when offered |
| `MaxIdleConns` | 1024 | Enough for a busy gateway across many backend hosts |
| `MaxIdleConnsPerHost` | 128 | The default of 2 would force connection churn at moderate load |
| `IdleConnTimeout` | 90 s | Longer than most upstream keep-alive timeouts, so the upstream closes first |
| `TLSHandshakeTimeout` | 10 s | Bounds a stalled TLS handshake |
| `ExpectContinueTimeout` | 1 s | Bounds waiting for `100 Continue` before sending the body |

`MaxIdleConnsPerHost` is the setting that matters first in practice. Go's
default is tuned for a client making a few requests, not a proxy fanning out to
a handful of backends. At 2, a burst of concurrency leaves most connections to
be closed and redialled, which shows up as latency in the dial phase rather than
the upstream phase.

`IdleConnTimeout` being longer than the upstream's own keep-alive is also
deliberate. If the gateway holds a connection the upstream has already closed,
the next request fails at the transport layer. Ordering the timeouts the other
way turns that into a rare, confusing `502` that succeeds on retry.

## Not configurable, on purpose

The transport is fixed. There is no `insecure_skip_verify`, no custom CA bundle
path, no per-backend TLS options, and no connection-pool sizing in JSON. Each
one is a real feature, but each one is also a way to weaken TLS or overload a
backend from a config file that is reviewed less carefully than code.

The next step, if this needs to run against private CAs, is a
`server.upstream_tls` block with an explicit CA file and no skip-verify option.
It should not be a boolean flag.

## Timeouts are layered, not duplicated

Three independent limits can fire during an attempt:

1. The attempt context (`attempt_timeout_ms`), which cancels the round trip.
2. The dial timeout (5 s), which only matters if the context is missing.
3. The request budget (`backend_timeout_ms`), which cancels every attempt.

In practice (1) always wins for a slow upstream and (3) wins when retries have
consumed the budget. The dial timeout is never the visible cause of a `504`;
that is intentional, because a single number is easier to reason about than a
matrix of transport-level timeouts.

## Connection reuse and client identity

The transport pools by scheme, host, and port. Two backends with different base
paths but the same authority share connections, which is correct: the path is
part of the request, not the connection.

The `Host` header is rewritten to the upstream authority for every attempt, so a
virtual-hosted backend sees its own name rather than the gateway's. The original
host is preserved in `X-Forwarded-Host`.

## Observability

The transport itself exports nothing. Attempt latency is measured around
`RoundTrip` in the proxy and observed in
`gatehouse_upstream_attempt_duration_seconds{backend}`. That includes dial,
TLS, write, wait, and read, which is the number an operator cares about. It does
not separate connection reuse from new connections; when that distinction
matters, `GODEBUG=http2debug` and transport tracing are the tools, not a metric
label that would explode cardinality.

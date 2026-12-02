# Request lifecycle

One public request passes through a fixed chain. The order is the one written in
`server.apply`, and it is the only place the order is defined:

```text
Recover → RequestID → AccessLog → Metrics → [RateLimiter] → Proxy
```

`Chain` applies middleware so the first entry sees the request first and the
response last. That means `Recover` is outermost: a panic anywhere below it,
including inside the limiter, still produces a JSON `500` instead of a dropped
connection.

## Layer by layer

| Layer | Does | Fails as |
| --- | --- | --- |
| `Recover` | Catches panics, logs the stack, writes `internal_error` | `500` |
| `RequestID` | Adopts a well-formed `X-Request-Id` or generates 128 random bits; echoes it | — |
| `AccessLog` | Wraps the writer, records status and bytes, emits one line after the handler | — |
| `Metrics` | Counts requests by method and status class, observes duration, tracks in-flight | — |
| `RateLimiter` | Token bucket per client key, with exempt path prefixes | `429` |
| `Proxy` | Picks an upstream, forwards, retries, maps failures | `502` / `503` / `504` / `499` |

`AccessLog` sits outside `Metrics` deliberately. The log records what the
handler wrote; the metric records the same write. If an outer layer ever short-
circuits, both still see it, which keeps the two signals consistent.

The limiter is appended last and therefore runs closest to the proxy. A rejected
request still gets an access log line, a `429` metric, and a request ID, but it
never reaches upstream selection. That is the whole point of edge limiting.

## Inside the proxy

`Proxy.ServeHTTP` does the following, in order:

1. Resolve the client address against `trusted_proxies`. The result drives both
   `X-Forwarded-For` and the rate-limit key, so it is computed once.
2. Create one budget context for the whole request (`backend_timeout_ms`).
3. Snapshot the request body once, before any attempt, so a retry can replay it.
4. Loop over attempts:
   - Ask the balancer for an upstream, excluding every instance already tried.
   - Consult the breaker. A rejection is treated as a retryable condition.
   - Build a per-attempt context from the budget and the attempt timeout.
   - Clone the inbound request, rewrite scheme/host/path, strip hop-by-hop
     headers, stamp forwarding headers, install the body.
   - Increment in-flight, perform the round trip, decrement.
   - On transport error: record it, mark the breaker, and decide whether the
     policy permits another attempt.
   - On a retryable status: drain and close the body, record the attempt, and
     decide whether the policy permits another attempt.
   - Otherwise: stream the response to the client and stop.
5. If no upstream is eligible, write a `503` without contacting anything.

Every path through the loop ends in exactly one response. There is no path where
the handler returns without writing something, which is why the access log never
has to guess at a status.

## Where the response is written

Only two functions write a response body: `Proxy.forward` for upstream replies
and `Proxy.fail` for gateway-generated errors. Both run after headers have been
decided. Once `WriteHeader` has been called, a later failure can only be logged:
the client already has a status.

## Reload runs beside requests, not through them

`Server.Handler` returns a handler that loads the current chain pointer under a
read lock and calls it. A reload swaps that pointer; a request already inside
`ServeHTTP` keeps the chain it started with. This is what makes a reload safe
without per-request configuration locks.

# ADR 0001: Hand-rolled forwarding instead of httputil.ReverseProxy

- Status: accepted
- Date: 2026-11

## Context

Go ships `net/http/httputil.ReverseProxy`, which handles the tedious parts of proxying
correctly: hop-by-hop headers, upgrade requests, flushing, `Trailer` handling and error
callbacks. Reusing it is normally the right call and would have removed several hundred
lines from this repository.

The gateway needs something `ReverseProxy` does not express well:

- Retry on a *different* upstream, with a per-attempt timeout inside a shared total budget.
- A circuit-breaker handshake around every attempt (`Allow` before, `Done` after).
- Access to the attempt outcome so a failed attempt is recorded even when the retry
  succeeds later.
- Replay control for request bodies, since replaying an oversize upload is unacceptable.

`ReverseProxy.Rewrite` can point a request at a chosen upstream, but the retry loop, permit
handshake and body snapshot have to be built outside it anyway — and then two code paths
would own response copying and error mapping.

## Decision

Implement the forwarding path directly in `internal/proxy`, using `RoundTrip` on a shared
`*http.Transport`, and copy the response body with an explicit flush-per-write writer.

## Consequences

- The retry, breaker and budget semantics are explicit and testable in one function.
- The repository owns correctness for hop-by-hop stripping, upgrade requests and trailer
  forwarding. Upgrade requests are currently *not* supported; that is documented in the
  README rather than silently broken.
- More code, and more surface for subtle HTTP bugs, than library reuse.
- If upgrade/WebSocket support is added later, the honest options are to port `ReverseProxy`'s
  upgrade handling or to delegate to it for that case only.

## Alternatives considered

- **`ReverseProxy` with `Rewrite` and `ModifyResponse`**: rejected because retries and
  breaker permits do not fit its response pipeline without duplicating error mapping.
- **A load-balancing library (e.g. a third-party proxy package)**: rejected because the
  interesting engineering is the policy layer, and importing it would remove the part worth
  demonstrating.

# TLS and HTTP versions

The two sides of the proxy have different capabilities. Confusing them is the
source of most deployment surprises.

## Client side: HTTP/1.1, no TLS

The public listener is a plain `http.Server` with no `TLSConfig` and
`ListenAndServe`, not `ListenAndServeTLS`. It speaks HTTP/1.1 and cleartext
HTTP/2 prior-knowledge is not enabled.

Consequences:

- Traffic between the client and the gateway is unencrypted unless something
  else terminates TLS.
- The gateway cannot see the original scheme. `r.TLS` is always nil, so
  `X-Forwarded-Proto` is always `http`, even when an external terminator set the
  header to `https`. The inbound value is copied and then overwritten by
  `setForwarded`.
- `Upgrade` is stripped as hop-by-hop, so WebSocket and other upgraded
  connections do not work.

The scheme limitation matters for backends that build absolute URLs from
`X-Forwarded-Proto`: they will generate `http://` links behind an HTTPS
terminator. The fixes, in order of preference, are to terminate TLS in the
gateway, or to trust a configured header instead of deriving the scheme. Neither
is implemented today; the README lists it as a limit rather than a bug.

## Upstream side: HTTP/1.1 and HTTP/2

`http.Transport` has `ForceAttemptHTTP2: true`, so an `https` backend that
offers h2 through ALPN gets it. Plain `http` backends use HTTP/1.1; h2c
(cleartext HTTP/2) is not attempted.

Over HTTP/2:

- Requests multiplex on one connection, so `MaxIdleConnsPerHost` matters less.
- A `GOAWAY` from the upstream drains in-flight streams; the standard library
  moves new requests to a new connection.
- The proxy's per-attempt context still cancels the stream.

Backend URL scheme decides the protocol. There is no config switch to force
HTTP/1.1 for an https backend.

## Certificate verification

- System roots only.
- No custom CA bundle.
- No `insecure_skip_verify`.
- SNI is taken from the backend URL's host, which is also the `Host` header.

An internal CA therefore cannot be used without either adding the CA to the
system store or proxying through something that terminates TLS. That is a
deliberate gap: a skip-verify flag in JSON is a foot-gun, and a proper CA option
deserves a design, not an environment variable.

## Headers that reflect the connection

| Header | Value today |
| --- | --- |
| `X-Forwarded-Proto` | `http` (client listener has no TLS) |
| `X-Forwarded-For` | Resolved client, extended only for trusted peers |
| `X-Forwarded-Host` | Inbound `Host` |
| `Via` | `1.1 gatehouse` on responses |
| `Upgrade` | Stripped |
| `Connection` | Stripped, including nominated fields |

`TestForwardedProtoReflectsInboundTLS` exercises the `r.TLS != nil` branch by
constructing a request with a TLS state; that branch is reachable in tests but
not through the configured listener.

## Deployment shapes

| Shape | Client → gateway | Gateway → upstream |
| --- | --- | --- |
| Direct, private network | HTTP/1.1 cleartext | HTTP/1.1 or h2 |
| Behind a TLS terminator | HTTP/1.1 cleartext | HTTP/1.1 or h2 |
| TLS terminated in-process | Not supported | — |

For the first two, the terminator should set `X-Forwarded-For` and be listed in
`server.trusted_proxies`; otherwise every client shares the terminator's
address and rate limiting buckets the whole internet together.

## What would change

1. A `listen_tls` block with certificate and key paths.
2. Deriving `X-Forwarded-Proto` from a configurable trusted header when the
   listener is cleartext.
3. WebSocket support, which needs `Upgrade` and `Connection` forwarded
   conditionally plus a tunnel after `101`.

These are features, not fixes. The current behaviour is documented so an
operator does not discover it from a broken password-reset link.

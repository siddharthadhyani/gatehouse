# Headers and forwarding

The gateway owns the boundary between two independent connections. Headers that
describe one hop must not leak into the other, and identity headers must only be
believed when the hop that supplied them is trusted.

## Hop-by-hop stripping

Removed in both directions:

`Connection`, `Proxy-Connection`, `Keep-Alive`, `Proxy-Authenticate`,
`Proxy-Authorization`, `TE`, `Trailer`, `Transfer-Encoding`, `Upgrade`.

The list follows RFC 7230 section 6.1 plus the upgrade headers Go adds.
Forwarding `Transfer-Encoding` or `Connection` corrupts framing between
connections; forwarding `Upgrade` would pretend the proxy supports WebSocket
upgrades, which it does not.

There is a second half that is easy to miss: any header nominated by the
client's own `Connection` header is removed too. Without it, a client can smuggle
a header it claims to own into the upstream request and confuse caches or
proxies behind the gateway.

## Forwarded headers

On each outgoing request the proxy sets:

| Header | Value |
| --- | --- |
| `X-Forwarded-For` | Client IP, appended to an existing chain only when the peer is trusted. |
| `X-Real-IP` | Client IP; not standard, but what nginx and many apps read. |
| `X-Forwarded-Proto` | `https` when the inbound request had TLS, else `http`. |
| `X-Forwarded-Host` | The client-supplied `Host`. |

The trusted-peer rule is the security boundary. If the socket peer is not in
`server.trusted_proxies`, an inbound `X-Forwarded-For` is **replaced**, not
extended: appending to a chain supplied by an untrusted client would let that
client forge an arbitrary origin address and poison logs, rate-limit buckets and
any downstream authorization rule that reads the header.

The request is cloned before rewriting, so a retry starts from a clean copy and
cannot inherit mutations from the failed attempt.

## Resolving the client address

Client identity drives rate-limit buckets and access logs, so it is resolved
deliberately rather than by reading the leftmost header value.

1. Parse the socket peer. If it is not trusted, that is the client; forwarding
   headers are ignored.
2. Otherwise walk `X-Forwarded-For` from the **right**, because the rightmost
   entry was appended by the closest proxy and is the only one verifiable from
   here.
3. Skip every trusted hop and stop at the first untrusted address: that is the
   client.
4. If every hop is trusted (or the header is junk), fall back to the leftmost
   well-formed address, then to the socket peer.

Malformed entries are skipped rather than aborting the walk; the first
well-formed untrusted address is still the best available answer. The second
return value reports whether the peer was trusted, which is exactly the flag the
forwarded-header logic needs. One resolution, two consumers, no disagreement.

## Response side

- Hop-by-hop headers are stripped from the upstream response as well, after
  copying it to the client.
- `Via: 1.1 gatehouse` is added so caches and traces can see the proxy.
- Bodies stream with a flush after every write. Without it, server-sent events
  and other incremental responses would sit in a buffer until the handler
  returned, turning a live stream into a batch.
- `HEAD`, `204` and `304` responses are passed through without a body copy.
- Error responses set `Cache-Control: no-store` and
  `X-Content-Type-Options: nosniff`, because a cached `503` outlives the outage
  that produced it.

The status recorder used by the access log implements `Unwrap`, so
`http.ResponseController` can still reach the real `Flusher` through the
wrapper. A wrapper without `Unwrap` silently breaks streaming, which is the kind
of bug that only shows up under real traffic.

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

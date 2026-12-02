# Security boundaries

The gateway has two network surfaces and two sources of truth. Almost every
security property follows from keeping them separate.

## The admin listener is the control plane

| Surface | Default | Intended exposure |
| --- | --- | --- |
| `listen` | `:8080` | Public |
| `admin_listen` | `127.0.0.1:9090` | Loopback, sidecar, or private network |

Config validation rejects a configuration where the two addresses are equal:

```text
listen and admin_listen must differ so operator endpoints are not publicly
reachable
```

That check is necessary but not sufficient. There is **no authentication** on
the admin surface. If an operator binds it to `0.0.0.0`, anyone who can reach
the port can read `/status`, scrape `/metrics`, trigger `/reload`, and see the
validation error text. The bind address is the access control. A reverse proxy
or network policy in front of it is the next layer, and neither is configured
here.

`/reload` is `POST` only, but that is CSRF-shaped protection, not authorization:
a request from a browser on the same host can still send it if the port is
reachable.

## Client address resolution

`X-Forwarded-For` is only read when the direct peer is in
`server.trusted_proxies`. The chain is walked from the right:

1. If the peer is untrusted, the peer address is the client and forwarding
   headers are ignored.
2. Otherwise, walk right to left, skipping trusted hops.
3. The first untrusted address is the client.
4. If every hop is trusted, fall back to the leftmost well-formed address.
5. If the header contains garbage, skip entries that do not parse.

The resolved address is used for rate-limit keys and forwarded headers.
Forwarding an untrusted client's `X-Forwarded-For` would let that client choose
an arbitrary origin; instead the chain is replaced. See
`docs/notes/08-headers-and-client-ip.md` for the header construction rules.

The access log deliberately records the **socket peer**, not the resolved
address. If the trust configuration is wrong, the log is where the discrepancy
is visible.

## Header hygiene

Hop-by-hop headers are stripped in both directions, including fields nominated
by the peer's `Connection` header. Forwarding `Connection`,
`Transfer-Encoding`, or `Upgrade` across two independent connections is the
classic request-smuggling primitive; the list follows RFC 7230 section 6.1.

Go's server rejects ambiguous `Content-Length` / `Transfer-Encoding` framing
before the handler runs. The gateway also snapshots the body and sets
`ContentLength` explicitly for buffered requests, so the upstream sees one
unambiguous framing.

## Client-controlled values

| Value | Control |
| --- | --- |
| `X-Request-Id` | Must match `^[A-Za-z0-9._-]{1,64}$`, otherwise replaced |
| Rate-limit header key | Missing value falls back to client IP |
| Path | Logged, not used as a metric label |
| Query string | Never logged |
| User agent | Logged, truncated to 200 characters |
| Body | Capped at 256 KiB for replay; larger streams once |
| Headers | Capped by `max_header_bytes` |

The request ID rule prevents header and log injection through a value that is
echoed to the client and written to logs. 128 bits of `crypto/rand` are used
when the inbound value is absent or malformed.

## Upstream TLS

- `https` backends use the system root store and normal verification.
- There is no `insecure_skip_verify` and no custom CA option.
- Client-facing TLS is not terminated by this process. It expects a TLS
  terminator in front or a private network.

That is a deliberate omission: a gateway that can be told to skip certificate
verification from a JSON file will eventually be told to.

## Error and log disclosure

- Client-facing errors contain a fixed message, a stable code, and the request
  ID. The upstream's address and the underlying error stay in logs.
- Panic stacks go to the server log, never to the response.
- The access log records `path` only; tokens in query strings are not logged.
- `/status` exposes backend URLs and health errors. This is why the admin
  listener is not public.

## What this is not

- Not an authentication or authorization layer. It forwards `Authorization`
  headers untouched and has no notion of users.
- Not a WAF. There is no request-body inspection, header filtering beyond
  hop-by-hop fields, or IP denylist.
- Not a TLS terminator.
- Not multi-tenant. One process serves one backend pool, and any client that can
  reach the listener can reach every route.

## Review checklist for new code

1. Does a new header get stripped or trusted based on a peer check?
2. Does a new label or log field take client input?
3. Does a new endpoint go on the admin mux, and is that the right surface?
4. Does a new error message include an upstream address or internal error?
5. Does a new allocation have a cap?

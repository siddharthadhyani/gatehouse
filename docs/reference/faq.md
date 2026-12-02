# FAQ

## Why did my backend get ejected when it is clearly up?

The probe returned something other than `2xx`/`3xx`, or it failed. The default
path is `/healthz`; a server that returns `404` for it is unhealthy by
definition. Check `health.last_error` in `/status` and set `health_path` to a
route that answers `200`.

## Why does `/readyz` return ready before any probe has run?

Upstreams start healthy on purpose. Waiting for a probe before serving means
every request fails for the first interval after a deploy. The wrong verdict is
bounded by `unhealthy_threshold × interval`. See
`docs/notes/19-cold-start-and-health.md`.

## Why was my POST not retried?

Retries require an idempotent method or an `Idempotency-Key` header, a configured
retry status (5xx only), and a replayable body. A `POST` without the header gets
exactly one attempt, and the upstream's `5xx` is forwarded unchanged. This is
the double-charge guard. See ADR 0002.

## Why did a large upload fail without a retry?

Bodies over 256 KiB are streamed once, not buffered, because buffering them
would make memory consumption client-controlled. Such requests are not
replayable.

## Why is `X-Forwarded-Proto` always `http`?

The public listener does not terminate TLS, so `r.TLS` is always nil. The
gateway overwrites any inbound value with `http`. Behind an HTTPS terminator,
backends that build absolute URLs will generate `http://` links. See
`docs/notes/29-tls-and-http2.md`.

## Why do all clients share one rate-limit bucket?

The limiter keys by IP by default, and it sees the socket peer. Behind a load
balancer, that is the balancer's address. Add its range to
`server.trusted_proxies` so the forwarded chain is walked, or key by a header
that identifies the client.

## Why do `429`s appear when the limit seems high enough?

Check whether the limit is per process. With N replicas, the effective limit is
N × `requests_per_second`, but each replica also has its own buckets. Also
check `burst`: a client that arrives faster than the burst is rejected even
under the sustained rate.

## Why does reload not apply my log level or metrics path?

Those are consumed at construction: the logger is built in `main`, and the admin
mux is built in `server.New`. A reload accepts the file but cannot change them.
Restart instead. The full list is in `docs/notes/22-reload-semantics.md`.

## Why `503` instead of `502`?

`502` means an attempt reached the transport and failed. `503` means the gateway
could not make an attempt: no healthy upstream, all eligible upstreams excluded,
or an open circuit. If the upstream itself returned a `503`, the gateway
forwards it, so check whether the body is the gateway's JSON.

## Why does `/status` show a breaker open while health probes pass?

Probes are shallow; real requests can fail on a dependency the probe does not
touch. That is exactly the gap the breaker exists to cover.

## Does it support WebSockets?

No. `Upgrade` is stripped as a hop-by-hop header, so upgraded connections do not
work. Listed as a limit in the README.

## Does it support TLS termination?

No. Put a TLS terminator in front. Upstream `https` is supported and verified
against system roots, with no skip-verify option.

## Can I route different paths to different backends?

No. One process serves one backend pool. Base paths are supported, but there is
no routing table. This is the largest missing feature.

## Why standard library only?

The gateway has no third-party dependencies so the dependency tree is auditable
and the binary is small. Metrics, retries, and header handling are implemented
directly; ADR 0003 explains the metric registry choice.

## Why is the retry metric label always `idempotent`?

The proxy records only retries that are permitted, and permission is granted
with that reason. Refusal reasons are computed but not exported. Use logs and
attempt outcomes to understand a missing retry.

## How many backends can I configure?

At most 512, by validation. Health probes fan out across all of them every
interval, so a very large fleet costs probe traffic and goroutines per tick.

## How do I reset a broken circuit breaker?

Let it recover: after `open_for_ms`, one trial request is allowed, and a success
closes it. Reloading the config rebuilds breakers and trusts everything again
immediately, which hides the symptom. There is no admin endpoint to reset a
single breaker.

## Where are request bodies logged?

They are not. Logs contain path, method, status, bytes, duration, peer address,
user agent, and request ID. Query strings are excluded too.

## Is the admin listener safe to expose?

No. It has no authentication. Bind it to loopback or a private network, and put
network policy or a reverse proxy in front if it must be reachable.

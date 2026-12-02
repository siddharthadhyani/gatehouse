# Debugging 502s

`502 Bad Gateway` means the gateway could not complete an HTTP exchange with an
upstream. It does not say why, and it does not mean the request had no effect.

## First: is it the gateway's 502?

The gateway's own errors have a stable JSON shape:

```json
{ "error": { "code": "bad_gateway", "message": "upstream request failed", "request_id": "..." } }
```

An upstream can return its own `502` with any body. If the body is not this
shape, the response came from the backend and the gateway forwarded it. Look at
the backend first; retry and breaker behaviour is not involved.

## Step 1: check the fleet

```bash
curl -s localhost:9090/status | jq '.upstreams[] | {name, healthy, inflight, breaker, last_error: .health.last_error}'
```

| Observation | Next step |
| --- | --- |
| One backend unhealthy | Check that backend, not the gateway |
| All healthy, one breaker `open` | Real requests are failing while probes pass; see step 3 |
| All healthy, breakers closed | Transport or per-request failure; step 4 |
| `inflight` climbing on one backend | Requests are hanging there |

## Step 2: find the request

The client has a `request_id` in the response header and body. Search the
gateway log:

```bash
grep '"request_id":"<id>"' /var/log/gatehouse.log | jq .
```

The access line gives status, bytes, duration, and socket peer. A `request
failed` line with `code: bad_gateway` carries the transport error cause in
`cause`. If neither line exists, the request never reached the gateway.

## Step 3: separate probe health from request health

```promql
sum by (backend, outcome) (rate(gatehouse_upstream_attempts_total[5m]))
```

- `transport_error` climbing → connection-level failure (step 4).
- `server_error` climbing → the upstream answered `5xx`; the gateway retried or
  forwarded, depending on policy.
- `no_response` → breaker rejections, not a transport failure.

A backend whose `/healthz` is `200` but whose `POST` fails is a dependency
problem inside the backend. The breaker is designed to catch exactly this; a
`/status` breaker state of `open` with healthy probes is the signature.

## Step 4: test the backend directly

Bypass the gateway with the same method, path, and headers:

```bash
curl -v -X POST http://127.0.0.1:9001/your/path \
  -H 'Content-Type: application/json' \
  --data '{"probe":true}'
```

| Result | Meaning |
| --- | --- |
| Works directly, fails through gateway | Header, host, path, or body rewriting |
| Connection refused directly | Backend down or wrong port |
| TLS error directly | Certificate/hostname mismatch on an `https` backend |
| Works for GET, fails for POST | Body forwarding or size limit |
| Slow, then 502 | Transport timeout on the read or write |

Check the URL the gateway actually uses: the backend's configured base path is
prepended, and `Host` is rewritten to the upstream authority. A backend behind a
virtual host may reject the rewritten host.

## Step 5: rule out the body

A body larger than 256 KiB is streamed once. If the upstream resets the
connection mid-upload, the gateway reports `502` and cannot retry. Test with a
small body to distinguish size from content:

```bash
head -c 1024 /dev/zero | curl -X POST --data-binary @- http://localhost:8080/upload
```

## Step 6: check DNS and TLS

```bash
getent hosts backend.internal
openssl s_client -connect backend.internal:443 -servername backend.internal </dev/null
```

The gateway uses system roots and verifies certificates. An internal CA that is
not in the container's trust store fails at the TLS handshake and looks like a
`502` with a `transport_error` outcome. The container image includes
`ca-certificates`, but not a private CA.

## Step 7: check retry behaviour

```promql
sum by (reason) (rate(gatehouse_retries_total[5m]))
```

- `idempotent` — retries are happening; the second attempt is also failing.
- `attempts_exhausted` — `max_retries` or the budget stopped further attempts.
- `non_idempotent` — a `POST`/`PATCH` without `Idempotency-Key` got one attempt.
  The `502` is the upstream's failure passed through.
- `body_not_replayable` — the body exceeded the replay cap.

A `502` on a non-idempotent request is the case where the gateway deliberately
does not help. The caller must reconcile side effects.

## Common causes

| Cause | Signature |
| --- | --- |
| Backend process dead | `connection refused`, health ejected |
| Wrong port or base path | Works directly with a different URL |
| TLS verification failure | `x509: certificate signed by unknown authority` in `cause` |
| Upstream closes idle connections first | Occasional `502` on a reused connection, succeeds on retry |
| Upstream rejects rewritten `Host` | `421`/`400` from the backend, or a `502` if it resets |
| Response reset mid-body | Status already sent; `response copy interrupted` log at `warn` |
| DNS failure | Every backend in the pool fails at once |
| MTU / network policy | Large responses fail, small ones succeed |

## What to collect before escalating

1. `request_id` and the matching log lines.
2. `/status` output for the affected backend.
3. The direct `curl` result and its timing.
4. The backend's own logs for the same timestamp.
5. Config for the backend (URL, weight, health path).

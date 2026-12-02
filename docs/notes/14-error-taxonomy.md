# Error taxonomy

The gateway produces errors in three places: the proxy, the admin surface, and
the middleware chain. All of them share one JSON shape so a client only ever
parses one error format:

```json
{
  "error": {
    "code": "upstream_timeout",
    "message": "upstream request failed",
    "request_id": "8f14e45fceea167a5a36dedd4bea2543"
  }
}
```

`X-Content-Type-Options: nosniff` and `Cache-Control: no-store` are set on every
generated error. Messages are fixed strings; the cause stays in the server log.
An upstream's hostname, address, or internal error text never reaches the
client.

## Proxy errors

| Status | `code` | When | Client should |
| --- | --- | --- | --- |
| `502` | `bad_gateway` | Transport failure that is not a timeout, e.g. refused dial, TLS failure, reset mid-request | Retry later if idempotent |
| `503` | `all_upstreams_unavailable` | Balancer found no healthy upstream and nothing was tried | Back off; the fleet is empty |
| `503` | `upstream_unreachable` | Every eligible upstream was tried and excluded | Back off; do not pin to one instance |
| `503` | `circuit_open` | The selected upstream's breaker rejected and retrying was not permitted | Honours `Retry-After: 1` |
| `504` | `upstream_timeout` | Attempt timeout or overall budget expired | Retry only if the operation is safe |
| `499` | `client_closed_request` | The client cancelled; nobody is waiting | — |

Two conventions are worth calling out:

**499 is not a gateway failure.** It is nginx's non-standard code for "the
client hung up". Reporting it as a `5xx` would pollute the error budget with
events the gateway cannot fix. It is excluded from the `status` class metric's
`5xx` bucket by construction.

**A retried `5xx` is not converted.** When the retry policy declines to retry —
non-idempotent method, exhausted attempts, body too large — the upstream's
response is forwarded unchanged. A client that receives `503` from its own
backend can therefore see a backend-shaped body, not the gateway's JSON. That
is deliberate: rewriting a successful HTTP exchange would hide the upstream's
own error contract.

## Rate limiter

| Status | `code` | Headers |
| --- | --- | --- |
| `429` | `rate_limited` | `Retry-After: <seconds>` |

`Retry-After` is computed from the token shortfall: when the next token becomes
available, rounded up, plus one second. It is the client's best estimate, not a
promise; a burst from other clients sharing the key can extend the wait.

## Admin surface

| Status | `code` | Endpoint |
| --- | --- | --- |
| `503` | `no_healthy_upstream` | `GET /readyz` |
| `409` | `reload_failed` | `POST /reload` |
| `500` | `internal_error` | Any handler after a recovered panic |

`reload_failed` carries the validation text in `message`. That text is generated
from the operator's own config file, so it is safe to return; the admin listener
is not public by design.

## What each status does not mean

- `502` does not mean the request never reached the upstream. The failure may
  have happened on the response path after side effects were committed. This is
  why `POST` is not retried without an `Idempotency-Key`.
- `503` from `all_upstreams_unavailable` does not mean the process is broken.
  `/healthz` will still be `200`; readiness will not.
- `504` does not distinguish "slow" from "hung". Compare the attempt duration
  histogram with the configured timeout.
- `429` does not mean the client is malicious. Behind an untrusted load
  balancer, every client may share one bucket keyed by the balancer's address.

## Adding a code

Keep the shape, keep the message fixed, and pick the status from the client's
point of view. A new code needs:

1. A `p.fail` or `writeProblem` call with the status and code.
2. A row in this table and in `docs/reference/error-codes.md`.
3. A test asserting the body shape, not just the status.

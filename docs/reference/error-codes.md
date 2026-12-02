# Error codes

Every gateway-generated error has the same shape:

```json
{
  "error": {
    "code": "bad_gateway",
    "message": "upstream request failed",
    "request_id": "8f14e45fceea167a5a36dedd4bea2543"
  }
}
```

with `Content-Type: application/json; charset=utf-8`,
`X-Content-Type-Options: nosniff`, and `Cache-Control: no-store`.

## Proxy

| Status | Code | Trigger | Retryable by client |
| --- | --- | --- | --- |
| 502 | `bad_gateway` | Transport failure that is not a timeout | If the request is idempotent |
| 503 | `all_upstreams_unavailable` | No healthy upstream; no attempt made | After backoff |
| 503 | `upstream_unreachable` | Every eligible upstream was tried and excluded | After backoff |
| 503 | `circuit_open` | Breaker rejected and no retry was permitted | Yes, after `Retry-After` |
| 504 | `upstream_timeout` | Attempt timeout or overall budget expired | Only if idempotent |
| 499 | `client_closed_request` | Client cancelled; nothing is waiting | No |

`499` is not a standard HTTP status. It is nginx's convention, used here to keep
client disconnects out of the `5xx` error budget.

The gateway does not convert an upstream `5xx` into its own JSON. When the retry
policy declines an attempt (non-idempotent method, exhausted budget, body too
large), the upstream response is forwarded unchanged.

## Rate limiting

| Status | Code | Headers |
| --- | --- | --- |
| 429 | `rate_limited` | `Retry-After: <seconds>` |

`Retry-After` is the token refill estimate rounded up plus one second. It does
not account for other clients sharing the bucket key.

## Admin surface

| Status | Code | Endpoint | Notes |
| --- | --- | --- | --- |
| 503 | `no_healthy_upstream` | `GET /readyz` | Every upstream ejected |
| 409 | `reload_failed` | `POST /reload` | Message contains validation errors |
| 500 | `internal_error` | Any admin handler | Recovered panic; stack stays in logs |

Unmatched admin paths and wrong methods return the standard library's plain-text
`404` / `405`, not the JSON shape. Only handlers that call `writeProblem` produce
JSON.

## Access-log codes

The proxy logs a `request failed` line with the same `code` when it generates an
error, plus a `cause` field with the internal error. The cause is never sent to
the client.

## Adding a code

- Status is chosen from the client's perspective.
- Message is a fixed string, not interpolated with internal details.
- The code is stable; clients may branch on it.
- Update this page and `docs/notes/14-error-taxonomy.md`.

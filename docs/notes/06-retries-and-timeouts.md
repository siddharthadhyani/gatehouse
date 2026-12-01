# Retries and timeouts

One request can make `1 + max_retries` attempts. Two clocks bound them:

| Budget | Config | Scope |
| --- | --- | --- |
| Attempt timeout | `routing.attempt_timeout_ms` | One `RoundTrip` |
| Request budget | `routing.backend_timeout_ms` | The whole request, retries included |

The budget is the client-visible ceiling: retries share it, so a slow upstream
cannot multiply the worst-case latency by the retry count. A per-attempt
deadline expiring mid-retry is legitimate only while the outer budget still has
room; the proxy checks the budget before every retry.

Tuning rule: for the configured retries to be reachable in the worst case,
`backend_timeout_ms` should be at least `attempt_timeout_ms x (1 + max_retries)`.
Validation enforces the weaker `>=` relation, because a partial retry
opportunity is still useful.

## What may be replayed

Retrying is only safe when replaying the request is safe. A blind retry of a
`POST` is the classic way a gateway turns one charge into two.

Idempotent by method:

`GET`, `HEAD`, `OPTIONS`, `TRACE`, `PUT`, `DELETE`.

Everything else — notably `POST` and `PATCH` — is only replayed when the client
supplied an `Idempotency-Key` header, which tells the gateway that the upstream
is expected to deduplicate.

The body must also be replayable. Request bodies up to 256 KiB are buffered so a
second attempt can resend them; larger uploads are streamed once and never
retried. The limit is a memory bound: buffering unbounded bodies per in-flight
request is how a proxy OOMs under load.

`PUT` and `DELETE` count as idempotent because that is the HTTP definition, not
a judgement about any particular API. If an application's `PUT` is not
idempotent, the fix belongs in the application.

## What triggers a retry

Two independent triggers:

1. **Retryable status.** A response whose code is listed in
   `routing.retry_on_status` (default `502`, `503`). Validation only allows
   `5xx`: a `4xx` fails the same way everywhere and may already have had side
   effects.
2. **Replayable transport error.** Connection refused, TLS handshake failure,
   reset stream, unexpected EOF, or the per-attempt deadline expiring.

Not retried:

- Client cancellation. Nobody is waiting for the answer, so the request is
  abandoned and reported as `499 client_closed_request`.
- Budget exhaustion. There is no time left for another attempt, so the client
  gets `504 upstream_timeout`.
- Errors the transport cannot classify as "the request never got a fair
  chance".

When a retryable status arrives but the request is not replayable, the upstream
answer is forwarded as-is. The gateway prefers an honest `503` over a duplicate
write.

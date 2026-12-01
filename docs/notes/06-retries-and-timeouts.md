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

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

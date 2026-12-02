# Timeout budget arithmetic

There are two timeouts and one budget, and they are not interchangeable.

| Setting | Scope | Default |
| --- | --- | --- |
| `routing.attempt_timeout_ms` | One upstream attempt | 5000 ms |
| `routing.backend_timeout_ms` | Everything, including every retry | 10000 ms |
| `health.timeout_ms` | One health probe | 1000 ms |

`attempt_timeout_ms` is applied as a child of the request budget context:

```go
budgetCtx, _ := context.WithTimeout(r.Context(), p.budget)
attemptCtx, _ := context.WithTimeout(budgetCtx, p.attemptTimeout)
```

So the effective limit for an attempt is `min(attempt_timeout, budget
remaining)`, not the attempt timeout alone.

## The arithmetic that matters

Retries multiply upstream time but not the client's worst case. The client waits
at most `backend_timeout_ms`, whatever `max_retries` says. That is the right
contract, but it means a config can advertise retries it can never perform.

Validation enforces only:

```text
backend_timeout_ms >= attempt_timeout_ms
```

That is the minimum for the *first* attempt to have a chance. It does not
guarantee room for `max_retries + 1` attempts. To guarantee every configured
attempt gets a full timeout:

```text
backend_timeout_ms >= (max_retries + 1) * attempt_timeout_ms
```

Examples with `max_retries: 1`:

| attempt | backend | Worst case reached | Verdict |
| --- | --- | --- | --- |
| 2000 | 5000 | 2 attempts, ~4 s | Both attempts get a full budget |
| 2000 | 2000 | 1.0 attempts | Second attempt starts with ~0 ms left |
| 5000 | 10000 | 2 attempts, ~10 s | Second attempt may be cut short |
| 5000 | 4000 | Rejected by validation | First attempt can exceed the budget |

The bundled example config uses 2000/5000, which leaves roughly one second of
slack after two attempts. That slack is intentional: it absorbs scheduling and
connection setup without turning a retry into a guaranteed timeout.

## What happens when the budget expires

- The attempt's context is cancelled, `RoundTrip` returns
  `context.DeadlineExceeded`, and `classifyError` maps it to `504`
  `upstream_timeout`.
- The retry check runs only when `budgetCtx.Err() == nil`. An expired budget can
  never start another attempt, even though `replayableError` would otherwise
  consider a deadline replayable.
- The response is the same `504` whether the attempt timeout or the overall
  budget fired. The distinction is visible in the attempt duration histogram:
  values clustered at `attempt_timeout_ms` mean a hanging single attempt;
  a request-level histogram tail at `backend_timeout_ms` means the budget, not
  the attempt, was the limit.

## Interaction with connection setup

The transport's dialer has its own 5 s timeout. That value does not override the
attempt timeout: `DialContext` respects the request context, so a 2 s attempt
cannot spend 5 s connecting. The dial timeout is a backstop for code paths that
do not carry the request context.

## Health probes are separate

`health.timeout_ms` is checked against `health.interval_ms` (a probe may not
outlive its interval), but it has no relationship with routing timeouts. A probe
can be slower than a request attempt and still be correct: probes are GETs to a
cheap endpoint, while real traffic may be heavier.

## Practical guidance

- Set `attempt_timeout_ms` from the upstream's p99, not from optimism. A proxy
  timeout shorter than normal upstream latency converts success into `504`.
- Leave `backend_timeout_ms` at two to three times the attempt timeout when
  retries are enabled, and confirm the client's own timeout is larger still.
- Alerts should compare the request p99 with `backend_timeout_ms`; if they meet,
  the budget is the error source, not the upstream.

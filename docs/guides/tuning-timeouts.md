# Tuning timeouts

Timeouts are the settings most likely to turn a healthy backend into an error
page. This guide gives a procedure rather than a number, because the right value
depends on the backend's latency distribution.

## The three knobs

| Setting | Bounds | Typical |
| --- | --- | --- |
| `routing.attempt_timeout_ms` | One upstream attempt | 1–3× backend p99 |
| `routing.backend_timeout_ms` | All attempts plus retries | ≥ (retries + 1) × attempt |
| `health.timeout_ms` | One probe | ≤ health interval; 1 s is common |

## Step 1: measure the backend

Use its own metrics, not the gateway's, to avoid measuring through the thing
you are tuning.

```bash
curl -s localhost:9001/metrics | grep 'http_request_duration'
```

If the backend has no metrics, start with the gateway's attempt histogram after
a representative traffic period:

```promql
histogram_quantile(0.99,
  sum by (le, backend) (rate(gatehouse_upstream_attempt_duration_seconds_bucket[5m])))
```

## Step 2: set the attempt timeout

Rule: `attempt_timeout ≈ p99 × 2`, with a floor of a few hundred milliseconds.

| Backend p99 | Attempt timeout |
| --- | --- |
| 20 ms | 100 ms |
| 150 ms | 500 ms |
| 800 ms | 2000 ms |
| 3 s | 5000 ms |

Too low converts success into `504`. Too high means a hung backend consumes the
whole client budget before the retry can help.

## Step 3: budget for retries

The client waits at most `backend_timeout_ms`. To give every configured attempt
a full timeout:

```text
backend_timeout_ms >= (max_retries + 1) × attempt_timeout_ms
```

| max retries | attempt | Minimum backend | Recommended |
| --- | --- | --- | --- |
| 0 | 2000 | 2000 | 2500 |
| 1 | 2000 | 4000 | 5000 |
| 2 | 1000 | 3000 | 4000 |
| 3 | 500 | 2000 | 3000 |

Validation only enforces `backend >= attempt`. A configuration with
`max_retries: 2`, `attempt: 1000`, `backend: 1500` is accepted and can never
perform the second retry; the third attempt starts with an expired budget.

Always confirm the client's own timeout is larger than `backend_timeout_ms`.
Otherwise the client gives up first and the retry policy is invisible.

## Step 4: align health timing

```text
ejection time   ≈ unhealthy_threshold × interval_ms
re-admission     ≈ healthy_threshold × interval_ms
```

With the defaults (3 × 2 s and 2 × 2 s):

- A dead backend keeps receiving traffic for about 6 seconds after it dies.
- A recovered backend is out of rotation for at least 4 seconds after recovery.

Lower the interval for faster detection, at the cost of more probe traffic.
Keep `health.timeout_ms <= health.interval_ms`; validation enforces it because a
probe that outlives its interval would pile up.

Probe timeouts should be shorter than the routing attempt timeout: a probe is a
cheap GET, and a probe that takes as long as a real request is not measuring
reachability, it is measuring load.

## Step 5: make `Retry-After` coherent

- `503 circuit_open` sends `Retry-After: 1`.
- `429 rate_limited` sends the token refill estimate plus one second.

Neither is related to `attempt_timeout_ms`. A client that honours `Retry-After`
will back off correctly even if the gateway's internal timeout is much shorter.

## Common mistakes

| Mistake | Symptom | Fix |
| --- | --- | --- |
| Attempt timeout below p99 | `504` spikes under normal load | Raise to 2× p99 |
| Backend timeout equal to attempt with retries | Retries never run | Budget for all attempts |
| Health timeout longer than interval | Validation error | Lower probe timeout |
| Health interval too slow | Dead backend serves errors for seconds | Lower interval or threshold |
| Client timeout below backend budget | Clients disconnect before retries finish | Raise client timeout or lower budget |
| No retries but a retry status list | `retry_on_status` has no effect | Set `max_retries` if retries are intended |

## Verifying a change

1. Apply on one replica if possible.
2. Watch `gatehouse_http_request_duration_seconds` p99 and the `5xx` ratio for
   at least one traffic cycle.
3. Watch `gatehouse_retries_total{reason="attempts_exhausted"}`; a rise means
   the budget is cutting retries short.
4. Compare `gatehouse_upstream_attempt_duration_seconds` p99 with the configured
   attempt timeout. Values clustered at the timeout mean hanging, not slow.

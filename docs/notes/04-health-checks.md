# Health checks

Health checking is active: the gateway probes each backend on an interval
instead of waiting for client requests to fail. Passive signals always arrive
after a client has already been hurt, so they are only a second opinion in the
proxy path.

A target starts **healthy**. Assuming the worst until the first probe completes
would fail every request during the seconds after boot, which is exactly when a
new instance has no traffic to spare. A genuinely dead instance is ejected after
`unhealthy_threshold` failed probes — a few seconds of errors at most, traded
for a clean start.

The callback flips the `Upstream` flag, which the balancer and `/status` read.
Nothing else caches health.

## The probe

- Method `GET`, `User-Agent: gatehouse-health/1`.
- URL is the backend base URL joined with `health_path` (default `/healthz`).
- Any status in `[200, 399]` is a success; everything else, including a
  transport error, is a failure.
- The response body is drained and closed. Leaking a probe body every interval
  would exhaust connections on a long-running gateway.
- Each probe carries its own timeout (`health.timeout_ms`), independent of the
  routing timeouts.

The probe path is a separate knob per backend: an application may expose
readiness somewhere other than `/healthz`, and the gateway should not force a
path convention on it.

## Hysteresis

Two counters, both consecutive:

| Transition | Requirement |
| --- | --- |
| healthy → ejected | `unhealthy_threshold` consecutive failures |
| ejected → healthy | `healthy_threshold` consecutive successes |

Any opposite result resets the corresponding streak, which is what makes the
counters consecutive rather than cumulative. Defaults are 3 failures and 2
successes, biasing towards keeping a suspect instance in rotation: one extra
probe of unwanted traffic is cheaper than flapping.

Every flip increments `transitions` in the snapshot and invokes the callback
outside the target lock. Calling back while holding the lock would risk a
deadlock against the balancer reading the same state.

## Scheduling

`health.Runner` probes immediately at start and then every interval, so the
first verdict does not wait a full period. Probes for different targets run
concurrently; one hanging backend must not delay the verdict for the rest of the
fleet. The runner stops when its context is cancelled, which is how shutdown and
reload retire the old probe set.

## Reading the state

`/status` embeds one snapshot per backend:

| Field | Meaning |
| --- | --- |
| `name`, `url` | Backend identity and the exact probe URL. |
| `healthy` | Current verdict. |
| `last_status` | HTTP status of the last probe, `0` if it never got a response. |
| `last_error` | `connection refused`, `probe returned 503`, a timeout, or empty. |
| `last_check` | When the last probe finished. |
| `consecutive_successes`, `consecutive_failures` | The hysteresis streaks. |
| `transitions` | How many times the verdict flipped since start. |

`url` is the probe URL, not the base URL. When debugging a failing probe, the
difference between `/healthz` and the configured `health_path` is usually the
answer.

## Tuning

- `timeout_ms` must be below `interval_ms`, otherwise probes overlap and two
  verdicts for the same target race.
- Intervals shorter than a second buy little: ejection already needs several
  consecutive failures, so detection time is roughly
  `unhealthy_threshold x interval`.
- Disabling health removes ejection entirely. Breakers still isolate an upstream
  after real request failures, but clients pay for the discovery.

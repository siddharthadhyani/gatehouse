# Circuit breakers

A breaker per upstream stops the gateway from hammering an instance that is
already failing. The property that matters is not "reject after N errors" — it
is that recovery is probed with a small, bounded amount of real traffic. Without
that, an upstream that recovers mid-outage receives a thundering herd one
timeout later.

States are exported as strings for `/status` and metrics:

| State | Behaviour |
| --- | --- |
| `closed` | Traffic flows normally. |
| `open` | Every request is rejected without contacting the upstream. |
| `half_open` | A bounded number of trial requests is allowed through. |

Options come from configuration: `failure_threshold`, `open_for_ms` and
`half_open_permits`. `Now` is injectable so tests do not sleep.

## Closed → open

While closed, every failed attempt increments a consecutive failure counter; a
success resets it to zero. When the counter reaches `failure_threshold`, the
circuit opens and records the opening time.

What counts as a failure is decided by the proxy, not the breaker:

- A transport error is a failure.
- A `5xx` response is a failure.
- Any other response, including a forwarded `4xx`, is a success from the
  breaker's point of view: the upstream answered correctly, the request was
  wrong.

The breaker has no opinion about individual status codes; keeping that policy in
one place avoids two disagreeing definitions of "healthy".

## Open → half open → closed

While open, `Allow` rejects until `open_for_ms` has elapsed. The first call
after the cooldown moves the circuit to half open and is granted the first trial
permit. `/status` may also advance the state without traffic, which is what
makes the transition observable in metrics during a quiet period.

Half open hands out at most `half_open_permits` concurrent permits. Everything
else is rejected fast rather than queued, because a queue in front of a broken
upstream only adds latency to the failure.

Trial outcomes:

- **Success** closes the circuit and clears the failure counter. One confirmed
  success is enough; requiring more would keep the breaker shut while the
  upstream is demonstrably healthy.
- **Failure** reopens the circuit with a fresh cooldown. A flapping upstream is
  probed once per `open_for_ms` instead of continuously, and the trial permit is
  returned either way.

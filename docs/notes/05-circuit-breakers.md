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

# Cold start and health hysteresis

A fresh process, a reloaded process, and a process whose backends just recovered
all face the same question: what should the balancer believe before the first
probe completes?

The answer here is **healthy**.

```go
up.healthy.Store(true)   // proxy.NewUpstream
healthy: true,           // health.NewTarget
```

## Why optimistic startup

Assuming unhealthy until proven otherwise sounds safer, but it fails at the
worst moment: the seconds after a deploy, when a fresh instance has no other
traffic to spare and every request would get a `503` until a probe interval
elapsed. A process that is up but refuses all traffic is not more available than
one that tries and fails.

The failure mode is a wrong verdict for at most
`unhealthy_threshold × interval` — 6 seconds with the default 3 × 2 s. That is
bounded and visible in `/status`, where `consecutive_failures` climbs before the
`healthy` flag flips.

## Hysteresis, not a single threshold

Ejection and re-admission use different counters:

| Transition | Requires |
| --- | --- |
| Healthy → unhealthy | `unhealthy_threshold` consecutive failed probes |
| Unhealthy → healthy | `healthy_threshold` consecutive successful probes |

A success clears the failure streak and vice versa. Without that reset, a
backend that failed twice, recovered, then failed once would be ejected on a
threshold of 3, even though it has not failed three times in a row. Without
separate thresholds, an instance that flaps once per interval would oscillate in
and out of rotation on every probe.

## Probes run immediately, then on a ticker

`Runner.Run` calls `probeAll` before starting its ticker. A gateway that waits a
full interval for its first probe spends that interval trusting a backend it has
not checked. Starting with a probe shortens the cold-start window without
changing the optimistic default.

`probeAll` runs one goroutine per target and waits for all of them, so a hanging
backend cannot delay the verdict for the rest. Each probe has its own timeout
derived from the runner's context.

## What counts as healthy

The probe is a `GET` to `health_path` (default `/healthz`).
`2xx` and `3xx` are healthy; anything else, and any transport error, is a
failure. The probe client keeps Go's default redirect behaviour (up to ten
hops), so the status that matters is the final one; a redirect to a login page
that ends in `200` is therefore counted as healthy even though the backend is
misconfigured. That is a known limitation of a shallow probe.

Probe responses are drained and closed. Leaking a response body every two
seconds is a slow connection leak that only appears after days.

## Reload resets the verdict

`Reload` builds a new fleet, and every new `Upstream` starts healthy. A backend
that was ejected before the reload is trusted again immediately, then re-probed
on the new runner's schedule. This is the documented trade-off of rebuilding
rather than carrying state: no half-initialised fleet, but a short window where
a known-bad backend can receive traffic.

Operators reloading during an incident should expect one
`unhealthy_threshold × interval` window of retries against a known-bad instance.

## Readiness is stricter than health

`GET /readyz` is `200` only when at least one upstream is currently healthy.
With the optimistic start, that means a fresh process is ready before any probe
has run. The alternative — ready only after a successful probe — would make a
deploy wait on an external service and turn a slow backend into a failed
rollout. Liveness (`/healthz`) never depends on upstreams at all.

## Observability

Per-target detail is in `/status`:

```json
{
  "name": "api-1",
  "healthy": true,
  "last_status": 200,
  "consecutive_successes": 14,
  "consecutive_failures": 0,
  "transitions": 1
}
```

`transitions` counting up is the signal that a backend is flapping. A steady
`last_error` with a stable `healthy: true` means the failures have not yet
reached the ejection threshold.

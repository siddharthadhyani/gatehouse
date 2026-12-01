# Load balancing

Every attempt picks an upstream through `Balancer.Pick`. The contract is small
and shared by both strategies:

- Unhealthy upstreams are never chosen.
- An exclusion set is honoured, which is how a retry avoids the instance that
  just failed.
- A nil result means "no eligible upstream"; the proxy turns that into a `503`
  with a stable error code rather than a panic or a request to nowhere.

Upstream health is a flag on the `Upstream` itself, flipped by the active health
checker's callback. The balancer therefore shares one view of the fleet with the
health checker and the admin surface: there is no second source of truth to
drift.

`Pick` takes the balancer lock for the duration of the selection. That is cheap
because selection is O(backends) arithmetic, and it keeps the smooth
round-robin accumulator correct without an atomic per backend.

## `round_robin`: smooth weighted round robin

This is the nginx algorithm, not `index++ % len(upstreams)`.

Each eligible candidate accumulates its weight into a per-backend counter. The
largest counter wins and is then charged the total weight of the candidates.
The result is a fair interleaving even for weights that do not divide the fleet
size.

With weights `5:1:1` the picks repeat as:

```text
A A B A C A A
```

Five A's, one B and one C per cycle, spread out instead of front-loaded. A naive
modulo over a prepared weighted list would either need a much longer sequence or
starve the small backends for stretches at a time.

The `current` slice is parallel to the upstream list and is reset by `Replace`,
so a reload starts from a clean, fair state.

## `least_conn`: fewest in-flight requests

The healthy upstream with the smallest in-flight count wins. This adapts to
instances that are running hot for reasons health probes cannot see, such as a
slow dependency touched by only some requests.

Two details keep it from being pathological:

- In-flight counts are incremented around `RoundTrip` only, not for the whole
  handler, so the number approximates upstream concurrency rather than gateway
  residency.
- Ties rotate. When several candidates share the minimum load, the balancer
  advances a turn counter and picks among them, so a fleet of equally loaded
  instances still spreads traffic evenly instead of all landing on the first
  one.

Selection is O(backends) and allocation-free in the common case.

## Weights, retries and reload

- Weights bias `round_robin` only. `least_conn` ignores them deliberately:
  mixing weight and load would need a normalised score whose tuning is not
  obvious to an operator reading a config file.
- A retry passes the set of already-tried upstreams as the exclusion set, so one
  client request never hits the same instance twice. Combined with
  `max_retries`, the worst case is `1 + max_retries` distinct backends.
- `Replace` swaps the upstream slice atomically. In-flight requests keep their
  own `*Upstream`, so a reload cannot invalidate a request that is already
  forwarding. Breaker and health state are rebuilt with the new fleet, which is
  the documented trade-off: a reload never leaves a half-initialised mix.
- Exhausting the eligible set produces `503`: `upstream_unreachable` when
  attempts were made, `all_upstreams_unavailable` when there was nothing to try.

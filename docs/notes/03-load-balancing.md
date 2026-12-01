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

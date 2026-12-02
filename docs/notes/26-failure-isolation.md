# Failure isolation

The gateway stacks five protections. They overlap on purpose, and each one
answers a different question.

| Layer | Question | Applied |
| --- | --- | --- |
| Attempt timeout | Is one attempt taking too long? | Per attempt |
| Retry with exclusion | Can another instance do better? | Per request |
| Circuit breaker | Are real requests succeeding on this instance? | Per upstream |
| Health ejection | Is the instance reachable at all? | Per upstream, background |
| Rate limit | Is one client consuming too much? | Per client, before proxying |

None of them is sufficient alone, and none of them can substitute for the
others.

## Why health checks are not enough

A shallow `GET /healthz` can succeed while `POST /orders` fails because a
database is down. The probe answers "is the process listening", not "can it do
its job". Only the breaker sees real request outcomes, so it is the layer that
catches dependency failures. This is why the two overlap instead of one being
redundant.

## Why the breaker is not enough

A breaker needs traffic to notice a failure, so the first requests after an
outage are the ones that pay. Health checks notice an unreachable instance
before clients do, but only if the instance is genuinely down. The breaker's
half-open probe exists to avoid a thundering herd when the instance returns;
health hysteresis exists to avoid flapping on a single failed probe.

## Retry exclusion is what keeps a retry from making things worse

A retry that lands on the same failing instance turns one failure into
`1 + max_retries` failures and doubles the load on the instance already
struggling. `Balancer.Pick` takes the set of tried upstreams and skips them, so
the worst case is a different instance every time.

If the fleet has one backend, `max_retries` is effectively zero: the only
eligible instance is excluded and the proxy returns `503`
`upstream_unreachable`. That is the correct outcome; retrying into the same
socket would not help.

## What is shared, and therefore not isolated

- **The transport and its connection pool.** A poisoned connection (for
  example, a half-closed socket the upstream has not noticed) can affect the
  next request to that host. Go's transport retries idempotent requests on a
  reused connection once; the gateway's own retry policy is a second layer.
- **DNS.** All upstreams of one hostname share resolution. A DNS failure looks
  like a transport error on every instance at once.
- **The process.** A panic is recovered, but a runtime OOM or a deadlock takes
  every route down. There is no per-route isolation because there is one route.
- **The event loop of each client connection.** A slow client holds a
  connection and a response buffer; it does not hold an upstream connection
  after the copy completes.

## Blast radius by failure

| Failure | Blast radius |
| --- | --- |
| One backend hangs | Requests routed there hit `504`; retry moves on; breaker opens after the threshold |
| One backend refuses connections | `502`, then breaker opens, then health ejects |
| Every backend returns `500` | Breakers open on all; clients get `503 circuit_open` |
| One client floods | Rate limiter rejects that key; other keys unaffected (subject to bucket cap) |
| Config file invalid on reload | Nothing changes; old config stays live |
| Admin listener unreachable | Public traffic unaffected; operators lose visibility |
| Metrics registry bug | Admin scrape fails; request path unaffected because observation is a no-op on the hot path |

## What to check in an incident

1. Is it one backend or all of them? `/status`, per-backend attempt metrics.
2. Is the failure transport-level or status-level? `outcome` label.
3. Are breakers open because the upstream is failing, or is the upstream
   failing because the breakers keep probing? `transitions`.
4. Is the rate limiter involved? `gatehouse_rate_limited_total` and the bucket
   count.
5. Is the client or the upstream slow? In-flight gauge versus attempt
   histogram.

The order matters: a rate-limit spike can look like an upstream outage if the
client retries aggressively, and a breaker storm can look like a traffic spike
if the half-open permit is too generous.

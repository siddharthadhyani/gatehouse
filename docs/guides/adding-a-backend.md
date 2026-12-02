# Adding a backend

Backends are a list in the config file. A reload replaces the fleet without
dropping connections, but it also resets health and breaker state, so the order
of operations matters.

## 1. Write the entry

```json
{
  "backends": [
    { "name": "api-1", "url": "http://10.0.0.11:8080", "weight": 1 },
    { "name": "api-2", "url": "http://10.0.0.12:8080", "weight": 1 },
    { "name": "api-3", "url": "http://10.0.0.13:8080", "weight": 1, "health_path": "/internal/health" }
  ]
}
```

Rules enforced by validation:

| Rule | Why |
| --- | --- |
| `name` is unique and non-empty | It is the metric and log label |
| `url` uses `http` or `https` and has a host | No accidental relative URLs |
| `url` has no query or trailing slash | Paths are preserved from the request; merging two queries is ambiguous |
| `weight` ≥ 0 (0 means 1) | Negative weights have no meaning |
| `health_path` starts with `/` | It is joined to the backend URL |
| At most 512 backends | Keeps health fan-out and admin output bounded |

`name` is a label in `gatehouse_upstream_attempts_total`. Renaming a backend
creates a new series; the old one stops updating but is not deleted. Keep names
stable.

## 2. Validate before reloading

The safest check is a reload, because it validates and applies in one step:

```bash
curl -s -X POST localhost:9090/reload
```

A `409` means nothing was applied; the response body contains every validation
error, not just the first. Fix and retry. A `200` means the new fleet is live.

If you want to validate without touching the running process, start a second
instance on different ports with the candidate file:

```bash
./bin/gatehouse -config /tmp/candidate.json
# config error is printed and the process exits non-zero
```

## 3. Confirm it is receiving traffic

```bash
curl -s localhost:9090/status | jq '.upstreams[] | {name, weight, healthy, health: .health.last_status}'
curl -s localhost:9090/metrics | grep 'gatehouse_upstream_attempts_total{backend="api-3"}'
```

If `healthy` is true but attempt counts stay at zero, the balancer is not
selecting it: check the strategy and the weights.

## Weights

Weights bias `round_robin` only. `least_conn` ignores them deliberately, so a
"canary at 10%" is a `round_robin` technique here.

```json
{ "name": "api-3", "url": "http://10.0.0.13:8080", "weight": 1 }
```

With `api-1: 5`, `api-2: 1`, `api-3: 1`, picks repeat `A A B A C A A` — smooth
weighted round robin, not a front-loaded block.

To canary a new instance, give it a small weight relative to the others, watch
its error ratio and latency in the per-backend metrics, then raise it.

## Health path

The default probe is `GET /healthz`, and only `2xx`/`3xx` count as healthy. If
the backend has no such route, either add one or point `health_path` at a cheap
`200` route. A probe that returns `404` ejects the backend after
`unhealthy_threshold` intervals, which looks like the gateway rejecting a
perfectly good server.

The probe is a shallow GET. It proves the process answers; it does not prove the
backend's dependencies work. The breaker covers that gap.

## Removing a backend

1. Set its weight to 0 (round-robin) or simply remove it in a low-traffic
   window. `least_conn` ignores weight, so removal is the only way to stop new
   picks there.
2. Reload. In-flight requests keep their `*Upstream` and finish; new requests
   use the new fleet.
3. Watch `gatehouse_inflight_requests` and the backend's in-flight count in
   `/status` until it reaches zero before terminating the instance.

Because reload rebuilds the fleet, removing and re-adding a backend resets its
breaker and health state. Do not use a reload as a way to "reset" a sick
backend; that only hides the symptom and re-trusts it immediately.

## Capacity check

Adding a backend does not add capacity if the limiter or a shared dependency is
the bottleneck. After a reload:

- Check that the request rate is spread across the new backend, not just
  accepted by it.
- Check per-backend attempt latency; a slow new instance will attract retries
  and looks like a gateway problem.
- Confirm the connection pool can grow: `MaxIdleConnsPerHost` is 128 per host,
  so more than 128 concurrent requests to one backend will open new connections
  rather than reuse.

## Rollback

Keep the previous config file. A rollback is another reload with that file,
subject to the same validation and the same state reset. Listener, logging,
metrics-path, and server-timeout changes are not applied by reload; see
`docs/notes/22-reload-semantics.md`.

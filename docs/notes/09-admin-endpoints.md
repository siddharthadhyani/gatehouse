# Admin endpoints

The operator surface lives on its own listener (`admin_listen`), never on the
public one. Validation enforces that the two addresses differ; publishing
`/status`, `/reload` or `/metrics` alongside client traffic would expose internal
topology and a control endpoint to the internet.

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/healthz` | GET | Liveness. |
| `/readyz` | GET | Readiness. |
| `/status` | GET | Runtime document. |
| `/metrics` | GET | Prometheus exposition, path configurable. |
| `/reload` | POST | Re-read the configuration file. |

The admin handler is wrapped in `Recover` and `RequestID`, so a panic becomes a
`500` and every response carries `X-Request-Id`. There is no built-in
authentication: the listener is protected by binding it to loopback or a private
interface, the same assumption nginx makes for `stub_status`. Putting it behind
an authenticating sidecar is the deployment's job.

## Liveness and readiness

`GET /healthz` answers `200` with `ok`. It only says the process is answering.
Liveness must not depend on upstream health: restarting the gateway cannot fix a
dead backend and would only drop in-flight requests.

`GET /readyz` answers `200` with `ready` when at least one upstream is healthy,
and `503` with the problem shape otherwise:

```json
{"error":{"code":"no_healthy_upstream","message":"every configured upstream is unhealthy","request_id":"..."}}
```

Readiness is a load-balancer signal, not a restart signal: remove the instance
from rotation, keep it running, and let the health checker re-admit upstreams.

`/readyz` counts health, not breaker state, so an upstream whose breaker is open
but whose probe passes still counts as ready. That is deliberate: the breaker is
a per-request protection and may be open for a dependency-specific reason.

## `/status`

A JSON document with `Cache-Control: no-store`, indented for humans:

| Field | Meaning |
| --- | --- |
| `version` | Build version injected by ldflags. |
| `uptime_seconds` | Seconds since the server was constructed. |
| `strategy` | Active balancing strategy. |
| `backends` | Number of configured upstreams. |
| `healthy_backends` | How many are currently eligible. |
| `upstreams` | One entry per backend. |
| `rate_limit` | Limiter counters, omitted when disabled. |

Each upstream entry carries `name`, `url`, `weight`, `healthy`, `inflight`, the
`breaker` state and a `health` snapshot (probe URL, last status, last error,
streaks, transitions).

`inflight` is incremented around the upstream round trip, so it approximates
upstream concurrency and is the value `least_conn` balances on. It is not the
number of requests parked in gateway middleware.

The document is built under a read lock and copies the fleet, so a concurrent
reload cannot produce a half-old, half-new view.

## `/metrics` and `/reload`

`GET /metrics` serves the Prometheus text format (`0.0.4`) with a
`Content-Type` that includes the version, plus `X-Request-Id`. Families are
sorted by name and series by label set, so two scrapes of an unchanged registry
are byte-identical and configuration diffs stay readable. A metric family with
no observations yet is omitted rather than emitted empty.

`POST /reload` re-reads the file and returns `200 {"reloaded":true}` on success.
On failure it returns `409` with code `reload_failed` and the validation text,
and **the previous configuration stays live** — a failed reload is never
half-applied.

What applies on reload:

- backends, routing, breaker, health and rate-limit settings;
- the handler behind an indirection, so in-flight requests finish against the
  configuration they started with;
- metrics settings, including the path.

What does not:

- `listen` and `admin_listen`. Rebinding a listener means closing it and
  dropping connections, so the reload is rejected with `restart required`
  instead of pretending otherwise.

`SIGHUP` triggers the same path. It is deliberately separate from `SIGTERM` and
`SIGINT`: reload must not be able to stop the process.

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

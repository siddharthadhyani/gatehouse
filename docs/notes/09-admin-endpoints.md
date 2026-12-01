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

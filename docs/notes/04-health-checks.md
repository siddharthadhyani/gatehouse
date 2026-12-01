# Health checks

Health checking is active: the gateway probes each backend on an interval
instead of waiting for client requests to fail. Passive signals always arrive
after a client has already been hurt, so they are only a second opinion in the
proxy path.

A target starts **healthy**. Assuming the worst until the first probe completes
would fail every request during the seconds after boot, which is exactly when a
new instance has no traffic to spare. A genuinely dead instance is ejected after
`unhealthy_threshold` failed probes — a few seconds of errors at most, traded
for a clean start.

The callback flips the `Upstream` flag, which the balancer and `/status` read.
Nothing else caches health.

## The probe

- Method `GET`, `User-Agent: gatehouse-health/1`.
- URL is the backend base URL joined with `health_path` (default `/healthz`).
- Any status in `[200, 399]` is a success; everything else, including a
  transport error, is a failure.
- The response body is drained and closed. Leaking a probe body every interval
  would exhaust connections on a long-running gateway.
- Each probe carries its own timeout (`health.timeout_ms`), independent of the
  routing timeouts.

The probe path is a separate knob per backend: an application may expose
readiness somewhere other than `/healthz`, and the gateway should not force a
path convention on it.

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

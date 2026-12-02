# Reload semantics

`SIGHUP` and `POST /reload` both call `Server.Reload`, which re-reads the config
file, refuses listener changes, and swaps in a newly built handler graph.

The important detail is not the happy path. It is **which fields actually take
effect**, because a reload that reports success for a setting it cannot apply is
worse than a rejection.

## What reload definitely applies

| Area | Effect |
| --- | --- |
| `backends` | New fleet, names, URLs, weights, base paths |
| `routing` | Strategy, retry count, retry statuses, attempt and backend timeouts |
| `breaker` | New breakers with the configured thresholds |
| `health` | New targets, interval, timeout, thresholds; runner restarted |
| `rate_limit` | Limiter rebuilt (counters reset), or removed if disabled |
| `server.trusted_proxies` | New resolver, which changes client IP and limiter keys |
| `server.shutdown_grace_seconds` | Read at shutdown time, so a reload does apply it |

Because the graph is rebuilt, all breaker, health, and limiter state starts
fresh. In-flight requests finish against the old graph; new requests use the new
one.

## What reload accepts but does not apply

These fields are validated and stored, but the machinery that consumes them is
constructed once in `server.New`:

| Field | Why it does not change |
| --- | --- |
| `server.read_header_timeout_seconds` | Set on `http.Server` at construction |
| `server.idle_timeout_seconds` | Same |
| `server.max_header_bytes` | Same |
| `metrics.enabled` / `metrics.path` | Admin mux is built once with the startup config |
| `log.level` / `log.format` | Logger is built in `main` before the server exists |

A reload does not fail for these. The file is valid, `configuration applied` is
logged, and the old behaviour continues. That is a silent no-op, and it is
called out here rather than hidden.

The honest operator workflow is: change those fields, then restart. The runbook
says listener changes require a restart; the table above extends that rule to
server timeouts, metrics exposition, and logging.

Making them apply is possible — rebuild the admin mux, replace the server
handlers, swap the logger's level via `slog.LevelVar`. Each is a real change with
its own concurrency story, and none is required for correctness today.

## Listener changes are rejected

```go
if next.Listen != current.Listen || next.AdminListen != current.AdminListen {
    return fmt.Errorf("reload: listen/admin_listen changed ...; restart required")
}
```

Rebinding means closing the old listener, which drops connections. Reporting
that as a successful reload would be a lie. `POST /reload` returns `409` with the
error text; the old config stays live.

## Failure is atomic

`Reload` loads and validates the file first. If either step fails, nothing is
applied: no new balancer, no cancelled runner, no partially swapped config.
`apply` itself can still fail while building upstreams (for example, a URL that
validation accepted but `url.Parse` rejects). It builds before taking the server
lock, so a failure leaves the old graph untouched.

The log line to look for:

- `configuration applied` — success.
- `reload failed, keeping the previous configuration` — the file was rejected.
- `reload rejected` — the admin endpoint's own log, with the same error.

## State reset is the price of a clean swap

`apply` creates a new balancer and new upstream objects. Health verdicts,
breaker states, in-flight counts, and limiter buckets do not carry over. The
alternative — copying state between generations — has to answer what a bucket
means when its key space or rate changed, and what a half-open breaker means
when its threshold changed. Rebuilding answers all of those with "no state",
which is predictable and testable.

In-flight requests are unaffected: each holds its own `*Upstream` and its own
handler chain.

## Metrics survive

The registry is created once and shared across reloads, so counters are
cumulative for the process, not per configuration generation. That is the right
choice for rate queries, but it means a reload is not a way to reset metrics.
Breaker and limiter counters exposed through `/status` do reset, because those
objects are new.

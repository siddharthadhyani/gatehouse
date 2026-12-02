# Shutdown sequence

Shutdown is driven by `signal.NotifyContext` on `SIGINT` and `SIGTERM`. SIGHUP
is deliberately wired to a separate channel so a reload can never terminate the
process.

```text
SIGTERM
  └─▶ Run's ctx cancelled
        ├─ log "shutdown requested"
        ├─ grace = current config shutdown_grace_seconds
        ├─ Shutdown(public) ─┐ concurrently
        ├─ Shutdown(admin)  ─┘
        ├─ on error: log "listener did not drain cleanly", Close()
        ├─ Close(): cancel health/limiter workers, close idle upstream conns
        └─ log "shutdown complete"
```

## What `http.Server.Shutdown` guarantees

- The listener is closed immediately, so new connections are refused.
- Idle keep-alive connections are closed.
- Active requests are allowed to finish.
- `Shutdown` returns when all active requests are done, or when its context
  expires.

Both listeners drain concurrently with the same deadline, so the total shutdown
time is bounded by `shutdown_grace_seconds`, not twice it.

## What happens at the deadline

If a request is still running when the grace context expires, `Shutdown`
returns an error with the outstanding connections. The gateway logs a warning
and calls `Close`, which forcibly closes them. The client sees a truncated
response or a connection reset; the process does not hang.

A forced close is not a `499` from the proxy's point of view. That code is
reserved for a client that cancelled its own request. A shutdown-cancelled
request simply ends when the connection dies.

## Background work stops in `Close`

`Close` cancels the health runner and limiter sweeper context, then calls
`transport.CloseIdleConnections`. Cancelling first means probes do not start
against a fleet that is about to disappear; closing idle connections releases
sockets without waiting for the OS.

`Close` is idempotent: `healthCancel` is set to nil under the lock, so a second
call is a no-op. `Run` calls it after draining, and the error path calls it
before returning.

## Exit codes

| Situation | Result |
| --- | --- |
| `SIGTERM` / `SIGINT`, drain succeeds | `run` returns nil, exit `0` |
| `SIGTERM` / `SIGINT`, drain times out | Warning logged, forced close, exit `0` |
| A listener fails to bind | Error returned from `Run`, `main` exits `1` |
| Config fails to load | Error printed to stderr, exit `1` |

A drain timeout is not treated as a process failure: the operator asked it to
stop, and it stopped. The warning is the signal that the grace period was too
short, not that the binary should report failure to a supervisor.

## A second signal kills immediately

`signal.NotifyContext` stops handling the signal after the context is
cancelled, restoring the default disposition. A second `SIGINT` therefore
terminates the process without waiting for the grace period. That is the
standard escape hatch when a drain is stuck, and it is worth knowing before an
incident rather than during one.

## Reload during shutdown

`Reload` does not check whether the server is shutting down. A reload that
arrives after the drain begins can start a new health runner, which `Close` then
cancels; the new handler is never used because the listener is closed. The
window is small and the outcome is a cancelled goroutine, not a hung process.
Serialising reload against shutdown would need another lock and is not worth it
for an operator action that should not race a termination signal.

## Testing it

`TestEndToEndLifecycle` binds real sockets, drives traffic, waits for a dead
backend to be ejected, cancels the run context, and asserts that shutdown
returns inside the grace period. It is the only test that exercises the real
listener path rather than an `httptest` recorder.

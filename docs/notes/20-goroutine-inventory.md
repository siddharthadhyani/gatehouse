# Goroutine inventory

Every goroutine in the process has an owner and a stopping condition. This page
exists so a leak has somewhere to be spotted before it becomes a pprof session.

## Long-lived goroutines

| Goroutine | Started by | Stops when |
| --- | --- | --- |
| Public `ListenAndServe` | `Server.Run` | Listener closed during shutdown |
| Admin `ListenAndServe` | `Server.Run` | Listener closed during shutdown |
| Signal loop | `main.run` | Context cancelled (SIGHUP is handled inside the same loop) |
| Health runner | `Server.apply` | `healthCancel` called on reload or `Close` |
| Limiter sweeper | `Server.apply` | Same context as the health runner |
| `Run`'s waiter | `Server.Run` | Returns after both listeners drain |

The health runner and limiter sweeper share one context. That is why `Reload`
and `Close` can stop both with a single cancel, and why enabling rate limiting
without health checks still gets a sweeper.

## Per-probe goroutines

`health.Runner.probeAll` starts one goroutine per target and waits on a
`sync.WaitGroup` before returning. The count is bounded by the number of
backends (at most 512 by validation), and no probe outlives the wait: each
goroutine gets a context with the configured probe timeout.

The wait matters. Without it, a slow backend would leave a goroutine behind on
every tick, and a gateway with one hanging backend would accumulate them at
`1 / interval` until the process died.

## Per-request goroutines

`net/http` starts one goroutine per connection and runs the handler there. The
proxy does not start any of its own; retries are a loop, not a fan-out. That is
a deliberate simplicity choice: a retry that races two attempts would need
hedging, cancellation of the loser, and a policy for which response wins.

`http.Transport` owns internal goroutines for connection management and HTTP/2
streams. They are bounded by the transport's connection limits and are not
visible to the gateway.

## Cancellation paths

```text
SIGTERM ──▶ Run(ctx) cancelled ──▶ Shutdown ──▶ Close ──▶ healthCancel
SIGHUP  ──▶ Reload ──▶ apply ──▶ oldCancel ──▶ old runner returns
POST /reload ──▶ same as SIGHUP
```

A reload does **not** restart the process, the listeners, or the transport. It
replaces the handler and background workers. The old runner is cancelled before
the new one starts, so two generators never probe the same fleet.

## What a leak would look like

- **Health runner:** `transitions` frozen and `last_check` stuck in `/status`
  while the process is up. The runner was cancelled and never restarted.
- **Limiter sweeper:** bucket count climbing without bound and
  `gatehouse_ratelimit_evictions_total` flat. The sweeper is not running.
- **Per-request:** `gatehouse_inflight_requests` growing and never returning to
  zero. A handler is blocked on an upstream that ignores context cancellation.
- **Probe:** goroutine count grows with uptime but not with traffic. A probe is
  hanging past its timeout, which should be impossible because the probe client
  has a timeout and the context is bounded.

`go tool pprof http://127.0.0.1:9090/debug/pprof/goroutine` is not wired up;
the admin mux does not import `net/http/pprof`. Adding it is a one-line import
and a deliberate exposure decision, not something to enable by default.

## Why there is no worker pool

The gateway does no background work per request after the response is written.
Access logging, metrics, and retries all happen on the request goroutine.
A worker pool would add a queue, a backpressure policy, and a new failure mode
(lost logs under load) to save nothing measurable.

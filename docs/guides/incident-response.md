# Incident response

Written for the first five minutes. The goal is to find out whether the problem
is the gateway, one backend, or every backend — in that order, using three
commands.

## Triage

```bash
curl -s localhost:9090/healthz          # is the process alive?
curl -s localhost:9090/readyz           # is any backend usable?
curl -s localhost:9090/status | jq .
```

| Result | Reading |
| --- | --- |
| `/healthz` fails | The gateway is down or the admin listener is unreachable. Check the process and its port. |
| `/healthz` ok, `/readyz` 503 | Every backend is ejected. The gateway is healthy; the fleet is not. |
| Both ok, clients still failing | Per-request failures: timeouts, breakers, rate limiting, or a bad path. |
| `/status` unreachable but traffic works | Admin listener or network problem; public path may still be fine. |

## If every backend is ejected

1. Check `health.last_error` for each upstream in `/status`.
2. `connection refused` on all → backends are down, DNS is broken, or a network
   policy changed. The gateway cannot fix this; do not restart it.
3. `probe returned 404` → the health path is wrong. Fix the config and reload.
4. `context deadline exceeded` on all → probes are timing out because the
   backends are overloaded. Check their latency before blaming the gateway.

Mitigation: fix or restart backends, or point `health_path` at a working route.
A gateway restart does not help and drops in-flight traffic.

## If breakers are open but probes pass

This is the dependency-failure signature: `/healthz` is shallow, real requests
need a database that is down.

1. Look at the backend's own logs for the same window.
2. Check `gatehouse_upstream_attempts_total{outcome="server_error"}` per backend.
3. Confirm the retry policy: a `POST` without `Idempotency-Key` is not retried.
4. If the backend is recovering, breakers close after one confirmed success per
   half-open trial. Do not force-reset them repeatedly; that re-sends traffic to
   a backend that is still failing.

Mitigation options, in order: fix the backend dependency, remove the failing
backend from the pool, or reduce traffic. Raising `failure_threshold` only hides
the failure.

## If clients see 504s

1. Compare `gatehouse_upstream_attempt_duration_seconds` p99 with
   `attempt_timeout_ms`.
2. Clustered exactly at the timeout → hanging, not slow. Check the backend's
   thread/connection state.
3. Spread below the timeout but with a long tail → genuine slowness. Check
   backend resource saturation.
4. Check `gatehouse_retries_total{reason="attempts_exhausted"}`: the budget may
   be cutting retries short.

Do not raise timeouts during an incident unless you have confirmed the backend
is merely slow. Raising them against a hung backend just makes clients wait
longer for the same failure.

## If clients see 429s

1. `gatehouse_rate_limited_total` by `key_type`.
2. Check `rate_limit.key`. Behind a load balancer, an `ip` key buckets every
   client by the balancer's address unless its range is in
   `server.trusted_proxies`.
3. Check the bucket count and evictions in `/status`.
4. If the limit is wrong, reload a corrected config. The limiter resets, so the
   first burst after a reload is allowed again.

## If only some requests fail

Look for a request-shape pattern:

| Pattern | Likely cause |
| --- | --- |
| Large `POST`/`PUT` fails | Body over 256 KiB, streamed, not retried |
| `POST` fails but `GET` works | No retry without `Idempotency-Key`; upstream error passed through |
| One path fails | Backend route or base path; the gateway does not route by path |
| `502` after a deploy | `Host` rewrite rejected by a virtual host, or TLS trust |
| Intermittent `502` on idle connections | Upstream closes keep-alives before the gateway's 90 s idle timeout |

## Mitigations and their costs

| Action | Effect | Cost |
| --- | --- | --- |
| Remove a backend + reload | Stops new traffic to it | Resets health/breaker/limiter state for the whole fleet |
| Disable breakers + reload | Traffic flows to failing backends | Removes failure isolation; clients pay the timeout |
| Raise `max_retries` | More chances on a healthy instance | Multiplies load; bounded by the budget |
| Raise `failure_threshold` | Fewer open circuits | More failing requests reach clients before isolation |
| Disable rate limiting | Removes 429s | Removes edge protection entirely |
| Restart the gateway | Clears everything | Drops in-flight requests; does not fix upstreams |

## Communication

- Quote the `request_id`, not "the proxy is broken".
- Distinguish gateway health from backend health in every update.
- State which mitigation was applied and when; a reload changes breaker state,
  which changes the next set of symptoms.

## After

Collect:

1. `/status` from the incident window, if scraped.
2. `gatehouse_http_request_duration_seconds` and `5xx` ratio.
3. Retry reasons and per-backend outcomes.
4. The config revision that was live.
5. The exact sequence of reloads, restarts, and backend changes.

The postmortem question specific to this project is usually one of: was the
health path meaningful, was the timeout realistic, and did the retry policy hide
or amplify the failure?

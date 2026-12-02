# Trade-off ledger

Every design decision here has a cost. This page collects them in one place so a
future change can see what it is undoing, and an interviewer can see that the
costs were considered rather than discovered.

| Decision | Benefit | Cost | Revisit when |
| --- | --- | --- | --- |
| Hand-rolled proxy instead of `httputil.ReverseProxy` | Explicit control over retries, body replay, header hygiene, and error mapping | More code to maintain; must track HTTP semantics manually | The custom paths stop earning their keep, or a stdlib feature covers them |
| Standard library only | Auditable dependency tree; no supply-chain surface | Reimplements metrics, no router, no structured reload library | A dependency saves more risk than it adds |
| Idempotency-gated retries | Cannot duplicate a `POST` side effect | A `POST` without `Idempotency-Key` gets one attempt | Upstreams universally honour a dedup key and the contract is enforceable |
| 256 KiB replay cap | Bounded per-request memory | Large uploads are not retried | Bodies can be spooled to disk with a cleanup story |
| One budget for all attempts | Client worst case is `backend_timeout_ms` | Configured retries may not all run | Per-attempt budgets become more important than a hard client deadline |
| Optimistic health at startup | No cold-start `503` storm | Bad backend trusted for up to `threshold × interval` | Probes are cheap enough to run synchronously before listening |
| Active health + breaker | Reachability and real-request health are both covered | Duplicate state and two thresholds to tune | One signal proves sufficient in practice |
| Rebuild state on reload | No half-initialised fleet; simple swap | Breaker, health, and limiter state reset | State hand-off across generations is designed and tested |
| Per-attempt `Allow`/`Done` breaker permits | No lock held across I/O | A permit can be granted to a request that arrives during a failure burst | Trial permit accounting needs to be stricter |
| Smooth weighted round robin | Fair interleaving for uneven weights | O(backends) under one lock | Contention shows up in profiles at target scale |
| Least-connections ignores weights | One obvious meaning per strategy | Cannot express "this instance is bigger" for least-conn | Operators need weighted least-conn |
| 100 000 bucket cap | Bounded memory | Limits silently reset for evicted clients | Cardinality of clients is known to be lower |
| Client input never in metric labels | Scrape size cannot be driven by traffic | "Which path is slow" needs logs | A configured route name exists |
| Admin on a separate listener | Operator endpoints are not public by default | No auth; bind address is the only control | Admin needs to be reachable from a network without a proxy |
| No TLS termination | Simpler server, fewer certificate concerns | Cleartext client side; `X-Forwarded-Proto` always `http` | The gateway is the edge |
| No WebSocket support | No tunnel state, no upgrade edge cases | Real-time clients cannot use it | A backend needs upgrades |
| Fixed transport settings | No way to weaken TLS from config | No custom CA, no pool tuning | Private CA support is required |
| Synchronous access logging | No dropped logs under load | A blocking log sink adds request latency | Log volume or sink latency becomes a problem |
| Hand-rolled metric registry | One sitting to audit; no goroutines | No exemplars, no native histograms, no client library ecosystem | The metric surface grows beyond counters and histograms |

## Decisions recorded as ADRs

| ADR | Subject |
| --- | --- |
| `0001-hand-rolled-proxy.md` | Why not `httputil.ReverseProxy` |
| `0002-retry-policy.md` | Retries opt in by idempotency |
| `0003-metrics.md` | Why a hand-rolled registry |
| `0004-cardinality.md` | Labels never come from client input |

## How to use this table

- Before changing a decision, read the cost column and decide whether the cost
  still applies.
- If it does not, the change should update this row and, where relevant, the
  ADR.
- If a cost is discovered that is not listed, that is a documentation bug. The
  point of the ledger is that the trade-offs are known, not that they are
  favourable.

## Costs that are not acceptable long term

Three items would block production use for many teams, and the README says so:

1. No TLS termination.
2. No WebSocket upgrades.
3. Per-process rate limiting and breaker state, so N replicas allow N × the
   configured limit.

They are listed here rather than buried because a portfolio project that claims
to be production-ready without them is not credible.

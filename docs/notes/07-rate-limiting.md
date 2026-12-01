# Rate limiting

Per-client token buckets at the edge. Rejecting before forwarding keeps an
abusive client from consuming upstream capacity at all, which is the point of
limiting here rather than in the application.

A bucket is the right shape because real clients burst: it tolerates a spike up
to `burst` and enforces `requests_per_second` sustained. A fixed-window counter
would either allow double the rate across a window boundary or reject a
legitimate burst.

Defaults: `10` requests per second, burst `20`, disabled. The limiter is opt-in
because an edge limit is a policy decision for the deployment, not a default a
shared gateway should impose.

## Keys

| `rate_limit.key` | Bucket identity |
| --- | --- |
| `ip` | Resolved client IP, prefix `ip:`. |
| `header:<Name>` | Value of that header, prefix `h:`. |

With a header key, a missing header falls back to the client IP. Otherwise one
request could dodge the limiter by simply omitting the header. Two clients that
send the same header value share a bucket — by design for tenant-level limits,
and a surprise if the header is not actually unique.

The IP is the *resolved* client address, not the socket peer. Behind a load
balancer that means `server.trusted_proxies` must include the balancer, or every
client shares the balancer's bucket. This is the single most common
misconfiguration of an edge limiter, and it is silent: the limit works, it just
applies to the wrong population.

## Rejections

A limited request gets `429` with the standard problem body and a `Retry-After`
header. The wait is computed from the token shortfall, rounded up to whole
seconds with a minimum of one:

```text
Retry-After: 2

{"error":{"code":"rate_limited","message":"request rate exceeded for this client","request_id":"..."}}
```

Exemption is by path prefix, so `["/healthz", "/-/"]` exempts probes and any
internal endpoints under `/-/`. Exempt requests are not counted against any
bucket.

Counters are exposed in `/status` under `rate_limit`: `allowed`, `denied`,
`evictions` and `buckets`. `denied` climbing with `buckets` flat means one
client is misbehaving; both climbing means the limit is broadly too low.

## Memory, eviction and scope

Buckets are keyed by network-derived strings, so an unbounded map would be both
a slow memory leak and a DoS vector.

- Hard cap: 100 000 buckets (`DefaultMaxKeys`).
- A new key starts with a **full** bucket: the burst allowance is part of the
  contract, not a reward for arriving first.
- At the cap, the limiter first sweeps buckets that have refilled completely —
  a full bucket is indistinguishable from a missing one, so dropping it is
  lossless — then evicts the least recently seen bucket.
- The server also sweeps every minute, so idle buckets do not survive a quiet
  period.
- Evictions are counted in `gatehouse_ratelimit_evictions_total`. A forgotten
  client simply starts with a fresh full bucket, which is a limit bypass under
  pressure; watch that counter if the cap is ever approached.

Limits are per process. With N replicas the effective limit is N x configured,
and a reload rebuilds the limiter, so counters reset. Shared limiting needs
external state and is explicitly out of scope.

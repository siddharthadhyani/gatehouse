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

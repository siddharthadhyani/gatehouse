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

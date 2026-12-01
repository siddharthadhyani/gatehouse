# Configuration validation

Validation runs on every load and on every reload. It returns *all* problems at
once (`errors.Join`), because fixing a configuration one error per restart is a
bad use of an outage.

The rules fall into two groups: things that cannot work, and things that would
work while quietly removing a protection. Both are rejected.

## Listener and server

- `listen` and `admin_listen` must be set and must differ.
- `shutdown_grace_seconds`, `read_header_timeout_seconds` and
  `idle_timeout_seconds` must be positive. A zero grace period would drop every
  in-flight request on a deploy.
- `max_header_bytes` must be within `[4096, 1048576]`: below 4 KiB legitimate
  headers start failing, above 1 MiB the slowloris guard stops mattering.
- Every `trusted_proxies` entry must parse as an IP or CIDR. A typo here is
  security-relevant, so it fails the load instead of disabling trust silently.

## Routing

- `strategy` must be `round_robin` or `least_conn`. An unknown string is a typo,
  not a request for the default.
- `max_retries` must be within `[0, 10]`. Ten additional attempts is already
  beyond what any latency budget tolerates.
- `attempt_timeout_ms` must be at least `10`.
- `backend_timeout_ms` must be at least `attempt_timeout_ms`. Otherwise a retry
  can never start, and the configuration claims a capability it does not have.
- `retry_on_status` entries must be valid codes, and only `5xx` is accepted.
  Retrying a `4xx` repeats the same request against another instance and can
  duplicate side effects; the validator refuses the temptation.

## Metrics

- `metrics.path` must start with `/` when metrics are enabled. It is served on
  the admin listener, so this is about a working mux rather than exposure.

## Rate limit, breaker, health, log

Rate limiting:

- `requests_per_second` must be positive and `burst` at least `1` when enabled.
- `key` must be `ip` or `header:<Name>` with a non-empty name. The header
  variant is the documented escape hatch for API-key based tenants.

Breaker:

- `failure_threshold >= 1`, `open_for_ms >= 10`, `half_open_permits >= 1` when
  enabled. A threshold of zero would open the circuit on the first request
  forever, so it is invalid rather than "very aggressive".

Health:

- `interval_ms >= 50` and `timeout_ms >= 10`.
- `timeout_ms <= interval_ms`: a probe that can outlive its interval piles up
  goroutines and produces overlapping verdicts for the same target.
- Both thresholds must be at least `1`.

Log:

- `level` is one of `debug`, `info`, `warn`, `error`.
- `format` is `json` or `text`.

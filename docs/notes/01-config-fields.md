# Configuration field reference

The gateway reads one JSON document. There are no includes, no environment
substitution and no hidden defaults sprinkled through the code: every value that
changes behaviour is reviewable in a single diff, and an omitted key falls back
to `config.Defaults()` instead of becoming a zero value that disables a
protection.

This note is the field-by-field companion to `config/gatehouse.json`. The
numbers are explained where they matter; the operational consequences live in
the runbook.

## Top level

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `listen` | string | `":8080"` | Public listener that clients connect to. |
| `admin_listen` | string | `"127.0.0.1:9090"` | Private listener for probes, `/status`, `/metrics` and `/reload`. |

The two addresses must differ. A shared address would publish the operator
surface, and validation refuses the configuration rather than warning about it.

## `server`

Transport limits. None of them may be zero; the validator treats `<= 0` as a
mistake, not as "use the default".

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `shutdown_grace_seconds` | int | `15` | How long in-flight requests may finish after `SIGTERM`. |
| `read_header_timeout_seconds` | int | `10` | Slowloris guard: header read deadline. |
| `idle_timeout_seconds` | int | `60` | Keep-alive connection idle lifetime. |
| `max_header_bytes` | int | `1048576` | Request header size cap, within `[4096, 1048576]`. |
| `trusted_proxies` | []string | `[]` | CIDRs (or bare IPs) whose forwarding headers are believed. |

## `routing`

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `strategy` | string | `"round_robin"` | `round_robin` or `least_conn`. |
| `max_retries` | int | `0` | Additional attempts after the first, `[0, 10]`. |
| `attempt_timeout_ms` | int | `5000` | Deadline for one upstream attempt, at least `10`. |
| `backend_timeout_ms` | int | `10000` | Budget for the whole request, retries included. |
| `retry_on_status` | []int | `[502, 503]` | 5xx codes that may be retried on another upstream. |

`backend_timeout_ms` is the ceiling a client can observe, so it must be at least
`attempt_timeout_ms`. A retry needs room to happen, and validation says so.

## `metrics`

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `enabled` | bool | `true` | Serve Prometheus exposition on the admin listener. |
| `path` | string | `"/metrics"` | Path to serve; must start with `/`. |

Exposition is never on the public listener, whatever the path says.

## `rate_limit`

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | Enforce a per-client token bucket. |
| `requests_per_second` | float | `10` | Sustained refill rate per key. |
| `burst` | int | `20` | Bucket capacity, i.e. allowed spike. |
| `key` | string | `"ip"` | `ip` or `header:<Name>`. |
| `exempt_paths` | []string | `["/healthz", "/-/"]` | Prefixes that skip the limiter. |

The limiter defaults to off: an edge rate limit is a policy decision, not
something a gateway should apply on behalf of an application that has not asked
for it.

## `breaker`

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `enabled` | bool | `true` | Isolate failing upstreams. |
| `failure_threshold` | int | `5` | Consecutive failures that open the circuit. |
| `open_for_ms` | int | `5000` | Cooldown before a half-open trial. |
| `half_open_permits` | int | `1` | Concurrent trial requests allowed while probing. |

Breakers are on by default because they only ever subtract traffic from an
instance that is already failing. A single trial permit is enough to detect
recovery without giving a just-recovered upstream the full load at once.

## `health`

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `enabled` | bool | `true` | Probe upstreams actively. |
| `interval_ms` | int | `2000` | Time between probe rounds, at least `50`. |
| `timeout_ms` | int | `1000` | Per-probe deadline, at least `10` and at most the interval. |
| `healthy_threshold` | int | `2` | Consecutive successes needed to re-admit. |
| `unhealthy_threshold` | int | `3` | Consecutive failures needed to eject. |

The asymmetry is intentional: it is cheap to keep sending traffic to a suspect
instance for one extra probe, and expensive to flap an unstable one in and out
of rotation.

## `log`

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `level` | string | `"info"` | `debug`, `info`, `warn` or `error`. |
| `format` | string | `"json"` | `json` for pipelines, `text` for a terminal. |

Timestamps are always UTC RFC3339, and the JSON handler is the default so a log
shipper does not need a parser per replica.

## `backends`

Each entry is one upstream instance.

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `name` | string | required | Stable identifier used in metrics, logs and `/status`. |
| `url` | string | required | `http` or `https` origin, no query and no trailing slash. |
| `weight` | int | `1` when `0` | Relative share in round robin. |
| `health_path` | string | `"/healthz"` | Probe path override, must start with `/`. |

Names must be unique: they are the label that ties a backend's metrics, log
lines and health snapshot together. A duplicate would make two instances
indistinguishable exactly when an operator needs to tell them apart.

## Defaults to remember

`max_retries` starts at `0` and the rate limiter starts disabled; everything
else on this page is on with the values above. When in doubt, read
`internal/config/defaults.go` — it is the single source of truth and the
validator is written against it.

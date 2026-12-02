# Configuration reference

One JSON document, loaded with `-config`. Defaults are applied first, unknown
fields are rejected, trailing documents are rejected, and the result is
validated with every problem reported at once.

There is no include mechanism, no environment interpolation, and no remote
source. Anything that changes behaviour is in the file.

## Top level

| Field | Type | Default | Notes | Reload |
| --- | --- | --- | --- | --- |
| `listen` | string | `":8080"` | Public listener | No, restart |
| `admin_listen` | string | `"127.0.0.1:9090"` | Must differ from `listen` | No, restart |
| `backends` | array | required | At least 1, at most 512 | Yes |

## `server`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `shutdown_grace_seconds` | int | `15` | > 0 | Yes (read at shutdown) |
| `read_header_timeout_seconds` | int | `10` | > 0 | No |
| `idle_timeout_seconds` | int | `60` | > 0 | No |
| `max_header_bytes` | int | `1048576` | 4096–1048576 | No |
| `trusted_proxies` | string[] | `[]` | Each an IP or CIDR | Yes |

`trusted_proxies` controls whether `X-Forwarded-For` is believed. An empty list
means no proxy is trusted, so the socket peer is always the client. Behind a
load balancer, list its range or every client shares one rate-limit bucket.

`max_header_bytes` defaults to its maximum allowed value. A larger value is
rejected rather than clamped.

## `routing`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `strategy` | string | `"round_robin"` | `round_robin` or `least_conn` | Yes |
| `max_retries` | int | `0` | 0–10 | Yes |
| `attempt_timeout_ms` | int | `5000` | ≥ 10 | Yes |
| `backend_timeout_ms` | int | `10000` | ≥ `attempt_timeout_ms` | Yes |
| `retry_on_status` | int[] | `[502, 503]` | Each 500–599 | Yes |

`max_retries` counts additional attempts after the first. With `0`, no retry is
ever made, whatever `retry_on_status` says.

`retry_on_status` may not contain a code below 500; retrying a 4xx duplicates
the same request against every instance and can duplicate side effects.

`backend_timeout_ms` must cover all attempts to be useful:
`(max_retries + 1) × attempt_timeout_ms`. Validation enforces only the
first-attempt minimum.

## `metrics`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `enabled` | bool | `true` | — | No |
| `path` | string | `"/metrics"` | Must start with `/` | No |

The path is served on the admin listener. Changing either field requires a
restart: the admin mux is built once.

## `rate_limit`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `enabled` | bool | `false` | — | Yes |
| `requests_per_second` | number | `10` | > 0 when enabled | Yes |
| `burst` | int | `20` | ≥ 1 when enabled | Yes |
| `key` | string | `"ip"` | `ip` or `header:<Name>` | Yes |
| `exempt_paths` | string[] | `["/healthz","/-/"]` | Prefix match | Yes |

`key` of `header:<Name>` buckets by that header; an absent or empty header
falls back to the client IP, so a client cannot dodge the limit by omitting it.

`exempt_paths` are exact prefix matches. They are checked before the limiter,
so exempt requests do not consume tokens and are not counted as rejections.

Reload rebuilds the limiter and resets its counters and buckets.

## `breaker`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `enabled` | bool | `true` | — | Yes |
| `failure_threshold` | int | `5` | ≥ 1 when enabled | Yes |
| `open_for_ms` | int | `5000` | ≥ 10 when enabled | Yes |
| `half_open_permits` | int | `1` | ≥ 1 when enabled | Yes |

State is per process and per upstream, and is rebuilt on reload.

## `health`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `enabled` | bool | `true` | — | Yes |
| `interval_ms` | int | `2000` | ≥ 50 when enabled | Yes |
| `timeout_ms` | int | `1000` | ≥ 10 and ≤ `interval_ms` | Yes |
| `healthy_threshold` | int | `2` | ≥ 1 when enabled | Yes |
| `unhealthy_threshold` | int | `3` | ≥ 1 when enabled | Yes |

Targets start healthy and are probed immediately, then every interval.

## `log`

| Field | Type | Default | Validation | Reload |
| --- | --- | --- | --- | --- |
| `level` | string | `"info"` | `debug`, `info`, `warn`, `error` | No |
| `format` | string | `"json"` | `json` or `text` | No |

The logger is built before the server exists, so a reload does not change it.

## `backends[]`

| Field | Type | Default | Validation |
| --- | --- | --- | --- |
| `name` | string | required | Non-empty, unique; metric/log label |
| `url` | string | required | `http` or `https`, host present, no query, no trailing slash |
| `weight` | int | `1` | ≥ 0; 0 means 1 |
| `health_path` | string | `/healthz` | Must start with `/` |

The URL path is treated as a base path and prepended to the inbound path:

```text
url http://host/api + request /users -> /api/users
```

Weights bias `round_robin` only. `least_conn` ignores them.

## Minimal document

```json
{
  "backends": [
    { "name": "api-1", "url": "http://127.0.0.1:9001" },
    { "name": "api-2", "url": "http://127.0.0.1:9002" }
  ]
}
```

Everything else comes from defaults, including `listen`, `admin_listen`,
breaker and health settings, metrics, and the `round_robin` strategy.

## Complete document

See `config/gatehouse.json` for a full example with comments in the README.

## Validation summary

Rejected configurations include:

- Equal `listen` and `admin_listen`.
- A retry status below 500.
- `backend_timeout_ms` below `attempt_timeout_ms`.
- A health timeout longer than the interval.
- A rate-limit key that is neither `ip` nor `header:<Name>`.
- A backend URL without a scheme, with a host missing, with a query, or with a
  trailing slash.
- Duplicate backend names, or zero backends.
- Unknown JSON fields.

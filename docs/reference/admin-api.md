# Admin API

Served on `admin_listen` (default `127.0.0.1:9090`). The mux is wrapped in
`Recover` and `RequestID` only: no access log, no metrics middleware, and no
rate limiting.

There is **no authentication**. The bind address is the access control. Do not
expose this listener publicly.

## `GET /healthz`

Liveness. The process is answering.

```http
HTTP/1.1 200 OK
Content-Type: text/plain; charset=utf-8

ok
```

Never depends on upstream health. A gateway that restarts because its backend is
down cannot fix the backend and drops in-flight requests.

## `GET /readyz`

Readiness. At least one upstream is currently healthy.

```http
HTTP/1.1 200 OK
Content-Type: text/plain; charset=utf-8

ready
```

When every upstream is ejected:

```http
HTTP/1.1 503 Service Unavailable
Content-Type: application/json; charset=utf-8

{"error":{"code":"no_healthy_upstream","message":"every configured upstream is unhealthy","request_id":"..."}}
```

## `GET /status`

Runtime document, indented JSON, `Cache-Control: no-store`.

```json
{
  "version": "v0.1.0",
  "uptime_seconds": 812.4,
  "strategy": "round_robin",
  "backends": 2,
  "healthy_backends": 1,
  "upstreams": [
    {
      "name": "api-1",
      "url": "http://127.0.0.1:9001",
      "weight": 1,
      "healthy": false,
      "inflight": 0,
      "breaker": "open",
      "health": {
        "name": "api-1",
        "url": "http://127.0.0.1:9001/healthz",
        "healthy": false,
        "last_status": 0,
        "last_error": "Get \"http://127.0.0.1:9001/healthz\": dial tcp 127.0.0.1:9001: connect: connection refused",
        "last_check": "2026-12-02T08:31:04.221Z",
        "consecutive_successes": 0,
        "consecutive_failures": 7,
        "transitions": 1
      }
    }
  ],
  "rate_limit": {
    "allowed": 1204,
    "denied": 9,
    "evictions": 0,
    "buckets": 37
  }
}
```

Notes:

- `health` is omitted when health checking is disabled.
- `breaker` is omitted when breakers are disabled.
- `rate_limit` is omitted when the limiter is disabled.
- `url` under `health` is the probe URL, not the backend base URL.
- `last_error` can contain internal addresses; this is why the endpoint is
  private.
- `transitions` counts healthy flag flips. A rising value means flapping.
- `breaker` may be `closed`, `open`, or `half_open`.

## `POST /reload`

Re-reads the configuration file recorded at startup.

Success:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"reloaded":true}
```

Failure (invalid file or listener change):

```http
HTTP/1.1 409 Conflict
Content-Type: application/json; charset=utf-8

{"error":{"code":"reload_failed","message":"routing.max_retries must be within [0, 10]","request_id":"..."}}
```

The message carries the validation errors, which are generated from the
operator's own file. A failed reload applies nothing; the previous
configuration stays live. See `docs/notes/22-reload-semantics.md` for which
fields actually take effect.

There is no request body and `POST` is the only accepted method.

## `GET /metrics`

Prometheus text exposition, enabled by `metrics.enabled`, served at
`metrics.path`. The path is fixed at startup; a reload cannot move it. See
`docs/reference/metrics.md` for the families.

```http
HTTP/1.1 200 OK
Content-Type: text/plain; version=0.0.4; charset=utf-8
```

## Errors and unmatched paths

- Panics are recovered and returned as `500` with code `internal_error`.
- Unmatched paths return the standard library's plain-text `404 page not found`.
- A wrong method on a registered pattern returns `405` with an `Allow` header.
- Every response carries `X-Request-Id`, adopting a valid inbound value or
  generating one.

## Examples

```bash
curl -fsS localhost:9090/healthz
curl -fsS localhost:9090/readyz
curl -fsS localhost:9090/status | jq '.upstreams[] | {name, healthy, breaker}'
curl -fsS localhost:9090/metrics | grep '^gatehouse_http_requests_total'
curl -fsS -X POST localhost:9090/reload
```

`curl -f` makes readiness and reload non-2xx responses exit non-zero, which is
what a deploy script wants.

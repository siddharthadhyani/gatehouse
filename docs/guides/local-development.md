# Local development

## Prerequisites

| Tool | Version | Notes |
| --- | --- | --- |
| Go | 1.25+ | `go.mod` declares 1.25 |
| make | any | Optional; the `go` commands work directly |
| curl | any | For manual checks |
| python3 | any | Only for the throwaway backends |

There are no third-party Go dependencies, so no module download is required
beyond the toolchain.

## Build and run

```bash
git clone https://github.com/siddharthadhyani/gatehouse.git
cd gatehouse
make build            # -> bin/gatehouse
make run              # build, then run with config/gatehouse.json
```

Or without make:

```bash
go build -o bin/gatehouse ./cmd/gatehouse
./bin/gatehouse -config config/gatehouse.json
```

The process listens on `:8080` (public) and `127.0.0.1:9090` (admin) by
default.

## Two backends that pass health checks

The bundled config probes `/healthz` on each backend. Python's
`http.server` returns `404` for a missing file, and a `404` probe counts as
unhealthy, so the backend must actually serve that path:

```bash
mkdir -p /tmp/be1 /tmp/be2
echo hello-from-1 > /tmp/be1/index.html
echo ok > /tmp/be1/healthz
echo hello-from-2 > /tmp/be2/index.html
echo ok > /tmp/be2/healthz

(cd /tmp/be1 && python3 -m http.server 9001) &
(cd /tmp/be2 && python3 -m http.server 9002) &
```

Without the `healthz` files the gateway looks healthy for about six seconds —
three failed probes at a two-second interval — and then ejects both backends.
`/readyz` turns `503` and every request gets `503 no_healthy_upstream`. If you
see that, the backends are up but their probe path is not.

For a backend that already exists and has no cheap health endpoint, point the
probe at `/` in the config instead:

```json
{ "name": "api-1", "url": "http://127.0.0.1:9001", "health_path": "/" }
```

## Verify

```bash
curl -s localhost:8080/            # hello-from-1 or hello-from-2
curl -s localhost:9090/healthz     # ok
curl -s localhost:9090/readyz      # ready
curl -s localhost:9090/status | jq .
curl -s localhost:9090/metrics | head
```

Two requests should alternate between backends under the default round-robin
strategy. `curl -i` also shows the `X-Request-Id` and `Via` headers.

## Change configuration

Edit `config/gatehouse.json`, then reload without restarting:

```bash
curl -s -X POST localhost:9090/reload
# {"reloaded":true}

kill -HUP $(pgrep -f 'gatehouse -config')
```

A `409` means the new file was rejected and the old configuration is still
live. Listener, logging, metrics-path, and server-timeout changes do not take
effect on reload; see `docs/notes/22-reload-semantics.md` and restart.

## Exercise a failure

Kill one backend (`kill %1`) and watch the sequence:

1. Requests routed to the dead port return `502` until the retry moves them.
2. After five failed real requests the breaker opens and that backend is
   skipped.
3. After three failed probes it is ejected and `/status` shows
   `"healthy": false`.

Bring it back and it is re-admitted after two successful probes. `/status`
shows `transitions` incrementing each time.

## Cleanup

```bash
pkill -f 'bin/gatehouse'
pkill -f 'http.server 9001'
pkill -f 'http.server 9002'
rm -rf /tmp/be1 /tmp/be2
```

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `listen tcp :8080: bind: address already in use` | Another gateway or service holds the port |
| Every request `503 no_healthy_upstream` | Backends do not serve `health_path` |
| `409` on reload | Invalid config; the response body has the validation error |
| Admin endpoint refused | `admin_listen` is loopback only; connect from the same host |
| Rate-limited immediately | Limiter enabled with a low rate, or a shared key behind a proxy |

Run `./bin/gatehouse -version` to confirm the binary is the one you built.

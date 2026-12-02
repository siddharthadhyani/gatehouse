# Container deployment

The image is a two-stage build: a static Go binary on `alpine:3.20`, running as
UID 10001.

## Build

```bash
docker build -t gatehouse:dev .
docker run --rm gatehouse:dev -version
```

The binary is built with `CGO_ENABLED=0`, `-trimpath`, and `-s -w`. There is no
libc and no shell requirement at runtime; the base image is Alpine rather than
scratch so `ca-certificates` and a shell are available for debugging.

## Run

```bash
docker run --rm \
  -p 8080:8080 \
  -p 127.0.0.1:9090:9090 \
  -v "$PWD/config:/etc/gatehouse:ro" \
  gatehouse:dev
```

The image copies `config/gatehouse.json` to `/etc/gatehouse/gatehouse.json` and
uses it as the default `-config`. Mounting a directory over that path is the
normal way to supply a deployment config.

## Two networking traps

**`127.0.0.1` means the container.** The bundled config points at
`http://127.0.0.1:9001` and `:9002`. Inside a container those are the container's
own loopback, not the host. Use a service name on a user-defined Docker network,
or `host.docker.internal` on Docker Desktop. Do not use `localhost` and expect
the host's backend.

**Publishing a loopback admin port does not work.** If `admin_listen` is
`127.0.0.1:9090` inside the container, Docker's port publishing (which forwards
to the container's interface address) cannot reach it. To scrape the admin
surface from outside the container, either:

- change `admin_listen` to `:9090` and publish only to host loopback
  (`-p 127.0.0.1:9090:9090`), accepting that the port is reachable from other
  containers on the same network, or
- keep `127.0.0.1:9090` and scrape from a sidecar that shares the network
  namespace (`--network container:<id>`).

The default is the safer one; the first option is the practical one for a
compose file. Document which you chose.

## Signals and stop timeout

The Go binary handles `SIGTERM` and drains for
`server.shutdown_grace_seconds` (15 s by default). Docker's default stop
timeout is **10 seconds**, so a plain `docker stop` sends `SIGKILL` before the
drain finishes.

Set a longer timeout:

```bash
docker run --stop-timeout 25 ...
```

```yaml
# compose
services:
  gatehouse:
    stop_grace_period: 25s
```

Kubernetes defaults to 30 seconds, which is enough for the default config. If
you raise `shutdown_grace_seconds` above 25, raise the pod's
`terminationGracePeriodSeconds` to match.

## Health checks

There is no `HEALTHCHECK` in the Dockerfile. Add one that uses the admin
listener, and make sure the address is reachable from inside the container:

```dockerfile
HEALTHCHECK --interval=10s --timeout=2s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:9090/healthz >/dev/null || exit 1
```

`/healthz` only proves the process is answering. For load-balancer membership,
probe `/readyz`, which returns `503` when every upstream is unhealthy. Choose
deliberately: making liveness depend on upstreams causes restarts that cannot
fix a dead backend.

## Hardening

- Run as the provided non-root user (the image does this).
- Mount the config read-only.
- The process writes only stdout/stderr, so a read-only root filesystem works.
- Set a memory limit; the per-request caps are not a total process limit.
- Terminate TLS in front of the container. The gateway has no TLS listener.
- Do not expose `9090` publicly; it has no authentication.

```bash
docker run --rm \
  --read-only \
  --user 10001:10001 \
  --memory 512m \
  --stop-timeout 25 \
  -p 8080:8080 \
  -p 127.0.0.1:9090:9090 \
  -v "$PWD/config:/etc/gatehouse:ro" \
  gatehouse:dev
```

## Kubernetes sketch

```yaml
containers:
  - name: gatehouse
    image: gatehouse:dev
    ports:
      - { name: http, containerPort: 8080 }
      - { name: admin, containerPort: 9090 }
    readinessProbe:
      httpGet: { path: /readyz, port: admin }
      periodSeconds: 5
    livenessProbe:
      httpGet: { path: /healthz, port: admin }
      periodSeconds: 10
    resources:
      requests: { cpu: 100m, memory: 64Mi }
      limits:   { memory: 512Mi }
```

Set `admin_listen` to `:9090` for probes (kubelet probes the pod IP, not
loopback), and restrict the port with a NetworkPolicy.

## Verifying a deployment

```bash
curl -s localhost:8080/ | head
curl -s localhost:9090/readyz
curl -s localhost:9090/status | jq '.version, .healthy_backends, .backends'
```

Then send `SIGTERM` and confirm the log ends with `shutdown complete` rather
than a forced-close warning.

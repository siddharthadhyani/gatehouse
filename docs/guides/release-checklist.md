# Release checklist

## 1. Preflight

```bash
gofmt -l .                 # must print nothing
go vet ./...
go build ./...
go test -race -count=1 ./...
go test ./internal/config -run '^$' -fuzz FuzzParse -fuzztime 30s
```

Run the benchmarks and compare with the recorded numbers:

```bash
go test ./internal/proxy -run '^$' -bench . -benchmem -count=3
```

A large regression in allocs/op is a reason to stop. Timing differences on a
different machine are not.

## 2. Check the documented state

- README limits match reality.
- `docs/notes/22-reload-semantics.md` matches the fields reload actually
  applies.
- `docs/reference/configuration.md` lists every field with its default.
- `docs/reference/error-codes.md` lists every code the binary can emit.
- `docs/reference/metrics.md` lists every family registered in `NewMetrics`.
- `docs/runbook.md` alerts still use metric names that exist.

A release that changes behaviour without changing these pages is incomplete.

## 3. Version and tag

The Makefile derives the version from git:

```make
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
```

Tag first, then build, so `-version` reports the tag:

```bash
git tag -a v0.1.0 -m "v0.1.0"
make build
./bin/gatehouse -version    # v0.1.0
```

A build from a dirty tree reports `v0.1.0-dirty`; that suffix is a useful signal
that the binary does not match the tag.

## 4. Changelog

Update `docs/reference/changelog.md` with:

- Added, changed, fixed, removed.
- Any change to defaults, error codes, metrics, or reload behaviour.
- Migration notes, even if the answer is "restart required".

## 5. Container

```bash
docker build -t gatehouse:v0.1.0 .
docker run --rm gatehouse:v0.1.0 -version
```

Then run it against a real backend and check:

```bash
curl -s localhost:8080/
curl -s localhost:9090/readyz
curl -s localhost:9090/metrics | head
```

Confirm the process runs as UID 10001 and that the admin port is not published
publicly.

## 6. Smoke test the release artefact

1. Start with the production-shaped config.
2. Send traffic through both strategies if both are supported in the field.
3. Kill one backend; confirm ejection and breaker opening.
4. Restore it; confirm re-admission.
5. Reload a changed backend list; confirm `configuration applied`.
6. Send `SIGTERM`; confirm `shutdown complete` and no forced-close warning.
7. Send `SIGHUP`; confirm the process survives and applies the file.

## 7. Publish

- Push the tag.
- Attach the binary or image digest.
- Note the Go version used to build (`go version`).
- Note that the client-facing listener is HTTP/1.1 and has no TLS.

Do not push a tag from a dirty tree. Do not rebuild after tagging and publish a
different binary under the same version.

## 8. Rollback plan

Before announcing:

- The previous image tag and config file are available.
- The config is backward compatible, or the rollback plan includes reverting it.
- Listener changes in the release are known; they require a restart, not a
  reload.
- Breaker and limiter state will reset on any restart or reload, which changes
  the first minutes of behaviour.

## 9. After

- Watch the `5xx` ratio, p99 latency, and retry rate for one traffic cycle.
- Check `gatehouse_ratelimit_evictions_total` if the client population is large.
- Confirm the version in `/status` matches the release.

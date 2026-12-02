# Testing

## Commands

| Command | Runs |
| --- | --- |
| `make test` | `go test -count=1 ./...` |
| `make test-race` | Everything under the race detector |
| `make cover` | Coverage profile plus a total |
| `make bench` | Benchmarks, three counts, with allocation stats |
| `make vet` | `go vet ./...` |
| `make fmt` | `go fmt ./...` |

Package-scoped runs are faster while iterating:

```bash
go test ./internal/proxy -run TestRetries -v
go test ./internal/breaker -count=1
go test ./internal/server -run TestEndToEndLifecycle -v
```

## Fuzzing the config parser

```bash
go test ./internal/config -run '^$' -fuzz FuzzParse -fuzztime 30s
```

`-run '^$'` prevents the regular tests from running during the fuzz session.
The property under test is: arbitrary bytes either fail to parse or produce a
configuration that passes `Validate`. A panic is a bug; a valid config that
validation would have rejected is also a bug.

CI runs the same fuzz target for 20 seconds on every push, which is a smoke
test rather than coverage of the input space.

## Test style

- **Table-driven** for validators and parsers, with `t.Run` names that describe
  the case.
- **Fake transport** for proxy failures. `proxy.Upstream` accepts the narrow
  `transport` interface, so a test can return a `502`, a timeout, or a
  connection error without a socket.
- **`httptest.NewServer`** when the real HTTP stack matters: header rewriting,
  body streaming, or response codes.
- **Injected clocks** for the breaker (`Options.Now`) and the limiter
  (`newWithClock`). Tests do not sleep to advance time.
- **No `time.Sleep` for synchronization.** Use channels, wait groups, or retry
  with a deadline. A sleep-based test is a flaky test with a delay.

## What to assert

For gateway-generated errors, assert the status, the `code`, and the presence of
a `request_id` — not the whole JSON string. For forwarded responses, assert the
upstream's status and body pass through unchanged.

For retries, assert both sides:

```go
// permitted
if got := attempts.Load(); got != 2 { ... }

// refused
if got := attempts.Load(); got != 1 { ... }
```

The second is usually the more important test. A retry that should not happen is
a correctness bug, not a performance nit.

## Adding a test for a new behaviour

1. Put it in the package that owns the behaviour.
2. Exercise the smallest seam that proves it: a policy function, a handler with
   a recorder, or a fake transport.
3. Include the failure case in the name: `TestDoesNotRetryNonIdempotentPost`,
   not `TestRetryPolicy`.
4. Run it under `-race` before committing.

## Reading a failure

- **`DATA RACE`** — a field is written without its lock. Check whether it should
  be atomic or covered by the owning struct's mutex. Do not silence it with
  `-race` exclusions.
- **Timeout in `TestEndToEndLifecycle`** — a listener did not bind or the grace
  period is too short for the machine. Check for a leftover process on 8080.
- **Fuzz failure** — the corpus entry is written to
  `internal/config/testdata/fuzz/`. Reproduce with
  `go test ./internal/config -run FuzzParse/<hash>` and fix the parser, not the
  corpus.
- **Flaky balancer test** — distribution assertions need enough iterations.
  `TestRoundRobinSpreadsEvenly` uses a count high enough to make a fair
  algorithm deterministic in practice, not a random one.

## Coverage

`make cover` prints the total only. For a per-function view:

```bash
go tool cover -func=coverage.out
go tool cover -html=coverage.out
```

Coverage is a guide, not a gate. The important uncovered paths are listed in
`docs/notes/28-test-inventory.md`; adding a percentage point in a table-driven
validator is less valuable than covering a negative retry case.

## CI parity

The workflow runs, in order:

```bash
gofmt -l .
go vet ./...
go build ./...
go test -race -count=1 ./...
go test ./internal/proxy -run '^$' -bench . -benchtime=200x
go test ./internal/config -run '^$' -fuzz FuzzParse -fuzztime 20s
docker build -t gatehouse:ci .
```

Running `make test-race` and the `gofmt` check locally catches the two most
common CI failures.

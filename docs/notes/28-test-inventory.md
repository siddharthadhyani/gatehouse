# Test inventory

The suite is organized by package, with unit tests beside the code and one
end-to-end lifecycle test in `internal/server`. CI runs gofmt, `go vet`,
`go build`, `go test -race`, a short fuzz run, and a container build.

## What each package covers

| Package | Tests | Focus |
| --- | --- | --- |
| `config` | `TestParseAppliesDefaults`, `TestParseRejects`, `TestValidateReportsAllProblems`, `TestDefaultsValidWithOneBackend`, `FuzzParse` | Defaults, unknown fields, trailing data, every validation rule, no panic on arbitrary bytes |
| `breaker` | `TestOpensAfterConsecutiveFailures`, `TestSuccessResetsFailureStreak`, `TestHalfOpenAllowsLimitedTrials`, `TestFailedTrialRestartsCooldown`, `TestStateObservesCooldownEvenWithoutTraffic` | State machine, trial accounting, injectable clock |
| `ratelimit` | `TestBurstThenSustainedRate`, `TestKeysAreIndependent`, `TestMemoryIsBoundedByMaxKeys`, `TestSweepDropsOnlyRefilledBuckets`, `TestDisabledAllowNConsumesNothing`, `TestConcurrentAllowIsRaceFree` | Refill math, eviction, sweep safety, concurrency |
| `health` | `TestTargetStartsHealthy`, `TestEjectsAfterThresholdAndReadmitsAfterThreshold`, `TestCheckReportsStatusInSnapshot`, `TestRunnerProbesUntilCancelled`, `TestNewTargetRejectsRelativePath` | Hysteresis, probe status, runner shutdown |
| `metrics` | `TestExpositionIsStableAndEscaped`, `TestHistogramBucketsAreCumulative`, `TestEmptyFamilyIsOmitted`, `TestCounterIgnoresNegativeAndNaNAndIsMonotonic`, `TestGaugeSetAndAdd`, `TestConcurrentUpdatesAreRaceFree` | Text format, cumulation, escaping, atomic semantics |
| `proxy` | 25 tests plus 3 benchmarks | Balancer distribution and exclusion, retry policy and body replay, header hygiene, client IP chains, response forwarding, error mapping |
| `server` | `TestAdminLivenessReadinessAndStatus`, `TestAdminMetricsExposesCounters`, `TestRateLimiterRejectsAndExempts`, `TestReloadSwapsBackendsAndRejectsListenerChange`, `TestRequestIDAdoptsWellFormedAndReplacesInvalid`, `TestRecoverTurnsPanicIntoJSON500`, `TestAccessLogRecordsOutcome`, `TestEndToEndLifecycle` | Middleware order, admin surface, reload, real listeners |

## The tests that matter most

- **`TestDoesNotRetryNonIdempotentPost`** — the regression that would otherwise
  double-charge a customer.
- **`TestLargeBodyIsNotBufferedForReplay`** — pins the 256 KiB boundary.
- **`TestUntrustedPeerCannotSpoofItsAddress`** and
  **`TestSpoofedLeftEntryIsIgnoredWhenRightHopIsUntrusted`** — the trust walk.
- **`TestStripHopByHopRemovesConnectionNominatedHeaders`** — smuggling
  protection.
- **`TestEndToEndLifecycle`** — the only test that binds sockets, sends traffic,
  watches a backend get ejected, and asserts shutdown returns in time.
- **`FuzzParse`** — arbitrary bytes must fail cleanly or produce a valid config,
  never panic.

## Negative cases are deliberate

The suite asserts failures as often as successes: non-idempotent requests are
not retried, unhealthy upstreams are skipped, 4xx is not retried, invalid
configs are rejected, and a reload cannot change listeners. A gateway's
dangerous failures are usually "did something it should not have", so the
negative tests carry more weight than the happy-path ones.

## Gaps

Known and accepted:

- **Real TLS upstreams.** The transport supports https, but tests use
  `httptest` plain HTTP or a fake round tripper. Certificate verification is not
  exercised.
- **HTTP/2 upstreams.** `ForceAttemptHTTP2` is set, but no test asserts
  negotiation or GOAWAY handling.
- **Signals.** `TestEndToEndLifecycle` cancels the run context; it does not send
  `SIGTERM` or `SIGHUP`. Signal wiring is covered by inspection, not a test.
- **Reload under load.** Reload is tested sequentially. The handler-swap
  indirection is designed for concurrent reloads, but no test runs traffic
  during a swap.
- **WebSocket upgrades.** Unsupported by design, so untested.
- **Log output format.** Access-log fields are tested through a captured
  handler; the JSON encoder's exact output is not asserted.
- **Admin authentication.** There is none, so there is nothing to test; the bind
  address is the control.
- **IPv6 end to end.** `hostOnly` handles brackets and the resolver has a unit
  test, but no real IPv6 listener is bound.

## Adding a test

- Put unit tests in the package they exercise, using table-driven cases.
- Use the injectable `transport` interface for proxy failures instead of
  binding sockets.
- Use `breaker.Options.Now` and the limiter's clock rather than sleeping.
- Assert the error code and body shape for gateway errors, not just the status.
- Run `make test-race` before calling it done; the shared state is the part most
  likely to hide a bug.

## CI

```yaml
gofmt -l .        # fails on any unformatted file
go vet ./...
go build ./...
go test -race -count=1 ./...
go test ./internal/proxy -run '^$' -bench . -benchtime=200x
go test ./internal/config -run '^$' -fuzz FuzzParse -fuzztime 20s
docker build -t gatehouse:ci .
```

The benchmark and fuzz jobs are smoke tests, not performance or coverage gates.

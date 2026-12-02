# Load testing

A microbenchmark measures overhead on one core with a loopback server. A load
test measures a deployment. They answer different questions, and the README's
`BenchmarkForward` numbers should not be quoted as throughput.

## What you need

- A backend that can saturate the test, not the gateway. If the backend is the
  bottleneck, the result describes the backend.
- A load generator on a different machine or core, so it does not compete with
  the gateway.
- A config with rate limiting and breakers at production values. Disabling them
  measures a proxy that will never exist in production.

## A minimal harness

```bash
mkdir -p /tmp/be1
echo ok > /tmp/be1/healthz
(cd /tmp/be1 && python3 -m http.server 9001) &

./bin/gatehouse -config config/gatehouse.json &

# warm up
hey -n 2000 -c 20 http://127.0.0.1:8080/ >/dev/null

# measured
hey -n 20000 -c 50 http://127.0.0.1:8080/
```

`wrk` is a better choice for high concurrency with keep-alive:

```bash
wrk -t4 -c100 -d30s --latency http://127.0.0.1:8080/
```

Watch the admin surface during the run:

```bash
watch -n 1 'curl -s localhost:9090/status | jq "{healthy_backends, inflight: [.upstreams[].inflight]}"; curl -s localhost:9090/metrics | grep -E "^gatehouse_(inflight|http_requests)"'
```

## Ramp, do not jump

Run at increasing concurrency: 1, 5, 20, 50, 100, 200. Record p50, p99, error
rate, CPU, and RSS at each step. The shape matters more than any single number:

- Latency flat until a knee, then rising sharply → the gateway or backend hit a
  limit.
- Error rate rising with concurrency while latency is flat → connection pool or
  file-descriptor exhaustion.
- p99 rising while p50 is flat → a subset of requests is queueing, often
  connection setup or a slow backend instance.

## Metrics to read

| Signal | Question |
| --- | --- |
| `gatehouse_http_request_duration_seconds` p99 | What the client experiences |
| `gatehouse_upstream_attempt_duration_seconds` p99 per backend | Is the backend or the gateway slow? |
| `gatehouse_inflight_requests` | How much concurrency is actually in the gateway |
| `gatehouse_upstream_attempts_total{outcome}` | Are failures transport or status level? |
| `gatehouse_retries_total` | Are retries inflating the attempt count? |
| `/status` bucket count | Is the limiter tracking every client? |

If `inflight` is much lower than the generator's concurrency, requests are
queueing before the handler — in the listener, the kernel accept queue, or the
load generator itself.

## Things that invalidate a run

- **Rate limiting enabled with a low limit.** The gateway deliberately returns
  `429`; that is load shedding, not capacity.
- **Breakers opening.** Once circuits open, the gateway is fast for the wrong
  reason.
- **Health probes failing.** A backend is ejected mid-run and traffic shifts.
- **`ulimit -n` too low.** File descriptors run out before CPU does. Check
  `ulimit -n` on both the gateway and the generator.
- **A single backend.** The test measures the backend's queue, not balancing.
- **Loopback and one core.** Competitive with the process under test.

## Comparing configurations

Change one variable at a time: strategy, weight, retry count, timeout. Keep the
same binary, machine, backend, and duration. Report the config alongside the
result; a p99 without the settings is not reproducible.

Example record:

```text
date:        2026-12-02
binary:      gatehouse dev (go1.25.4)
machine:     Apple M4, 10 cores
backend:     python3 http.server, 1 process
strategy:    round_robin
retries:     1
limit:       disabled
concurrency: 50
duration:    30s
result:      p50 1.2ms, p99 8.4ms, 0 errors
```

## Interpreting the gateway's share

To estimate gateway overhead, run the same generator against the backend
directly and subtract. That difference includes connection handling, header
rewriting, logging, and metrics; it is not a pure CPU number. For a cleaner
measurement, use the benchmark:

```bash
go test ./internal/proxy -run '^$' -bench BenchmarkForward -benchmem -count=5
```

## When it falls over

1. Check the access log for the first error, not the average.
2. Check `/status` for ejected backends and open breakers.
3. Check `inflight` and open file descriptors.
4. Check whether the generator or the gateway is CPU-bound.
5. Reproduce with breakers and limiter disabled to see the raw ceiling, then
   re-enable them. Document both numbers; they answer different questions.

# Contributing

## Ground rules

- **Standard library only.** `go.mod` has no requirements and should stay that
  way. A new dependency needs an ADR explaining what it replaces and why the
  standard library is insufficient.
- **Go 1.25+.** Keep `go.mod` and the CI Go version in step.
- **`gofmt` is mandatory.** CI fails on any unformatted file.
- **No behavioural change without a test.** A bug fix needs the failing case; a
  feature needs the negative case too.

## Style

- Short functions with names that say what they decide, not what they do:
  `permit`, `replayableError`, `statusRetryable`.
- Errors are wrapped with context: `fmt.Errorf("parse upstream %q: %w", ...)`.
- Comments explain *why*, especially where the obvious choice was rejected.
  The existing code does this heavily; match it.
- No package-level mutable state except compiled regexes and constants.
- Do not add logging to the hot path unless it is level-guarded.

## Layout

| Path | Owns |
| --- | --- |
| `cmd/gatehouse` | Flags, signals, wiring only |
| `internal/config` | Schema, defaults, parsing, validation |
| `internal/proxy` | Balancer, forwarding, retries, headers, client IP |
| `internal/server` | Middleware chain, admin mux, reload, shutdown |
| `internal/breaker` | State machine |
| `internal/health` | Probes and hysteresis |
| `internal/ratelimit` | Token bucket |
| `internal/metrics` | Registry and exposition |
| `internal/logging` | Logger and request IDs |
| `docs/` | Notes, guides, reference, ADRs, runbook |

New behaviour belongs in the package that owns the concept, not in
`cmd/gatehouse`.

## Commit messages

```text
type(scope): imperative summary

Optional body explaining why, not what. Wrap at 72 columns.
```

Types in use: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `chore`.
Scopes match the package or doc area: `proxy`, `config`, `notes`, `runbook`,
`guides`.

Examples:

```text
docs(notes): document access log fields and request IDs
feat(proxy): retry only idempotent requests
fix(ratelimit): start new buckets full
```

## Adding a config field

1. Add the field to the struct with a JSON tag and a comment.
2. Set a safe default in `Defaults()`.
3. Validate it in `Validate()`, including the "enabled" case and the
   relationship with other fields.
4. Wire it in `server.apply` and decide whether reload can apply it. If not,
   say so in `docs/notes/22-reload-semantics.md`.
5. Document it in `docs/reference/configuration.md` and, if it changes
   behaviour, in a note.
6. Add a parse test and a validation test.

The default must never be the zero value that disables a protection. If a field
is enabled by default, its zero value must be "on".

## Adding an error code

1. Pick the status from the client's perspective.
2. Use `p.fail` or `writeProblem` with a fixed message.
3. Add the code to `docs/notes/14-error-taxonomy.md` and
   `docs/reference/error-codes.md`.
4. Assert the status, code, and request ID in a test.
5. Never put an upstream address or internal error text in the response.

## Adding a metric

1. Decide whether it is a counter, gauge, or histogram.
2. Every label value must come from configuration or a fixed enumeration. No
   paths, addresses, user agents, or header values.
3. Register it in `NewMetrics` with the number of `With` arguments matching the
   label names exactly.
4. Add it to `docs/reference/metrics.md`.
5. Think about the empty state: a family with no series emits nothing.

## Docs

- `docs/notes/` explains how something works and why.
- `docs/guides/` is task-oriented.
- `docs/reference/` is lookup tables.
- `docs/adr/` records a decision that would otherwise be re-litigated.
- `docs/runbook.md` is for the person on call.

A behaviour change should update the affected note and, if it changes a
documented limit, the README.

## Review checklist

- [ ] `gofmt -l .` is empty.
- [ ] `go vet ./...` passes.
- [ ] `go test -race ./...` passes.
- [ ] New behaviour has a test, including the failure case.
- [ ] No new dependency.
- [ ] No lock held across I/O.
- [ ] No client input in a metric label or unbounded allocation.
- [ ] Reload behaviour is stated if the change touches config.
- [ ] Docs updated for any user-visible change.

## Reporting a bug

Include:

1. The config (redact addresses and keys).
2. The gateway version (`-version`).
3. The request ID and matching log lines.
4. `/status` and the relevant metrics.
5. Whether it reproduces with a single backend and health checks disabled.

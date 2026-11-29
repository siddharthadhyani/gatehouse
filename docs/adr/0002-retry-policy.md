# ADR 0002: Retries are opt-in by idempotency, not by failure count

- Status: accepted
- Date: 2026-11

## Context

A gateway that retries any failed request will, on a bad day, charge customers twice. The
failure modes are easy to describe and hard to notice in production:

- A `POST /charge` retried after a 502 can create two charges if the first attempt reached
  the upstream and the failure happened on the response path.
- Retrying a 4xx is pure waste: the same request fails identically on every instance.
- Retrying onto the same failing instance multiplies load on the one backend already
  struggling.
- Buffering every request body to enable replay converts a rare failure into a routine
  memory problem.

## Decision

1. Retry only idempotent methods (`GET`, `HEAD`, `OPTIONS`, `TRACE`, `PUT`, `DELETE`), or
   `POST`/`PATCH` carrying an `Idempotency-Key` header.
2. Retry only the status codes configured in `routing.retry_on_status`, and validation
   refuses anything below 500.
3. Never retry onto an upstream already tried for this request.
4. Buffer request bodies up to 256 KiB for replay; larger bodies stream once and are not
   retried.
5. All attempts share one `backend_timeout_ms` budget, so retries cannot multiply the
   client's worst-case latency.

## Consequences

- A `POST` without an idempotency key gets exactly one attempt. The 5xx is passed through
  untouched, which is the correct answer for a request that may have had side effects.
- Callers who need retries must supply `Idempotency-Key` and the upstream must honour it;
  the gateway cannot enforce that contract.
- Large uploads lose retry protection. Accepted: the alternative is unbounded per-request
  memory.
- Tests assert the negative cases (non-idempotent POST not replayed, oversized body not
  retried), because those are the regressions that matter.

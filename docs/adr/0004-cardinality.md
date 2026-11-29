# ADR 0004: Label values never come from client input

- Status: accepted
- Date: 2026-11

## Context

Metric cardinality is the most common way a proxy takes down its own monitoring stack. A
label such as `path` or `api_key` gives an attacker — or simply a busy API — an unbounded
number of series, and the scrape endpoint becomes a memory leak with a
`text/plain` content type.

At the same time, some per-request detail is genuinely useful when debugging.

## Decision

1. Metric labels are restricted to values derived from configuration (`backend`), a small
   fixed enumeration (`status` class, `outcome`, retry `reason`), or the HTTP method.
2. URLs, client addresses, user agents and header values are never label values. They live in
   access logs, which are queryable and rotate.
3. Rate-limit bucket keys (which *are* client input) are hashed into buckets, never into
   metrics; only `key_type` (`ip` or `header`) is a label.
4. `/status` exposes per-backend runtime state as JSON, where unbounded detail is acceptable
   because it is not scraped into a time series database.

## Consequences

- Series count is bounded by `backends × methods × status classes`, which cannot be driven
  by hostile traffic.
- Debugging "which URL is slow" requires the access log, not a metric. That is the intended
  split: metrics for alerting, logs for investigation.
- Any future per-route metric must use a configured route name, not the raw path.

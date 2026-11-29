# ADR 0003: A hand-written metric registry instead of client_golang

- Status: accepted
- Date: 2026-11

## Context

`github.com/prometheus/client_golang` is the default choice for exposing metrics. It is
well maintained, handles exposition edge cases, and would have saved roughly 200 lines.

The constraints here are different from a typical service:

- The published surface is four shapes: labelled counter, labelled gauge, labelled
  histogram, and a stable text body. No exemplars, no native histograms, no OpenMetrics
  negotiation, no process/runtime collectors.
- The repository states "standard library only" and enforces that by having an empty
  `go.sum`. Adding client_golang adds a large transitive tree for a small surface.
- A hand-written exposition is auditable in one sitting — useful for a project whose point
  is to be read.

## Decision

Implement `internal/metrics` directly: CAS-updated `float64` counters and gauges, a
histogram with per-bucket counters prefix-summed at exposition, sorted output for stable
bodies, and escaping per the Prometheus text format 0.0.4.

## Consequences

- No background goroutines, no registries to leak, empty dependency set.
- The exposition writer is tested against a golden body, including label escaping, because a
  format bug is invisible until a scraper rejects the payload.
- Features `client_golang` provides are absent: exemplars, native histograms, `_created`
  timestamps, OpenMetrics content negotiation, and the Go runtime collectors. `/status`
  covers the operational questions those collectors would answer.
- If the metric surface grows beyond a handful of families, switch to `client_golang`; this
  ADR should be superseded rather than extended.

## Alternatives considered

- **client_golang**: rejected for dependency weight against a deliberately tiny surface.
- **Prometheus pushgateway / OpenTelemetry**: rejected because pull-based exposition on the
  admin listener is what the deployment target (Kubernetes-style scraping) expects.

# ADR 0012 — Observability: Prometheus metrics and OpenTelemetry tracing

- **Status:** Accepted
- **Date:** 2026-12-12
- **Deciders:** Engineering

## Context

ROADMAP §4.4 and PRD N-12 require request latency metrics, outbox lag, payment
state counts, PSP error rates, recon-exception counts, and end-to-end traces
keyed by `request_id`. The server had structured logs only (with `request_id`),
no `/metrics`, and no tracing. Two new direct dependencies are therefore needed
(AGENTS.md §8 requires this record).

## Decision

### Dependencies

| Module | Licence | Why |
|---|---|---|
| `github.com/prometheus/client_golang` | Apache-2.0 | The de-facto Prometheus client: registry, text exposition, Go/runtime collectors. Stdlib cannot produce the scrape format or histograms ergonomically. |
| `go.opentelemetry.io/otel/sdk` (+ `otel/exporters/stdout/stdouttrace`) | Apache-2.0 | OTel SDK + a no-network dev exporter. `otel`/`otelhttp` were already transitive; the SDK is required to actually emit spans. |

Both are maintained by their respective projects (recent releases; the Go proxy
served current versions) and carry no known CVEs. `client_golang` pulls
`client_model`/`common`/`procfs`/`protobuf`; OTel pulls its SDK. These are the
standard, unavoidable transitive sets for these libraries. No CGO, no GPL.

### Metrics

`internal/platform/metrics` owns a private `prometheus.Registry` and registers:

- `payments_http_requests_total{method,route,status}`,
  `payments_http_request_duration_seconds{method,route}` (histogram) and
  `payments_http_requests_in_flight`. The `route` label is the **chi route
  pattern** (e.g. `/v1/payments/{id}`), read after routing so cardinality stays
  bounded.
- `payments_psp_operations_total{operation,outcome}` and
  `payments_psp_operation_duration_seconds{operation}`, recorded by a
  `psp.Observer` injected into the Paystack client (`charge`/`verify`/
  `transfer`/`verify_transfer` × success/error/indeterminate/not_found).
- `payments_outbox_pending`, `..._oldest_pending_seconds`, `..._dead_lettered`,
  `..._total_attempts` — a scrape-time collector backed by `Outbox.Stats`.
- `payments_payment_state_count{kind,state}` and
  `payments_recon_open_exceptions` — scrape-time SQL collectors.

`GET /metrics` serves the registry in the Prometheus text format. It is
unauthenticated (like `/healthz`) and must be reachable only from the scrape
network; the runbook should bind/allow-list it at the proxy.

The registry is allocated only when `METRICS_ENABLED` (default true); when
disabled, `/metrics` is not mounted and no metrics middleware runs.

### Tracing

`internal/platform/tracing` installs an OpenTelemetry `TracerProvider` (resource
`service.name=payments`, `deployment.environment=<env>`) with the **stdout**
exporter, gated by `TRACING_ENABLED` (default false). When enabled, the router is
wrapped in `otelhttp.NewHandler`, producing one server span per request; a chi
middleware copies the `request_id` onto the span so traces correlate with logs.
Swapping the exporter for OTLP is a one-line change in `tracing.Setup`.

When tracing is disabled, the request-id middleware's `SetAttributes` is a no-op
(non-recording span), so there is no cost.

## Consequences

**Positive**

- Metrics cover every component AGENTS.md §10 requires: HTTP, PSP, outbox lag,
  payment states, recon exceptions.
- Metrics are derived at scrape time for DB/outbox state, so no write-path
  instrumentation or background counters are needed.
- Traces carry `request_id`, satisfying N-12's "100% requests traceable".
- Both features are opt-in and can be disabled without touching the domain.

**Negative / costs**

- `client_golang` and the OTel SDK add to the binary and module graph.
- `/metrics` exposes operational data; it must be network-restricted.
- DB/pgx spans are **not** instrumented (would need a pgx OTel hook); traces are
  HTTP-boundary only for now. The stdout exporter is dev-only; production needs
  an OTLP exporter and a collector.

## Alternatives considered

- **Hand-rolled text exposition (no dependency).** Rejected: reimplementing
  histograms, label escaping and the scrape format is error-prone; §8 already
  approves this class of dependency.
- **`expvar`.** Rejected: not Prometheus-compatible without a shim.
- **OTLP exporter now.** Deferred: there is no collector in the dev topology;
  stdout keeps the dependency set smaller and is easy to swap later.
- **Log-based metrics only.** Rejected: the PRD asks for histograms and lag
  gauges, not log lines.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §4.4
- [`../DEPENDENCIES.md`](../DEPENDENCIES.md)
- `internal/platform/metrics/`, `internal/platform/tracing/`
- `internal/payments/psp/paystack.go` (`Observer`)
- `internal/api/router.go` (`/metrics`, request-id span attribute)
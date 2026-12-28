# Observability (simple version)

The API gives you three things:

1. **Metrics** at `GET /metrics` (Prometheus format).
2. **Traces** (OpenTelemetry) when `TRACING_ENABLED=true`.
3. **Structured logs** (one JSON line per request, with `request_id`).

## Metrics

Set `METRICS_ENABLED=true` (default) and scrape `/metrics`. Useful series:

| Metric | What it tells you |
|---|---|
| `payments_http_requests_total{method,route,status}` | Requests by route and status |
| `payments_http_request_duration_seconds` | Request latency histogram |
| `payments_http_requests_in_flight` | Current concurrent requests |
| `payments_psp_operations_total{operation,outcome}` | Paystack calls and outcomes |
| `payments_outbox_pending` / `_oldest_pending_seconds` | Outbox backlog and lag |
| `payments_outbox_dead_lettered` | Events that gave up after N attempts |
| `payments_payment_state_count{kind,state}` | Payments by state |
| `payments_recon_open_exceptions` | Open reconciliation exceptions |

## Alert rules and local Prometheus

Ready-to-use configs are in `ops/`:

- `ops/prometheus/prometheus.yml` — scrape config (scrapes `host.docker.internal:8080`).
- `ops/prometheus/alerts.yml` — alerts: API down, 5xx rate > 1%, outbox lag > 5m,
  dead letters, PSP errors, open recon exceptions, p99 latency > 300ms.
- `ops/alertmanager/alertmanager.yml` — severity routing (critical pages
  sooner, warning grouped) to a placeholder webhook. Replace the receiver URLs
  with your pager/chat/email target for production.
- `ops/grafana/dashboards/payments.json` + `ops/grafana/provisioning/` — an
  auto-provisioned Grafana dashboard: API up, request rate and 5xx share, HTTP
  latency p50/p95/p99 by route, PSP outcomes and latency, outbox backlog, dead
  letters, payment states, open recon exceptions, in-flight requests.
- `ops/observability/docker-compose.yml` — runs Prometheus (`:9090`),
  Alertmanager (`:9093`), Grafana (`:3000`, `admin`/`admin`) and the OTel
  Collector (`:4317` gRPC, `:4318` HTTP).

Run locally:

```bash
# 1. API on the host with metrics + tracing
METRICS_ENABLED=true TRACING_ENABLED=true \
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 ./bin/server

# 2. Start Prometheus + the collector
podman compose -f ops/observability/docker-compose.yml up -d
# (or: docker compose -f ops/observability/docker-compose.yml up -d)

# 3. Open Prometheus, Alertmanager and Grafana
#    http://localhost:9090  ->  Alerts: http://localhost:9090/alerts
#    http://localhost:9093  ->  Alertmanager
#    http://localhost:3000  ->  Dashboards -> Payments (admin / admin)
```

## Traces

- With `TRACING_ENABLED=true` and no endpoint, spans are printed to stdout (dev).
- With `OTEL_EXPORTER_OTLP_ENDPOINT=http://host:4318`, spans go to an
  OpenTelemetry collector via OTLP/HTTP.
- Each trace has: an HTTP span (with `request_id`), service spans
  (`payments.Transfer`, `payments.TopUp`, ...), and `db.query` spans for SQL
  statements (SQL text only, never bound values/PII).

The collector config in `ops/otel/collector.yaml` prints spans with the debug
exporter. Point its `exporters` at your tracing backend for production.

## Production notes

- The placeholder Alertmanager webhook (`host.docker.internal:5001/alerts`)
  discards nothing but reaches no one until you point it at your real receiver.
- The hosted collector, long-term metric storage and SSO for Grafana are
  deployment-side choices; the configs above are a working starting point.

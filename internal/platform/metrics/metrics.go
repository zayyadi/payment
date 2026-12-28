// Package metrics exposes Prometheus metrics for the API, the PSP boundary, the
// outbox and the payment/recon tables (PRD N-12 / ROADMAP §4.4).
package metrics

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Queryer is the slice of *sql.DB the DB collectors need.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// OutboxSnapshot mirrors the outbox health numbers.
type OutboxSnapshot struct {
	Pending       int64
	OldestPending time.Duration
	DeadLettered  int64
	TotalAttempts int64
}

// Registry owns the Prometheus registry and the HTTP/PSP instruments.
type Registry struct {
	reg      *prometheus.Registry
	reqTotal *prometheus.CounterVec
	reqDur   *prometheus.HistogramVec
	inFlight prometheus.Gauge
	pspOps   *prometheus.CounterVec
	pspDur   *prometheus.HistogramVec
}

// New builds a registry with the HTTP and PSP instruments plus Go/process
// collectors.
func New() *Registry {
	reg := prometheus.NewRegistry()
	r := &Registry{
		reg: reg,
		reqTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "payments", Name: "http_requests_total",
			Help: "HTTP requests by method, route and status.",
		}, []string{"method", "route", "status"}),
		reqDur: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "payments", Name: "http_request_duration_seconds",
			Help:    "HTTP request latency.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "payments", Name: "http_requests_in_flight",
			Help: "In-flight HTTP requests.",
		}),
		pspOps: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "payments", Name: "psp_operations_total",
			Help: "PSP operations by operation and outcome.",
		}, []string{"operation", "outcome"}),
		pspDur: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "payments", Name: "psp_operation_duration_seconds",
			Help:    "PSP operation latency.",
			Buckets: prometheus.DefBuckets,
		}, []string{"operation"}),
	}
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	reg.MustRegister(r.reqTotal, r.reqDur, r.inFlight, r.pspOps, r.pspDur)
	return r
}

// Handler serves the registry in the Prometheus text format.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{})
}

// Observe implements psp.Observer.
func (r *Registry) Observe(operation, outcome string, d time.Duration) {
	r.pspOps.WithLabelValues(operation, outcome).Inc()
	r.pspDur.WithLabelValues(operation).Observe(d.Seconds())
}

// Middleware records request count, latency and in-flight requests by route
// pattern (low cardinality).
func (r *Registry) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		r.inFlight.Inc()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, req)
		r.inFlight.Dec()

		// The chi route pattern is only populated once the route has been matched,
		// so read it after the handler runs.
		route := chi.RouteContext(req.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}
		r.reqTotal.WithLabelValues(req.Method, route, strconv.Itoa(sw.status)).Inc()
		r.reqDur.WithLabelValues(req.Method, route).Observe(time.Since(start).Seconds())
	})
}

// RegisterOutbox registers an outbox-health collector backed by fn (usually
// events.SQLOutbox.Stats).
func (r *Registry) RegisterOutbox(fn func(context.Context) (OutboxSnapshot, error)) error {
	return r.reg.Register(&outboxCollector{
		fn: fn,
		pending: prometheus.NewDesc("payments_outbox_pending",
			"Undelivered, non-dead-lettered outbox events.", nil, nil),
		lag: prometheus.NewDesc("payments_outbox_oldest_pending_seconds",
			"Age of the oldest pending outbox event (delivery lag).", nil, nil),
		dead: prometheus.NewDesc("payments_outbox_dead_lettered",
			"Outbox events that exhausted their delivery attempts.", nil, nil),
		attempts: prometheus.NewDesc("payments_outbox_total_attempts",
			"Sum of delivery attempts across outbox events.", nil, nil),
	})
}

// RegisterDB registers collectors that read payment state counts and open recon
// exceptions.
func (r *Registry) RegisterDB(db Queryer) error {
	return r.reg.Register(&dbCollector{
		db: db,
		payments: prometheus.NewDesc("payments_payment_state_count",
			"Payments grouped by kind and state.", []string{"kind", "state"}, nil),
		recon: prometheus.NewDesc("payments_recon_open_exceptions",
			"Reconciliation exceptions with status OPEN.", nil, nil),
	})
}

// --- collectors -------------------------------------------------------------

type outboxCollector struct {
	fn                 func(context.Context) (OutboxSnapshot, error)
	pending, lag, dead *prometheus.Desc
	attempts           *prometheus.Desc
}

func (c *outboxCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.pending
	ch <- c.lag
	ch <- c.dead
	ch <- c.attempts
}

func (c *outboxCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, err := c.fn(ctx)
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.pending, prometheus.GaugeValue, float64(st.Pending))
	ch <- prometheus.MustNewConstMetric(c.lag, prometheus.GaugeValue, st.OldestPending.Seconds())
	ch <- prometheus.MustNewConstMetric(c.dead, prometheus.GaugeValue, float64(st.DeadLettered))
	ch <- prometheus.MustNewConstMetric(c.attempts, prometheus.GaugeValue, float64(st.TotalAttempts))
}

type dbCollector struct {
	db       Queryer
	payments *prometheus.Desc
	recon    *prometheus.Desc
}

func (c *dbCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.payments
	ch <- c.recon
}

func (c *dbCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if rows, err := c.db.QueryContext(ctx,
		`SELECT kind, state, count(*) FROM payments GROUP BY kind, state`); err == nil {
		for rows.Next() {
			var kind, state string
			var n float64
			if err := rows.Scan(&kind, &state, &n); err == nil {
				ch <- prometheus.MustNewConstMetric(c.payments, prometheus.GaugeValue, n, kind, state)
			}
		}
		_ = rows.Close()
	}

	var open float64
	if err := c.db.QueryRowContext(ctx,
		`SELECT count(*) FROM recon_exceptions WHERE status = 'OPEN'`).Scan(&open); err == nil {
		ch <- prometheus.MustNewConstMetric(c.recon, prometheus.GaugeValue, open)
	}
}

// statusWriter records the response status for the request counter.
type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (s *statusWriter) WriteHeader(code int) {
	if s.wroteHeader {
		return
	}
	s.status = code
	s.wroteHeader = true
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	return s.ResponseWriter.Write(b)
}

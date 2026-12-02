// Package metrics exposes Prometheus metrics. Off unless ERRORLENS_METRICS_ADDR is set, and then served on
// its own listener, never on the public port.
package metrics

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry holds every ErrorLens metric. The counters are always updated (cheaply); they're only exposed
// when the metrics listener is on.
var Registry = prometheus.NewRegistry()

var (
	// IngestRequests counts SDK and OpenTelemetry requests by endpoint and HTTP status.
	IngestRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "errorlens_ingest_requests_total",
		Help: "Ingest requests by endpoint (envelope, store, otlp_logs, otlp_traces) and HTTP status code.",
	}, []string{"endpoint", "code"})

	// IngestDuration is the time to accept (queue) an ingest request.
	IngestDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "errorlens_ingest_duration_seconds",
		Help:    "Time to accept an ingest request (it only queues the work).",
		Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
	}, []string{"endpoint"})

	// IngestItems counts accepted items by type.
	IngestItems = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "errorlens_ingest_items_total",
		Help: "Items accepted at ingest by type (event, transaction, log, check_in) and outcome.",
	}, []string{"type", "outcome"})

	// Jobs counts background jobs by kind and result (ok, error).
	Jobs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "errorlens_jobs_total",
		Help: "Background jobs run, by kind and result (ok, retry).",
	}, []string{"kind", "result"})

	// JobDuration is how long background jobs take.
	JobDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "errorlens_job_duration_seconds",
		Help:    "Time to run one background job, by kind.",
		Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 5, 30},
	}, []string{"kind"})
)

func init() {
	Registry.MustRegister(IngestRequests, IngestDuration, IngestItems, Jobs, JobDuration,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// SetBuildInfo records the running version.
func SetBuildInfo(version, commit string) {
	g := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "errorlens_build_info",
		Help:        "The running ErrorLens version (always 1).",
		ConstLabels: prometheus.Labels{"version": version, "commit": commit},
	})
	g.Set(1)
	_ = Registry.Register(g)
}

// dbCollector reports queue depth, the issue counter buffer and the connection pool at scrape time.
type dbCollector struct {
	mu   sync.Mutex
	pool *pgxpool.Pool

	jobs, buffer, poolConns, poolMax, waits *prometheus.Desc
}

var (
	dbOnce sync.Once
	dbc    *dbCollector
)

// RegisterDB adds metrics read from Postgres when scraped (registered once; a later call switches the pool).
func RegisterDB(pool *pgxpool.Pool) {
	dbOnce.Do(func() {
		dbc = newDBCollector()
		Registry.MustRegister(dbc)
	})
	dbc.mu.Lock()
	dbc.pool = pool
	dbc.mu.Unlock()
}

func newDBCollector() *dbCollector {
	return &dbCollector{
		jobs:      prometheus.NewDesc("errorlens_queue_jobs", "Jobs in the queue by state (ready, scheduled, running, failed).", []string{"state"}, nil),
		buffer:    prometheus.NewDesc("errorlens_issue_buffer_events", "Events counted but not yet folded into their issues.", nil, nil),
		poolConns: prometheus.NewDesc("errorlens_db_connections", "Database connections by state (in_use, idle).", []string{"state"}, nil),
		poolMax:   prometheus.NewDesc("errorlens_db_connections_max", "Maximum database connections.", nil, nil),
		waits:     prometheus.NewDesc("errorlens_db_connection_waits_total", "Times a request waited for a free database connection.", nil, nil),
	}
}

func (c *dbCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.jobs, c.buffer, c.poolConns, c.poolMax, c.waits} {
		ch <- d
	}
}

func (c *dbCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	pool := c.pool
	c.mu.Unlock()
	if pool == nil {
		return
	}
	st := pool.Stat()
	ch <- prometheus.MustNewConstMetric(c.poolConns, prometheus.GaugeValue, float64(st.AcquiredConns()), "in_use")
	ch <- prometheus.MustNewConstMetric(c.poolConns, prometheus.GaugeValue, float64(st.IdleConns()), "idle")
	ch <- prometheus.MustNewConstMetric(c.poolMax, prometheus.GaugeValue, float64(st.MaxConns()))
	ch <- prometheus.MustNewConstMetric(c.waits, prometheus.CounterValue, float64(st.EmptyAcquireCount()))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var ready, scheduled, running, failed, buffered int64
	err := pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE attempts < max_attempts AND run_at <= now() AND (locked_until IS NULL OR locked_until < now())),
		count(*) FILTER (WHERE attempts < max_attempts AND run_at > now()),
		count(*) FILTER (WHERE attempts < max_attempts AND locked_until >= now()),
		count(*) FILTER (WHERE attempts >= max_attempts),
		(SELECT count(*) FROM issue_pending)
		FROM jobs`).Scan(&ready, &scheduled, &running, &failed, &buffered)
	if err != nil {
		return // scrape still returns the in-process metrics
	}
	for state, n := range map[string]int64{"ready": ready, "scheduled": scheduled, "running": running, "failed": failed} {
		ch <- prometheus.MustNewConstMetric(c.jobs, prometheus.GaugeValue, float64(n), state)
	}
	ch <- prometheus.MustNewConstMetric(c.buffer, prometheus.GaugeValue, float64(buffered))
}

// Handler serves the registry in the Prometheus text format.
func Handler() http.Handler {
	return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{})
}

// StatusRecorder captures a response's status code for IngestRequests.
type StatusRecorder struct {
	http.ResponseWriter
	Code int
}

func (r *StatusRecorder) WriteHeader(code int) {
	r.Code = code
	r.ResponseWriter.WriteHeader(code)
}

// Code returns the status as a label value (200 when the handler never set one).
func (r *StatusRecorder) Label() string {
	if r.Code == 0 {
		return "200"
	}
	return strconv.Itoa(r.Code)
}

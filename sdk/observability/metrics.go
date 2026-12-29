package observability

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const namespace = "lifeholder"

// NewRegistry returns a registry with Go runtime and process collectors. A private registry (not
// prometheus.DefaultRegisterer) keeps tests independent and avoids global state.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

// MetricsHandler serves reg in the Prometheus text format; mount it on METRICS_ADDR only.
func MetricsHandler(reg *prometheus.Registry) http.Handler {
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}

// HTTPMetrics are recorded by the HTTP middleware. Labels use the ServeMux pattern, never the raw
// path, so ids in URLs do not explode cardinality.
type HTTPMetrics struct {
	Requests *prometheus.CounterVec
	Duration *prometheus.HistogramVec
	InFlight prometheus.Gauge
}

// NewHTTPMetrics registers the HTTP metrics on reg.
func NewHTTPMetrics(reg prometheus.Registerer) *HTTPMetrics {
	m := &HTTPMetrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "http", Name: "requests_total", Help: "HTTP requests by route and status class.",
		}, []string{"method", "route", "code"}),
		Duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace, Subsystem: "http", Name: "request_duration_seconds", Help: "HTTP request latency.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30},
		}, []string{"method", "route"}),
		InFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: "http", Name: "in_flight_requests", Help: "Requests being served, SSE included.",
		}),
	}
	reg.MustRegister(m.Requests, m.Duration, m.InFlight)
	return m
}

// JobMetrics are recorded by the jobs middleware.
type JobMetrics struct {
	Worked   *prometheus.CounterVec
	Duration *prometheus.HistogramVec
	LoopCuts prometheus.Counter
}

// NewJobMetrics registers the job metrics on reg.
func NewJobMetrics(reg prometheus.Registerer) *JobMetrics {
	m := &JobMetrics{
		Worked: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "jobs", Name: "worked_total", Help: "Jobs worked by kind, queue and outcome.",
		}, []string{"kind", "queue", "outcome"}),
		Duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace, Subsystem: "jobs", Name: "duration_seconds", Help: "Job work duration.",
			Buckets: prometheus.ExponentialBuckets(0.01, 3, 10),
		}, []string{"kind", "queue"}),
		LoopCuts: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "events", Name: "loop_cut_total", Help: "Events dropped by the dispatcher at depth >= 3.",
		}),
	}
	reg.MustRegister(m.Worked, m.Duration, m.LoopCuts)
	return m
}

// LLMMetrics count tokens and spend. The daily budget check reads CostUSD.
type LLMMetrics struct {
	Calls   *prometheus.CounterVec
	Tokens  *prometheus.CounterVec
	CostUSD *prometheus.CounterVec
	Latency *prometheus.HistogramVec
}

// NewLLMMetrics registers the LLM metrics on reg.
func NewLLMMetrics(reg prometheus.Registerer) *LLMMetrics {
	m := &LLMMetrics{
		Calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "llm", Name: "calls_total", Help: "LLM calls by provider, model, purpose and outcome.",
		}, []string{"provider", "model", "purpose", "outcome"}),
		Tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "llm", Name: "tokens_total", Help: "Tokens by direction (input, output, cache_read, cache_write).",
		}, []string{"provider", "model", "direction"}),
		CostUSD: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "llm", Name: "cost_usd_total", Help: "Estimated LLM spend in USD.",
		}, []string{"provider", "model"}),
		Latency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace, Subsystem: "llm", Name: "latency_seconds", Help: "LLM call latency.",
			Buckets: prometheus.ExponentialBuckets(0.25, 2, 10),
		}, []string{"provider", "model"}),
	}
	reg.MustRegister(m.Calls, m.Tokens, m.CostUSD, m.Latency)
	return m
}

// IngestMetrics describe how far each source lags behind and how many items it processed.
type IngestMetrics struct {
	Items      *prometheus.CounterVec
	LagSeconds *prometheus.GaugeVec
	LastSync   *prometheus.GaugeVec
}

// NewIngestMetrics registers the ingest metrics on reg. The "source" label is a fixed source name
// (gmail, drive, bank, ibkr), never an account id or email.
func NewIngestMetrics(reg prometheus.Registerer) *IngestMetrics {
	m := &IngestMetrics{
		Items: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "ingest", Name: "items_total", Help: "Ingested items by source and outcome.",
		}, []string{"source", "outcome"}),
		LagSeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: "ingest", Name: "lag_seconds", Help: "Age of the newest unprocessed item per source.",
		}, []string{"source"}),
		LastSync: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: "ingest", Name: "last_success_timestamp_seconds", Help: "Unix time of the last successful sync per source.",
		}, []string{"source"}),
	}
	reg.MustRegister(m.Items, m.LagSeconds, m.LastSync)
	return m
}

// DBMetrics count uses of the BYPASSRLS system pool.
type DBMetrics struct {
	SystemTx *prometheus.CounterVec
}

// NewDBMetrics registers the DB metrics on reg. The "reason" label is the fixed reason string
// passed to AsSystem (code, never data), so its cardinality is the number of call sites.
func NewDBMetrics(reg prometheus.Registerer) *DBMetrics {
	m := &DBMetrics{
		SystemTx: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "db", Name: "system_tx_total", Help: "AsSystem (RLS bypass) transactions by reason.",
		}, []string{"reason"}),
	}
	reg.MustRegister(m.SystemTx)
	return m
}

// ObserveSystemTx is the db.Options.OnSystem hook.
func (m *DBMetrics) ObserveSystemTx(reason string) { m.SystemTx.WithLabelValues(reason).Inc() }

// ParseMetrics watch the document parse workers (documents/parsebox): Enabled is 0 when startup
// fell back to parsing in the main process (alert on it: the backstop is off), Stops counts the
// workers that were killed, broke the protocol or could not be started.
type ParseMetrics struct {
	Enabled prometheus.Gauge
	Stops   *prometheus.CounterVec
}

// NewParseMetrics registers the parse worker metrics on reg.
func NewParseMetrics(reg prometheus.Registerer) *ParseMetrics {
	m := &ParseMetrics{
		Enabled: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: "documents", Name: "parse_workers_enabled",
			Help: "1 when document parsing runs in limited worker processes, 0 when in the main process.",
		}),
		Stops: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: "documents", Name: "parse_worker_stops_total",
			Help: "Parse workers that did not end cleanly, by op and reason (killed, exit, timeout, protocol, start).",
		}, []string{"op", "reason"}),
	}
	reg.MustRegister(m.Enabled, m.Stops)
	return m
}

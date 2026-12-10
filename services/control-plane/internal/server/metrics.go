package server

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type metrics struct {
	reg         *prometheus.Registry
	httpReqs    *prometheus.CounterVec
	httpLatency *prometheus.HistogramVec
	devices     *prometheus.GaugeVec
	workers     *prometheus.GaugeVec
	ops         *prometheus.CounterVec
	opLatency   *prometheus.HistogramVec
	runs        *prometheus.CounterVec
	steps       *prometheus.CounterVec
	outbox      prometheus.Gauge
	streams     prometheus.Gauge
	frames      prometheus.Counter
	leaseExpiry *prometheus.CounterVec
}

func newMetrics() *metrics {
	m := &metrics{reg: prometheus.NewRegistry()}
	m.httpReqs = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "df_http_requests_total", Help: "HTTP requests"}, []string{"route", "method", "code"})
	m.httpLatency = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "df_http_request_duration_seconds", Help: "HTTP latency", Buckets: prometheus.DefBuckets}, []string{"route"})
	m.devices = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "df_devices", Help: "Devices by observed state and engine"}, []string{"state", "engine"})
	m.workers = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "df_workers", Help: "Workers by status"}, []string{"status"})
	m.ops = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "df_operations_total", Help: "Completed operations"}, []string{"kind", "status"})
	m.opLatency = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "df_operation_duration_seconds", Help: "Operation latency from enqueue to completion",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300}}, []string{"kind"})
	m.runs = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "df_run_devices_total", Help: "Finished run-device executions"}, []string{"status"})
	m.steps = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "df_steps_total", Help: "Workflow step outcomes"}, []string{"type", "status"})
	m.outbox = prometheus.NewGauge(prometheus.GaugeOpts{Name: "df_outbox_pending", Help: "Unpublished outbox rows"})
	m.streams = prometheus.NewGauge(prometheus.GaugeOpts{Name: "df_stream_sessions", Help: "Active browser stream sessions on this replica"})
	m.frames = prometheus.NewCounter(prometheus.CounterOpts{Name: "df_stream_frames_total", Help: "Frames relayed to browsers"})
	m.leaseExpiry = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "df_lease_expirations_total", Help: "Operation leases that expired"}, []string{"outcome"})
	m.reg.MustRegister(m.httpReqs, m.httpLatency, m.devices, m.workers, m.ops, m.opLatency, m.runs, m.steps, m.outbox, m.streams, m.frames, m.leaseExpiry,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) { w.code = c; w.ResponseWriter.WriteHeader(c) }

// Unwrap lets websocket upgrades reach the underlying Hijacker.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) metricsMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		next.ServeHTTP(sw, r)
		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}
		s.metrics.httpReqs.WithLabelValues(route, r.Method, strconv.Itoa(sw.code)).Inc()
		s.metrics.httpLatency.WithLabelValues(route).Observe(time.Since(start).Seconds())
	})
}

func (s *Server) metricsHandler() http.Handler {
	h := promhttp.HandlerFor(s.metrics.reg, promhttp.HandlerOpts{})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.MetricsToken != "" && r.Header.Get("Authorization") != "Bearer "+s.cfg.MetricsToken {
			writeErr(w, r, errUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

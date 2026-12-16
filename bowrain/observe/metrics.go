package observe

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// HTTPMetrics holds the request metrics MetricsMiddleware records. The
// server records into the process-wide set on the default registry; a test
// makes a set of its own with NewHTTPMetrics, so its counts start at zero.
type HTTPMetrics struct {
	// RequestsTotal counts total HTTP requests.
	// PromQL: rate(bowrain_http_requests_total[5m])
	// Alert:  rate(bowrain_http_requests_total{status=~"5.."}[5m]) > 1
	RequestsTotal *prometheus.CounterVec

	// RequestDuration measures request latency.
	// PromQL: histogram_quantile(0.99, rate(bowrain_http_request_duration_seconds_bucket[5m]))
	RequestDuration *prometheus.HistogramVec

	// RequestsInFlight tracks concurrent in-flight requests.
	// PromQL: bowrain_http_requests_in_flight
	RequestsInFlight prometheus.Gauge

	// ResponseSizeBytes measures response payload size for a small set of
	// payload-hot routes (opted in via the middleware's sizeRoutes) so
	// payload-shape regressions on those endpoints are visible without paying
	// a second full-cardinality histogram across every route.
	// PromQL: histogram_quantile(0.99, rate(bowrain_http_response_size_bytes_bucket[5m]))
	ResponseSizeBytes *prometheus.HistogramVec
}

// NewHTTPMetrics creates the request metrics and registers them with reg.
func NewHTTPMetrics(reg prometheus.Registerer) *HTTPMetrics {
	f := promauto.With(reg)
	return &HTTPMetrics{
		RequestsTotal: f.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: "bowrain",
				Subsystem: "http",
				Name:      "requests_total",
				Help:      "Total HTTP requests by method, route pattern, and status code.",
			},
			[]string{"method", "route", "status"},
		),
		RequestDuration: f.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: "bowrain",
				Subsystem: "http",
				Name:      "request_duration_seconds",
				Help:      "HTTP request duration in seconds.",
				Buckets:   prometheus.DefBuckets,
			},
			[]string{"method", "route", "status"},
		),
		RequestsInFlight: f.NewGauge(prometheus.GaugeOpts{
			Namespace: "bowrain",
			Subsystem: "http",
			Name:      "requests_in_flight",
			Help:      "Current number of HTTP requests being processed.",
		}),
		ResponseSizeBytes: f.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: "bowrain",
				Subsystem: "http",
				Name:      "response_size_bytes",
				Help:      "HTTP response body size in bytes for selected payload-hot routes.",
				Buckets:   prometheus.ExponentialBuckets(256, 4, 10), // 256B … ~64MB
			},
			[]string{"method", "route", "status"},
		),
	}
}

// httpMetrics is the process-wide set MetricsMiddleware records into.
var httpMetrics = NewHTTPMetrics(prometheus.DefaultRegisterer)

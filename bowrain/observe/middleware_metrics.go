package observe

import (
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
)

// MetricsMiddleware returns Echo middleware that records into the
// process-wide request metrics (see HTTPMetrics.Middleware).
func MetricsMiddleware(sizeRoutes ...string) echo.MiddlewareFunc {
	return httpMetrics.Middleware(sizeRoutes...)
}

// Middleware returns Echo middleware that records Prometheus metrics into m
// for every HTTP request: total count, latency histogram, and in-flight gauge.
//
// Labels use the registered route pattern (c.Path()), e.g. "/api/v1/projects/:id",
// NOT the actual URL, to keep label cardinality bounded. The status label is
// the status the client receives, including a response the error handler
// writes for a returned error.
//
// sizeRoutes opts specific route patterns into the response-size histogram
// (ResponseSizeBytes). Only listed routes are observed so the extra
// histogram stays cheap; pass the payload-hot endpoints (e.g. the workspace
// project list and the translation dashboard).
func (m *HTTPMetrics) Middleware(sizeRoutes ...string) echo.MiddlewareFunc {
	sized := make(map[string]bool, len(sizeRoutes))
	for _, r := range sizeRoutes {
		sized[r] = true
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			m.RequestsInFlight.Inc()
			defer m.RequestsInFlight.Dec()

			start := time.Now()
			err := next(c)

			// A returned error has no response yet: Echo's error handler writes
			// it once the chain unwinds. Answer it here, so the status recorded
			// is the one the client receives. The error is still returned, and
			// the error handler finds the response committed when it runs again.
			var status int
			var size int64
			if r, rerr := echo.UnwrapResponse(c.Response()); rerr == nil {
				if err != nil && !r.Committed {
					c.Echo().HTTPErrorHandler(c, err)
				}
				status, size = r.Status, r.Size
			}
			duration := time.Since(start).Seconds()
			route := c.Path()
			if route == "" {
				route = "unknown"
			}
			method := c.Request().Method

			code := strconv.Itoa(status)
			m.RequestsTotal.WithLabelValues(method, route, code).Inc()
			m.RequestDuration.WithLabelValues(method, route, code).Observe(duration)
			if sized[route] {
				m.ResponseSizeBytes.WithLabelValues(method, route, code).
					Observe(float64(size))
			}

			return err
		}
	}
}

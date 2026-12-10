package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/jobs"
)

// aiUsageRanges are the ranges ?range= names.
var aiUsageRanges = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

// aiUsageNow is the clock the AI usage report reads; tests set it.
var aiUsageNow = time.Now

// HandleAdminAIUsage answers GET /api/admin/ai-usage: the AI token usage of a
// range (jobs.UsageReport). ?range=24h|7d|30d (default 24h), or ?from= and
// ?to= in RFC 3339, picks it; ?workspace= narrows to one workspace slug;
// ?bucket=hour|day (default hour up to two days, day beyond); ?split=
// operation|model|project (default operation).
func (s *Server) HandleAdminAIUsage(c *echo.Context) error {
	pg, ok := s.QuotaStore.(*jobs.QuotaStoreDB)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "usage tracking not configured"})
	}
	now := aiUsageNow().UTC()
	q := jobs.UsageQuery{To: now, Workspace: c.QueryParam("workspace"), Split: c.QueryParam("split"), Bucket: c.QueryParam("bucket"), Now: now}
	span, ok := aiUsageRanges[c.QueryParam("range")]
	if !ok {
		if r := c.QueryParam("range"); r != "" {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "range is one of 24h, 7d, 30d"})
		}
		span = aiUsageRanges["24h"]
	}
	q.From = now.Add(-span)
	if v := c.QueryParam("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "from is not an RFC 3339 time"})
		}
		q.From = t.UTC()
	}
	if v := c.QueryParam("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "to is not an RFC 3339 time"})
		}
		q.To = t.UTC()
	}
	if q.Split == "" {
		q.Split = "operation"
	}
	if q.Bucket == "" {
		q.Bucket = "hour"
		if q.To.Sub(q.From) > 48*time.Hour {
			q.Bucket = "day"
		}
	}
	report, err := pg.UsageReport(c.Request().Context(), q)
	if invalid, ok := errors.AsType[*jobs.UsageQueryError](err); ok {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: invalid.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, report)
}

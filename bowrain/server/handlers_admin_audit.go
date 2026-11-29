package server

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
	bevent "github.com/neokapi/neokapi/bowrain/event"
)

// HandleAdminAuditGaps reports what the audit trail is missing, across the
// instance: audit intents a change committed and nothing appended, change sets
// no audit row names, and chains that no longer verify. It reads one snapshot
// on a read-only transaction and writes nothing.
//
// GET /api/admin/audit/gaps?older_than=5m&window=24h&limit=100&chain=
//
// older_than is the age past which an intent or a change set counts as a gap
// rather than work in flight; window is how far back change sets are
// compared; chain verifies one chain instead of all. Durations take Go syntax
// (90s, 15m, 48h).
func (s *Server) HandleAdminAuditGaps(c *echo.Context) error {
	if s.AuditLogger == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "audit log not configured"})
	}
	q := bevent.AuditGapQuery{ChainKey: c.QueryParam("chain")}
	var err error
	if q.OlderThan, err = durationParam(c, "older_than"); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if q.Window, err = durationParam(c, "window"); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if v := c.QueryParam("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "limit must be a positive number"})
		}
		q.Limit = n
	}
	rep, err := s.AuditLogger.GapReport(c.Request().Context(), q)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, rep)
}

// durationParam reads a positive duration query parameter; absent is zero.
func durationParam(c *echo.Context, name string) (time.Duration, error) {
	v := c.QueryParam(name)
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, errors.New(name + " must be a positive duration, such as 15m or 24h")
	}
	return d, nil
}

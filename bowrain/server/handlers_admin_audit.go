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
// instance: audit intents nothing appended (and those the relay parked),
// change sets no audit row names, and chains that no longer verify. It reads
// one snapshot on a read-only transaction and writes nothing.
//
// GET /api/admin/audit/gaps?older_than=5m&window=24h&limit=100&chain=&max_chain_rows=20000&cursor=
//
// older_than is the age past which an intent or a change set is a gap rather
// than work in flight. window is how far back change sets are compared, and
// chain verifies one chain. Durations take Go syntax (90s, 15m, 48h).
//
// Each call is bounded. A list holds at most limit entries (at most 1000).
// Change sets come from the newest 50000 change log rows, and
// change_log_scan_capped says when the window holds more. At most
// max_chain_rows chain rows are verified (default 20000, at most 100000);
// next_cursor, passed back as cursor, continues from there. The call ends
// after 30 seconds.
func (s *Server) HandleAdminAuditGaps(c *echo.Context) error {
	if s.AuditLogger == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "audit log not configured"})
	}
	q := bevent.AuditGapQuery{ChainKey: c.QueryParam("chain"), Cursor: c.QueryParam("cursor")}
	var err error
	if q.OlderThan, err = durationParam(c, "older_than"); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if q.Window, err = durationParam(c, "window"); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if q.Limit, err = positiveParam(c, "limit"); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if q.MaxChainRows, err = positiveParam(c, "max_chain_rows"); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	rep, err := s.AuditLogger.GapReport(c.Request().Context(), q)
	if errors.Is(err, bevent.ErrBadGapCursor) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, rep)
}

// positiveParam reads a positive whole-number query parameter; absent is zero.
func positiveParam(c *echo.Context, name string) (int, error) {
	v := c.QueryParam(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, errors.New(name + " must be a positive number")
	}
	return n, nil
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

package server

import (
	"log/slog"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/airate"
)

// PaceAICalls holds every model call this server makes to its provider key's
// limits, under the same limiter the worker uses. The limiter's state is in
// the server's PostgreSQL database, so a person's request and a job's chunk
// on one key wait on the same pace, and on a 429 the key pauses for both.
// limits override the default limits of the platform's keys. A server started
// without a database (local development) sends its calls unpaced.
func (s *Server) PaceAICalls(limits airate.Limits) {
	if s.wsStores == nil || s.wsStores.pgDB == nil {
		slog.Warn("AI calls are not paced: the server has no PostgreSQL database")
		return
	}
	airate.Use(airate.NewLimiter(s.wsStores.pgDB, limits))
}

// interactiveAIWait is how long a person's request waits, in all, for its
// provider key's limits before it is answered 429 with the key's wait as
// Retry-After. A job's call waits as long as the limiter's bound allows.
const interactiveAIWait = 5 * time.Second

// aiWaitBudget gives every request's model calls the interactive wait budget.
// Work a handler detaches from the request (context.WithoutCancel) waits as a
// job does.
func aiWaitBudget() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			r := c.Request()
			c.SetRequest(r.WithContext(airate.WithWaitBudget(r.Context(), interactiveAIWait)))
			return next(c)
		}
	}
}

package server

import (
	"log/slog"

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

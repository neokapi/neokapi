package server

import (
	"context"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/event"
)

// eventClaimMaxAge is how long a claim is kept. The bus keeps a bounded
// stream, and an event that has left it cannot be delivered again, so a
// claim older than this protects nothing.
const eventClaimMaxAge = 30 * 24 * time.Hour

// eventClaimStale is how long a claim may stay unsettled before the sweeper
// reports it. It is longer than the longest act a consumer runs (a forge
// delivery is bounded at ten minutes), so a report names an act that stopped.
const eventClaimStale = time.Hour

// eventClaims is the server's claim store as the event package's interface,
// and nil when the server has none, so a consumer acts on every delivery
// rather than calling a nil store.
func (s *Server) eventClaims() event.EventClaims {
	if s.EventClaims == nil {
		return nil
	}
	return s.EventClaims
}

// actOnce runs act once per consumer and event id; see event.ActOnce. The
// error is the claim's, for a group handler to return so the event is
// delivered again; act's own error is kept on the claim.
func (s *Server) actOnce(consumer string, ev platev.Event, act func() error) error {
	_, err := event.ActOnce(context.Background(), s.eventClaims(), consumer, ev, act)
	return err
}

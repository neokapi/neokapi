package server

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/auth"
)

// trackEvent captures a product event that belongs to no person, if the server
// has an analytics key. distinctID is a workspace, a project or "server".
//
// The properties of an event hold no name, no email address and no words of a
// person, a workspace, a project or a document: only ids, kinds and counts
// (TestEventsHoldNoNames).
func (s *Server) trackEvent(distinctID, event string, properties map[string]any) {
	if s.PostHogClient == nil {
		return
	}
	s.PostHogClient.CaptureEvent(distinctID, event, properties)
}

// trackPersonEvent captures what the person userID did. It is sent only when
// that person said yes to usage data. For a request with a token, the person is
// the one the token belongs to.
func (s *Server) trackPersonEvent(ctx context.Context, userID, event string, properties map[string]any) {
	if s.PostHogClient == nil {
		return
	}
	s.PostHogClient.CapturePersonEvent(ctx, userID, event, properties)
}

// usageData returns the store of the answers about usage data, or nil when the
// server keeps none.
func (s *Server) usageData() auth.UsageDataStore {
	u, _ := s.AuthStore.(auth.UsageDataStore)
	return u
}

// usageDataConsent is the check behind each event of a person. A server that
// keeps no answers sends no such event.
func (s *Server) usageDataConsent(ctx context.Context, userID string) (bool, error) {
	u := s.usageData()
	if u == nil {
		return false, nil
	}
	return auth.UsageDataConsent(u)(ctx, userID)
}

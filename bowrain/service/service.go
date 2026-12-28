// Package service provides the shared business logic layer used by
// both the REST/gRPC server and the CLI.
package service

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/registry"
)

// EventTracker captures product analytics events. It is satisfied by
// *analytics.PostHogClient. Captures are fire-and-forget and must never block
// or fail a user operation; a nil tracker disables capture.
type EventTracker interface {
	// CaptureEvent takes an event that belongs to no person.
	CaptureEvent(distinctID, event string, properties map[string]any)
	// CapturePersonEvent takes what a person did, and drops it unless they
	// said yes to usage data.
	CapturePersonEvent(ctx context.Context, personID, event string, properties map[string]any)
}

// track fires the analytics event of what the person personID did, if a tracker
// is configured. Without a person it is an event of the server.
func track(ctx context.Context, t EventTracker, personID, event string, props map[string]any) {
	if t == nil {
		return
	}
	if personID == "" {
		t.CaptureEvent("server", event, props)
		return
	}
	t.CapturePersonEvent(ctx, personID, event, props)
}

// Services aggregates all service dependencies.
type Services struct {
	Project   *ProjectService
	Connector *ConnectorService
	Flow      *FlowService
	Auth      *AuthService
}

// NewServices creates the full service layer.
func NewServices(
	contentStore store.ContentStore,
	connectorReg *connector.Registry,
	formatReg *registry.FormatRegistry,
	toolReg *registry.ToolRegistry,
) *Services {
	ps := NewProjectService(contentStore)
	cs := NewConnectorService(contentStore, connectorReg)
	fs := NewFlowService(contentStore, formatReg, toolReg)

	return &Services{
		Project:   ps,
		Connector: cs,
		Flow:      fs,
	}
}

// SetEventTracker wires a product-analytics tracker into every service that
// captures domain events (epic 018 workstream D). Safe to call with nil and
// safe to skip entirely — capture is disabled either way.
func (s *Services) SetEventTracker(t EventTracker) {
	if s == nil {
		return
	}
	if s.Flow != nil {
		s.Flow.tracker = t
	}
	if s.Auth != nil {
		s.Auth.tracker = t
	}
}

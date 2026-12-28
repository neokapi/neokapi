package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/analytics"
)

// EventTracker captures product analytics events.
// Implementations should be safe to call concurrently and must not block.
type EventTracker interface {
	TrackEvent(ctx context.Context, userID, event string, properties map[string]any)
}

// WithEventTracker adds analytics event tracking for MCP activity.
func WithEventTracker(t EventTracker) Option {
	return func(s *MCPServer) { s.tracker = t }
}

// analyticsMiddleware returns an MCP receiving middleware that tracks
// mcp_session_start, mcp_tool_call, and mcp_resource_read events.
func (s *MCPServer) analyticsMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			var in admitted
			result, err := next(context.WithValue(ctx, admittedKey{}, &in), method, req)
			if err != nil {
				return result, err
			}

			// Fire-and-forget tracking after successful handling.
			switch method {
			case "initialize":
				s.trackSessionStart(ctx, req)
			case "tools/call":
				s.trackToolCall(ctx, req, in)
			case "resources/read":
				s.trackResourceRead(ctx, req, in)
			}

			return result, nil
		}
	}
}

// trackSessionStart emits an mcp_session_start event.
func (s *MCPServer) trackSessionStart(ctx context.Context, req mcp.Request) {
	userID := extractUserID(req)
	props := map[string]any{
		"transport": "streamable-http",
	}
	if wsID := extractWorkspaceID(req); wsID != "" {
		props["workspace_id"] = wsID
	}
	s.tracker.TrackEvent(ctx, userID, analytics.EventMCPSessionStart, props)
}

// admitted is what a call was allowed to reach, by the server's own ids. An
// event reports these and none of the caller's arguments: a caller may give the
// name of a project in place of its id, and any words at all in a call that
// fails.
type admitted struct {
	// name is the tool, resource template or prompt.
	name                   string
	workspaceID, projectID string
}

type admittedKey struct{}

// noteAdmitted records what authorize let the call c reach.
func noteAdmitted(ctx context.Context, c call, workspaceID, projectID string) {
	if in, ok := ctx.Value(admittedKey{}).(*admitted); ok {
		*in = admitted{name: c.name, workspaceID: workspaceID, projectID: projectID}
	}
}

// trackToolCall emits an mcp_tool_call event.
func (s *MCPServer) trackToolCall(ctx context.Context, req mcp.Request, in admitted) {
	props := analytics.Props(in.workspaceID, in.projectID)
	if raw, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
		props["tool_name"] = raw.Name
	}
	s.tracker.TrackEvent(ctx, extractUserID(req), analytics.EventMCPToolCall, props)
}

// trackResourceRead emits an mcp_resource_read event.
func (s *MCPServer) trackResourceRead(ctx context.Context, req mcp.Request, in admitted) {
	props := analytics.Props(in.workspaceID, in.projectID)
	if in.name != "" {
		props["resource"] = in.name
	}
	s.tracker.TrackEvent(ctx, extractUserID(req), analytics.EventMCPResourceRead, props)
}

// extractUserID returns the user ID from the request's bearer token info,
// or "anonymous" if not available.
func extractUserID(req mcp.Request) string {
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		return extra.TokenInfo.UserID
	}
	return "anonymous"
}

// extractWorkspaceID tries to get a workspace_id from the request's token extra data.
func extractWorkspaceID(req mcp.Request) string {
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		if ws, ok := extra.TokenInfo.Extra["workspace_id"].(string); ok {
			return ws
		}
	}
	return ""
}

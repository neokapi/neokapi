package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// mockTracker records analytics events for testing.
type mockTracker struct {
	mu     sync.Mutex
	events []trackedEvent
}

type trackedEvent struct {
	UserID     string
	Event      string
	Properties map[string]any
}

func (m *mockTracker) TrackEvent(_ context.Context, userID, event string, properties map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, trackedEvent{
		UserID:     userID,
		Event:      event,
		Properties: properties,
	})
}

func (m *mockTracker) lastEvent() trackedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.events) == 0 {
		return trackedEvent{}
	}
	return m.events[len(m.events)-1]
}

func TestTrackSessionStart(t *testing.T) {
	tracker := &mockTracker{}
	ms := &MCPServer{tracker: tracker}

	req := &mcp.ServerRequest[*mcp.InitializeParams]{
		Extra: &mcp.RequestExtra{
			TokenInfo: &auth.TokenInfo{UserID: "user-1"},
		},
	}
	ms.trackSessionStart(t.Context(), req)

	got := tracker.lastEvent()
	assert.Equal(t, "mcp_session_start", got.Event)
	assert.Equal(t, "user-1", got.UserID)
	assert.Equal(t, "streamable-http", got.Properties["transport"])
}

func TestTrackSessionStart_Anonymous(t *testing.T) {
	tracker := &mockTracker{}
	ms := &MCPServer{tracker: tracker}

	req := &mcp.ServerRequest[*mcp.InitializeParams]{}
	ms.trackSessionStart(t.Context(), req)

	got := tracker.lastEvent()
	assert.Equal(t, "anonymous", got.UserID)
	assert.Equal(t, "mcp_session_start", got.Event)
}

// An event of a tool call or of a resource read holds the ids that the server
// let the call reach, and none of the words that the caller gave.
func TestCallEventsHoldNoWordsOfTheCaller(t *testing.T) {
	cs := newTestContentStore(t)
	require.NoError(t, cs.CreateProject(t.Context(), &store.Project{
		ID: "p-1", Name: "Merger with Fabrikam", WorkspaceID: "ws-a", DefaultSourceLanguage: "en",
	}))
	args, err := json.Marshal(map[string]any{"workspace_id": "northwind", "project_id": "Merger with Fabrikam"})
	require.NoError(t, err)
	member := &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: "user-a"}}
	tool := &mcp.ServerRequest[*mcp.CallToolParamsRaw]{
		Params: &mcp.CallToolParamsRaw{Name: "get_project", Arguments: args}, Extra: member,
	}
	terms := &mcp.ServerRequest[*mcp.ReadResourceParams]{
		Params: &mcp.ReadResourceParams{URI: "brand://terminology/ws-a"}, Extra: member,
	}

	tests := []struct {
		name   string
		method string
		req    mcp.Request
		reach  func(ctx context.Context, s *MCPServer) error
		want   map[string]any
	}{
		{"a project by its name", "tools/call", tool, func(ctx context.Context, s *MCPServer) error {
			_, _, err := s.authorizeProject(ctx, toolCall(tool, "get_project"), "Merger with Fabrikam")
			return err
		}, map[string]any{"tool_name": "get_project", "workspace_id": "ws-a", "project_id": "p-1"}},
		{"a call that is not allowed", "tools/call", tool, func(ctx context.Context, s *MCPServer) error {
			_, err := s.authorizeWorkspace(ctx, toolCall(tool, "list_profiles"), "northwind")
			require.Error(t, err)
			return nil
		}, map[string]any{"tool_name": "get_project"}},
		{"a resource", "resources/read", terms, func(ctx context.Context, s *MCPServer) error {
			_, err := s.authorizeWorkspace(ctx, resourceCall(member, "brand_terminology"), "ws-a")
			return err
		}, map[string]any{"resource": "brand_terminology", "workspace_id": "ws-a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracker := &mockTracker{}
			s := &MCPServer{
				tracker: tracker, contentStore: cs,
				membership: &fakeMembership{members: map[string]bool{"ws-a/user-a": true}},
			}
			handler := s.analyticsMiddleware()(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
				return nil, tt.reach(ctx, s)
			})
			_, err := handler(t.Context(), tt.method, tt.req)
			require.NoError(t, err)
			assert.Equal(t, "user-a", tracker.lastEvent().UserID)
			assert.Equal(t, tt.want, tracker.lastEvent().Properties)
		})
	}
}

func TestAnalyticsMiddleware_OnlyTracksOnSuccess(t *testing.T) {
	tracker := &mockTracker{}
	ms := &MCPServer{tracker: tracker}

	mw := ms.analyticsMiddleware()

	// Simulate a failing handler — should NOT track.
	failHandler := mw(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		return nil, assert.AnError
	})

	req := &mcp.ServerRequest[*mcp.ReadResourceParams]{
		Params: &mcp.ReadResourceParams{URI: "brand://profiles/x"},
	}
	_, err := failHandler(t.Context(), "resources/read", req)
	require.Error(t, err)
	assert.Empty(t, tracker.events)
}

func TestAnalyticsMiddleware_TracksOnSuccess(t *testing.T) {
	tracker := &mockTracker{}
	ms := &MCPServer{tracker: tracker}

	mw := ms.analyticsMiddleware()

	successHandler := mw(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		return nil, nil
	})

	req := &mcp.ServerRequest[*mcp.CallToolParamsRaw]{
		Params: &mcp.CallToolParamsRaw{Name: "check_vocabulary"},
		Extra: &mcp.RequestExtra{
			TokenInfo: &auth.TokenInfo{UserID: "user-6"},
		},
	}
	_, err := successHandler(t.Context(), "tools/call", req)
	require.NoError(t, err)

	got := tracker.lastEvent()
	assert.Equal(t, "mcp_tool_call", got.Event)
	assert.Equal(t, "check_vocabulary", got.Properties["tool_name"])
}

func TestAnalyticsMiddleware_IgnoresUnknownMethods(t *testing.T) {
	tracker := &mockTracker{}
	ms := &MCPServer{tracker: tracker}

	mw := ms.analyticsMiddleware()
	handler := mw(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		return nil, nil
	})

	req := &mcp.ServerRequest[*mcp.ListToolsParams]{}
	_, err := handler(t.Context(), "tools/list", req)
	require.NoError(t, err)
	assert.Empty(t, tracker.events)
}

func TestExtractUserID_WithToken(t *testing.T) {
	req := &mcp.ServerRequest[*mcp.CallToolParamsRaw]{
		Extra: &mcp.RequestExtra{
			TokenInfo: &auth.TokenInfo{UserID: "user-99"},
		},
	}
	assert.Equal(t, "user-99", extractUserID(req))
}

func TestExtractUserID_NoExtra(t *testing.T) {
	req := &mcp.ServerRequest[*mcp.CallToolParamsRaw]{}
	assert.Equal(t, "anonymous", extractUserID(req))
}

func TestExtractUserID_NoTokenInfo(t *testing.T) {
	req := &mcp.ServerRequest[*mcp.CallToolParamsRaw]{
		Extra: &mcp.RequestExtra{
			Header: http.Header{},
		},
	}
	assert.Equal(t, "anonymous", extractUserID(req))
}

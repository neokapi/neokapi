package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platagent "github.com/neokapi/neokapi/bowrain/core/agent"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A conversation is reached only by its owner in its own workspace. Another
// user in the same workspace, and the same user id in another workspace, get
// 404 on every conversation route, and the conversation, its messages, its
// tool calls and its session grant are left as they were.
func TestBravoConversationRoutes_OnlyTheOwner(t *testing.T) {
	srv := setupAgentTestServer(t)
	require.NotNil(t, srv.SessionStore)
	e := srv.GetEcho()
	ctx := t.Context()

	owner := platagent.Owner{WorkspaceID: "ws-a", UserID: "alice"}
	conv, err := srv.AgentService.CreateConversation(ctx, owner.WorkspaceID, owner.UserID, "", "Alice's chat")
	require.NoError(t, err)
	_, assistantMsg, err := srv.AgentService.SendMessage(ctx, owner, conv.ID, "Hello")
	require.NoError(t, err)
	tc := &platagent.ToolCall{MessageID: assistantMsg.ID, ToolName: "connector_push", Status: platagent.ToolCallNeedsApproval}
	require.NoError(t, srv.AgentStore.AddToolCall(ctx, tc))
	ownGrant := CreateSessionGrantForMode(conv.ID, owner.UserID, platauth.AgentModeAsk, platauth.PermViewContent, nil)
	require.NoError(t, SetSessionGrant(ctx, srv.SessionStore, ownGrant))

	// bob's own conversation in the same workspace, to name alice's tool call
	// through a conversation bob does own.
	bobsConv, err := srv.AgentService.CreateConversation(ctx, "ws-a", "bob", "", "Bob's chat")
	require.NoError(t, err)

	type route struct {
		name    string
		handler func(*echo.Context) error
		body    string
		convID  string
	}
	routes := []route{
		{"get", srv.HandleGetBravoConversation, "", conv.ID},
		{"list messages", srv.HandleListBravoMessages, "", conv.ID},
		{"send message", srv.HandleSendBravoMessage, `{"content":"hi"}`, conv.ID},
		{"update mode", srv.HandleUpdateBravoMode, `{"mode":"coworker"}`, conv.ID},
		{"approve tool call", srv.HandleApproveBravoToolCall, "", conv.ID},
		{"deny tool call", srv.HandleDenyBravoToolCall, "", conv.ID},
		{"approve through own conversation", srv.HandleApproveBravoToolCall, "", bobsConv.ID},
		{"cancel", srv.HandleCancelBravoConversation, "", conv.ID},
		{"delete", srv.HandleDeleteBravoConversation, "", conv.ID},
	}
	callers := []platagent.Owner{
		{WorkspaceID: "ws-a", UserID: "bob"},   // another user in the workspace
		{WorkspaceID: "ws-b", UserID: "alice"}, // the same user id in another workspace
	}

	for _, caller := range callers {
		for _, r := range routes {
			if r.convID == bobsConv.ID && caller.UserID != "bob" {
				continue
			}
			t.Run(caller.WorkspaceID+"/"+caller.UserID+"/"+r.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(r.body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				c := e.NewContext(req, rec)
				c.SetPathValues(echo.PathValues{{Name: "ws", Value: "demo"}, {Name: "id", Value: r.convID}, {Name: "tcid", Value: tc.ID}})
				c.Set("user_id", caller.UserID)
				c.Set("workspace_id", caller.WorkspaceID)

				_ = r.handler(c)
				assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
				assert.NotContains(t, rec.Body.String(), "Alice's chat")
			})
		}
	}

	got, err := srv.AgentService.GetConversation(ctx, owner, conv.ID)
	require.NoError(t, err, "the conversation is still there")
	assert.Equal(t, platagent.ConversationActive, got.Status)
	msgs, err := srv.AgentService.ListMessages(ctx, owner, conv.ID, 50, 0)
	require.NoError(t, err)
	require.Len(t, msgs, 2, "no message was added")
	require.Len(t, msgs[1].ToolCalls, 1)
	assert.Equal(t, platagent.ToolCallNeedsApproval, msgs[1].ToolCalls[0].Status)
	grant, err := GetSessionGrant(ctx, srv.SessionStore, conv.ID)
	require.NoError(t, err)
	assert.Equal(t, ownGrant.Permissions, grant.Permissions, "the session grant was not replaced")

	// The owner still reaches every route.
	call := func(h func(*echo.Context) error, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "demo"}, {Name: "id", Value: conv.ID}, {Name: "tcid", Value: tc.ID}})
		c.Set("user_id", owner.UserID)
		c.Set("workspace_id", owner.WorkspaceID)
		_ = h(c)
		return rec.Code
	}
	assert.Equal(t, http.StatusOK, call(srv.HandleGetBravoConversation, ""))
	assert.Equal(t, http.StatusOK, call(srv.HandleListBravoMessages, ""))
	assert.Equal(t, http.StatusOK, call(srv.HandleSendBravoMessage, `{"content":"hi"}`))
	assert.Equal(t, http.StatusOK, call(srv.HandleUpdateBravoMode, `{"mode":"coworker"}`))
	assert.Equal(t, http.StatusOK, call(srv.HandleApproveBravoToolCall, ""))
	assert.Equal(t, http.StatusOK, call(srv.HandleCancelBravoConversation, ""))
	assert.Equal(t, http.StatusNoContent, call(srv.HandleDeleteBravoConversation, ""))
}

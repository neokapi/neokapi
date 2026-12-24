package server

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// Every MCP tool that returns a block's text, its translations, or a diff of
// them asks for view_content, as the REST routes do. A member who holds every
// other permission and has view_content denied reads none of it.
func TestMCPContentReads_TakeViewContent(t *testing.T) {
	env := newCallerEnv(t)
	srv, ctx := env.srv, t.Context()

	blk := model.NewBlock("v1", "Hello")
	blk.Translatable = true
	blk.SetTargetText("de", "Hallo")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, env.pid, "main", "en.json", []*model.Block{blk}))
	stored, err := srv.ContentStore.(store.BlockWriteStore).ItemBlocks(ctx, env.pid, "main", "en.json", []string{"v1"})
	require.NoError(t, err)
	require.Len(t, stored, 1)

	// shows is the block text the tool returns to the owner; a diff of main
	// against itself returns none.
	reads := []struct {
		tool  string
		args  map[string]any
		shows string
	}{
		{"list_blocks", map[string]any{"project_id": env.pid}, "Hello"},
		{"get_block", map[string]any{"project_id": env.pid, "block_id": stored[0].Block.ID}, "Hallo"},
		{"diff_streams", map[string]any{"project_id": env.pid, "stream_name": "main"}, ""},
		{"read_blocks", map[string]any{"project_id": env.pid, "stream": "main", "doc": "en.json"}, "Hallo"},
	}
	call := func(session *mcp.ClientSession, tool string, args map[string]any) (*mcp.CallToolResult, error) {
		return session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	}

	session := mcpSession(t, srv, env.jwts["owner"])
	for _, r := range reads {
		res, err := call(session, r.tool, r.args)
		require.NoError(t, err, r.tool)
		raw, _ := json.Marshal(res)
		assert.False(t, res.IsError, "%s is open to the owner: %s", r.tool, raw)
		assert.Contains(t, string(raw), r.shows, r.tool)
	}

	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: env.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: ownerID(t, env),
		DeniedPerms: platauth.PermViewContent,
	}, nil))
	session = mcpSession(t, srv, env.jwts["owner"])
	for _, r := range reads {
		res, err := call(session, r.tool, r.args)
		raw, _ := json.Marshal(res)
		assert.True(t, err != nil || res.IsError, "%s: %s", r.tool, raw)
		assert.NotContains(t, string(raw), "Hello", r.tool)
		assert.NotContains(t, string(raw), "Hallo", r.tool)
	}
	assert.False(t, callTool(t, session, "get_project", map[string]any{"project_id": env.pid}),
		"a project whose content is out of view is not found")
}

// ownerID is the id of env's owner.
func ownerID(t *testing.T, env *callerEnv) string {
	t.Helper()
	u, err := env.srv.AuthStore.GetUserByEmail(t.Context(), "pm-admin@example.com")
	require.NoError(t, err)
	return u.ID
}

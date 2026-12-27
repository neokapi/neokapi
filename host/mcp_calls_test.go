//go:build !js

package host

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The count has each tool that ran, one that failed included, and never a name
// that the server does not have.
func TestMCPToolCallsCountsTheToolsThatRan(t *testing.T) {
	ctx := t.Context()
	a := &App{}
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	server.AddReceivingMiddleware(a.MCPCallsMiddleware())
	schema := map[string]any{"type": "object"}
	result := func(failed bool) mcp.ToolHandler {
		return func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{IsError: failed}, nil
		}
	}
	server.AddTool(&mcp.Tool{Name: "check_file", InputSchema: schema}, result(false))
	server.AddTool(&mcp.Tool{Name: "project_push", InputSchema: schema}, result(true))
	a.mcpCalls.fromPlugin("project_push", "bowrain")

	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	require.NoError(t, err)
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	defer cs.Close()
	assert.Empty(t, a.MCPToolCalls())

	for _, name := range []string{"check_file", "project_push", "check_file"} {
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name})
		require.NoError(t, err)
	}
	_, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "acme/contract.docx"})
	require.Error(t, err)
	_, err = cs.ListTools(ctx, nil)
	require.NoError(t, err)

	assert.Equal(t, []MCPToolCall{
		{Tool: "check_file", Calls: 2},
		{Plugin: "bowrain", Tool: "project_push", Calls: 1},
	}, a.MCPToolCalls())
}

package mcp

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// A tool call that names the reserved stream value is refused, under each
// argument name a tool takes a stream by.
func TestAToolCallNamingTheReservedStreamIsRefused(t *testing.T) {
	ts, _ := setupTestMCPServer(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: ts.URL, HTTPClient: ts.Client()}, nil)
	require.NoError(t, err)
	defer session.Close()

	for tool, argument := range map[string]string{"list_blocks": "stream", "diff_streams": "stream_name", "merge_stream": "stream_name"} {
		_, err := session.CallTool(t.Context(), &mcp.CallToolParams{
			Name: tool, Arguments: map[string]any{"project_id": "p", argument: store.StreamRetired}})
		require.ErrorContains(t, err, store.ErrReservedStream.Error(), tool)
	}
}

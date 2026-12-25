//go:build !js

package host

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/project"
)

// A write in a process that serves an MCP client is the client's agent's, also
// where the environment asks for a person.
func TestCommandActorIsTheAgentWhileServingMCP(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CODEX_SESSION_ID", "")
	for _, env := range []string{"", string(optypes.ActorPerson)} {
		t.Setenv(EnvActor, env)
		var app App
		app.NoteMCPSession(t.Context(), "", "")
		resolved, err := app.commandActor()
		require.NoError(t, err)
		require.Equal(t, optypes.Actor{Kind: optypes.ActorAgent, Session: MCPSessionID()}, resolved.Actor)
	}
}

// Everything that `kapi mcp` records in a project is the agent's, whatever its
// host is called and whatever the environment it was started in says.
func TestEveryWriteOfTheMCPServerIsTheAgents(t *testing.T) {
	app, _ := contextOpsApp(t)
	app.InitRegistries()
	for name, value := range map[string]string{
		project.NoProjectEnvVar: "1", EnvActor: string(optypes.ActorPerson), "CLAUDECODE": "", "CODEX_SESSION_ID": "",
	} {
		t.Setenv(name, value)
	}
	root := contextOpsProject(t, "mcp-actor")
	server := mcp.NewServer(&mcp.Implementation{Name: "kapi", Version: "test"}, nil)
	ApplyMCPToolFactories(server, app)
	server.AddReceivingMiddleware(app.MCPSessionMiddleware())
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "an-unknown-host", Version: "test"}, nil).Connect(t.Context(), clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	var page mcpPage
	isErr, body := callEditTool(t, session, "read_blocks", map[string]any{"doc": "config/app.yaml", "project": root}, &page)
	require.False(t, isErr, body)
	ref, rev, _ := page.blockWith(t, "utilise")
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"context_note", map[string]any{"term": "use", "instead_of": []string{"utilise"}, "path": "config/app.yaml", "quote": "utilise"}},
		{"context_note", map[string]any{"from": "leverage", "to": "use", "path": "config/app.yaml", "suggest": true}},
		{"apply_edits", map[string]any{"ops": []any{map[string]any{"op": "term", "action": "upsert", "term": "leverage", "replacement": "use", "locale": "en", "status": "forbidden"}}}},
		{"apply_edits", map[string]any{"ops": []any{map[string]any{"op": "replace_text", "at": ref, "if_match": rev, "edits": []any{map[string]any{"find": "utilise", "text": "use"}}}}}},
	}
	for _, call := range calls {
		call.args["project"] = root
		var answer any
		isErr, body := callEditTool(t, session, call.tool, call.args, &answer)
		require.False(t, isErr, "%s %v: %s", call.tool, call.args, body)
	}

	var refused any
	isErr, body = callEditTool(t, session, "apply_edits", map[string]any{"project": root, "ops": []any{map[string]any{
		"op": "memory", "action": "add",
		"from": map[string]any{"edition": "en", "text": "Save"}, "to": map[string]any{"edition": "nb", "text": "Lagre"},
	}}}, &refused)
	require.True(t, isErr, "a person's own command adds to the content memory; an agent's call does not: %s", body)
	require.Contains(t, body, "agent an-unknown-host")

	log, err := app.ContextOperations(t.Context(), ContextLogRequest{Project: recipeOf(root), Subjects: true})
	require.NoError(t, err)
	var kinds []contextop.Kind
	for _, op := range log.Operations {
		require.Equal(t, optypes.ActorAgent, op.Actor.Kind, "%s %s", op.Kind, op.ID)
		require.Equal(t, "an-unknown-host", op.Actor.Name, "%s %s", op.Kind, op.ID)
		kinds = append(kinds, op.Kind)
	}
	require.ElementsMatch(t, []contextop.Kind{contextop.KindObserve, contextop.KindCorrect, contextop.KindEdit}, kinds)
}

package mcp

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/change"
)

// Every tool, resource template and prompt the server offers declares what it
// asks of its caller (access.go), and every declaration names one it offers.
// A new one fails here until it declares its permission.
func TestEveryCallDeclaresItsAccess(t *testing.T) {
	ctx := t.Context()
	voice := &memVoiceStore{}
	ms, err := NewMCPServerWithStore(voice, newTestContentStore(t), Config{}, WithSandbox(&mockSandbox{}),
		WithChangeService(func(context.Context, string, string, string, string) (*change.Service, func(context.Context, *change.Result), error) {
			return nil, nil, errors.New("not called")
		}))
	require.NoError(t, err)

	serverSide, clientSide := mcp.NewInMemoryTransports()
	_, err = ms.server.Connect(ctx, serverSide, nil)
	require.NoError(t, err)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "access", Version: "1"}, nil).Connect(ctx, clientSide, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	var tools, resources, prompts []string
	for tool, err := range session.Tools(ctx, nil) {
		require.NoError(t, err)
		tools = append(tools, tool.Name)
	}
	for r, err := range session.ResourceTemplates(ctx, nil) {
		require.NoError(t, err)
		resources = append(resources, r.Name)
	}
	for p, err := range session.Prompts(ctx, nil) {
		require.NoError(t, err)
		prompts = append(prompts, p.Name)
	}
	plain, err := session.ListResources(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, plain.Resources, "a resource with a fixed URI needs a declaration of its own")

	assert.ElementsMatch(t, slices.Collect(maps.Keys(toolAccess)), tools)
	assert.ElementsMatch(t, slices.Collect(maps.Keys(resourceAccess)), resources)
	assert.ElementsMatch(t, slices.Collect(maps.Keys(promptAccess)), prompts)

	for name, a := range toolAccess {
		assert.NotEmpty(t, a.on, "%s says what it acts on", name)
	}
}

// A tool with no declaration is refused to a member who holds everything.
func TestAuthorize_RefusesAnUndeclaredCall(t *testing.T) {
	s := &MCPServer{membership: &fakeMembership{members: map[string]bool{"ws-a/user-a": true}}}
	_, err := s.authorizeWorkspace(t.Context(), toolCall(callAs("user-a"), "new_tool"), "ws-a")
	require.ErrorIs(t, err, ErrNotPermitted)
}

// A project of another workspace the caller also belongs to is not found
// through a connector of this one.
func TestConnectorTools_RefuseAProjectOfAnotherWorkspace(t *testing.T) {
	f := newTenantFixture(t)
	f.ms.membership = &fakeMembership{members: map[string]bool{
		tenantOwn + "/" + tenantUser: true, tenantOther + "/" + tenantUser: true,
	}}
	_, _, err := f.ms.handleConnectorPush(t.Context(), callAs(tenantUser), connectorPushInput{
		WorkspaceID: tenantOwn, ProjectID: f.other, ConnectorID: "c1",
	})
	require.ErrorIs(t, err, ErrProjectNotFound)
	assert.Empty(t, f.connectors.projects)
}

// Running code on the server's host is refused wherever membership is
// enforced, and stands without it.
func TestExecuteScript_RefusedWhereMembershipIsEnforced(t *testing.T) {
	in := executeScriptInput{Language: "python", Code: "print('x')"}
	s := &MCPServer{sandbox: &mockSandbox{}, membership: &fakeMembership{}}
	_, _, err := s.handleExecuteScript(t.Context(), callAs("user-a"), in)
	require.ErrorIs(t, err, ErrNotPermitted)

	open := &MCPServer{sandbox: &mockSandbox{}}
	_, _, err = open.handleExecuteScript(context.Background(), nil, in)
	require.NoError(t, err)
}

// A flow with a language pinned in a step takes translate in that language
// when the call names none.
func TestRunFlow_TakesTranslateInTheLanguagesItWrites(t *testing.T) {
	f := newTenantFixture(t)
	run := platauth.PermRunFlows
	f.ms.membership = &fakeMembership{members: map[string]bool{tenantOwn + "/" + tenantUser: true}, permissions: &run}
	_, _, err := f.ms.handleRunFlow(t.Context(), callAs(tenantUser), runFlowInput{
		ProjectID: f.own, FlowName: "pseudo-translate", TargetLocale: "fr",
	})
	require.ErrorIs(t, err, ErrNotPermitted)

	run |= platauth.PermTranslate
	_, _, err = f.ms.handleRunFlow(t.Context(), callAs(tenantUser), runFlowInput{
		ProjectID: f.own, FlowName: "pseudo-translate", TargetLocale: "fr",
	})
	require.NotErrorIs(t, err, ErrNotPermitted)
}

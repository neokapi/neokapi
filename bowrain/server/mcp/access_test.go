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
	"github.com/neokapi/neokapi/memory"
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

// Each call that declares a permission is refused to a member who holds every
// permission but that one, as its REST route refuses them.
func TestAuthorize_RefusesAMemberWithoutTheDeclaredPermission(t *testing.T) {
	for name, a := range toolAccess {
		if a.need.Permission == 0 || a.on == onHost {
			continue
		}
		t.Run(name, func(t *testing.T) {
			held := platauth.PermAll &^ a.need.Permission
			s := &MCPServer{membership: &fakeMembership{members: map[string]bool{"ws-a/user-a": true}, permissions: &held}}
			project := ""
			if a.on == onProject {
				project = "p1"
			}
			_, _, err := s.authorize(t.Context(), toolCall(callAs("user-a"), name), "ws-a", project)
			require.ErrorIs(t, err, ErrNotPermitted)

			all := platauth.PermAll
			s.membership = &fakeMembership{members: map[string]bool{"ws-a/user-a": true}, permissions: &all}
			_, _, err = s.authorize(t.Context(), toolCall(callAs("user-a"), name), "ws-a", project)
			require.NoError(t, err)
		})
	}
}

// tm_search reads the workspace's content memory, which its REST route
// GET /:ws/translation-memory gives only to a member who may view content.
func TestMemorySearch_TakesViewContent(t *testing.T) {
	held := platauth.PermAll &^ platauth.PermViewContent
	s := &MCPServer{
		membership:     &fakeMembership{members: map[string]bool{"ws-a/user-a": true}, permissions: &held},
		memoryResolver: noMemory{},
	}
	_, _, err := s.handleMemorySearch(t.Context(), callAs("user-a"), memorySearchInput{WorkspaceID: "ws-a", Text: "Hello"})
	require.ErrorIs(t, err, ErrNotPermitted)
}

// noMemory is a resolver no permitted call reaches.
type noMemory struct{}

func (noMemory) GetMemory(string) (memory.Store, error) { return nil, errors.New("reached the store") }

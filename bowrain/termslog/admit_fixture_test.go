package termslog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// admitRoles are the roles a test's admission judges a push by: what a
// member may do on each project, and on the workspace.
type admitRoles struct {
	Project   func(ctx context.Context, projectID string, by platstore.Pusher) (platauth.Permission, error)
	Workspace func(ctx context.Context, by platstore.Pusher) (platauth.Permission, error)
}

// gatePrincipal is the principal a gate's roles give pushedBy in projectID,
// with what they give it in every other project of the harbour workspace, as
// bowrain/principal's resolver does from a member's roles.
func gatePrincipal(ctx context.Context, t *testing.T, cs *bstore.PostgresStore, g admitRoles, projectID string, pushedBy platstore.Pusher) principal.Principal {
	t.Helper()
	p := principal.Principal{Kind: principal.Person, UserID: pushedBy.UserID, Tool: pushedBy.Tool, TokenID: pushedBy.TokenID, ProjectID: projectID}
	if pushedBy.Tool != "" {
		p.Kind = principal.Tool
	}
	var err error
	p.Project, err = g.Project(ctx, projectID, pushedBy)
	require.NoError(t, err)
	p.Workspace = p.Project
	if g.Workspace != nil {
		p.Workspace, err = g.Workspace(ctx, pushedBy)
		require.NoError(t, err)
	}
	projects, err := bstore.LedgerReadsAt(cs.DB()).WorkspaceProjects(ctx, "ws-harbour")
	require.NoError(t, err)
	p.Elsewhere = map[string]principal.Standing{}
	for _, pr := range projects {
		if pr.ID != projectID {
			held, err := g.Project(ctx, pr.ID, pushedBy)
			require.NoError(t, err)
			p.Elsewhere[pr.ID] = principal.Standing{Permissions: held}
		}
	}
	return p
}

// admitPushed stores a push's objects in a project's log as the server
// accepts a push: through admission, judged by the principal the gate's
// roles give pushedBy.
func admitPushed(t *testing.T, cs *bstore.PostgresStore, g admitRoles, projectID string, pushedBy platstore.Pusher, objects ...platstore.ContextObject) error {
	t.Helper()
	ctx := t.Context()
	key, err := cs.ContextKey(ctx, projectID)
	require.NoError(t, err)
	var ops []workspace.Op
	for _, obj := range objects {
		if strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			decoded, err := workspace.DecodeSegment(obj.Data, workspace.ProjectKey(key))
			require.NoError(t, err)
			ops = append(ops, decoded...)
		}
	}
	p := gatePrincipal(ctx, t, cs, g, projectID, pushedBy)
	return cs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		_, err := admission.Admit(ctx, tx, p, admission.Project{ID: projectID, Key: workspace.ProjectKey(key)},
			admission.Batch{Ops: ops, Objects: objects, Pushed: true})
		return err
	})
}

// approve puts operations that wait for review in force, as a reviewer who
// was shown what they change approves them.
func approve(t *testing.T, cs *bstore.PostgresStore, projectID string, ids ...string) {
	t.Helper()
	ctx := t.Context()
	key, err := cs.ContextKey(ctx, projectID)
	require.NoError(t, err)
	project := admission.Project{ID: projectID, Key: workspace.ProjectKey(key)}
	require.NoError(t, cs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		shown, err := admission.Changes(ctx, tx, project, ids)
		if err != nil {
			return err
		}
		_, err = admission.Release(ctx, tx, project, principal.Principal{
			Kind: principal.Person, UserID: "reviewer", ProjectID: projectID, Project: platauth.PermAll, Workspace: platauth.PermAll,
		}, ids, admission.ChangeDigest(shown))
		return err
	}))
}

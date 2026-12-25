package host

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
)

// judgingRemote is a folder that governs what it holds, as a server does.
type judgingRemote struct{ workspace.Remote }

func (r judgingRemote) Describe() workspace.RemoteDescriptor {
	d := r.Remote.Describe()
	d.Governed = true
	return d
}

// List answers that this server says of no operation that it is admitted. Its
// verdicts are in its log.
func (r judgingRemote) List(ctx context.Context, dir string) ([]string, error) {
	if dir == workspace.RemoteJudgedDir {
		return nil, workspace.ErrNoJudgements
	}
	return r.Remote.List(ctx, dir)
}

// judge puts a verdict on the remote dir holds.
func judge(t *testing.T, dir string, verdict workspace.Op) {
	t.Helper()
	verdict.ID = workspace.NewOpID(time.Now(), "")
	data, err := workspace.EncodeSegment([]workspace.Op{verdict})
	require.NoError(t, err)
	require.NoError(t, workspace.NewFileRemote(dir).Put(t.Context(), workspace.Object{Name: workspace.SegmentName("server", verdict.ID), Data: data}))
}

// writesSince lists the operations a push sends that were recorded after seq.
func writesSince(t *testing.T, ws *workspace.Workspace, key workspace.ProjectKey, seq int64) []string {
	t.Helper()
	ops, err := ws.Select(t.Context(), workspace.OpQuery{Project: key, After: seq})
	require.NoError(t, err)
	var ids []string
	for _, op := range ops {
		if op.Kind == projector.KindTerms || op.Kind == projector.KindRules || strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			ids = append(ids, op.ID)
		}
	}
	require.NotEmpty(t, ids)
	return ids
}

// TestPullNamesTheRulesThatWaitForApproval: a pull that reads that the server
// keeps a pushed rule for approval says so once, and a pull that reads that it
// keeps a removal says that the rule still applies. A rule another machine
// never had in force is not named there.
func TestPullNamesTheRulesThatWaitForApproval(t *testing.T) {
	first, second := sharedVenueProject(t)
	ctx := t.Context()
	dir := t.TempDir()
	RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return judgingRemote{workspace.NewFileRemote(dir)}, nil
	})
	app, _ := contextOpsApp(t)
	other, _ := contextOpsApp(t)
	ws, err := app.Workspace(ctx)
	require.NoError(t, err)
	key := workspace.ProjectKey(projectIDFor("ctxsync-shared"))

	rule := proposeUtilise(t, app, first, person)
	kept, err := app.KeepContextOperation(ctx, ContextKeepRequest{Actor: person, Project: recipeOf(first), ID: rule.ID})
	require.NoError(t, err)
	cased, err := app.RecordContextObservation(ctx, ContextObserveRequest{
		Actor: person, Project: recipeOf(first), Term: "kapi", InsteadOf: []string{"Kapi"},
	})
	require.NoError(t, err)
	_, err = app.KeepContextOperation(ctx, ContextKeepRequest{Actor: person, Project: recipeOf(first), ID: cased.ID})
	require.NoError(t, err)
	_, err = app.PushProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	added := writesSince(t, ws, key, 0)

	verdict, err := workspace.GateVerdict(key, time.Now(), added)
	require.NoError(t, err)
	judge(t, dir, verdict)
	pulled, err := app.PullProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	assert.Equal(t, []connector.WaitingChange{
		{Kind: connector.ConflictTerm, Name: "utilise", Change: connector.ChangeAdded},
		{Kind: connector.ConflictTerm, Name: "Kapi", Change: connector.ChangeAdded},
	}, pulled.Waiting)
	var text strings.Builder
	require.NoError(t, pulled.FormatText(&text))
	assert.Contains(t, text.String(), "2 changes to the project's rules wait for approval:\n"+
		"  utilise: new. Until then it is a suggestion: kapi check reports it and doesn't fail.\n")

	again, err := app.PullProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	assert.Empty(t, again.Waiting, "the next pull does not repeat it")
	elsewhere, err := other.PullProjectContext(ctx, recipeOf(second))
	require.NoError(t, err)
	assert.Positive(t, elsewhere.Merged)
	assert.Empty(t, elsewhere.Waiting, "a machine that never had the rule in force is told nothing")

	approval, err := workspace.GateApproval(key, time.Now(), added, "ann")
	require.NoError(t, err)
	judge(t, dir, approval)
	approved, err := app.PullProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	assert.Empty(t, approved.Waiting)

	head, err := ws.Head(ctx)
	require.NoError(t, err)
	_, err = app.DropContextOperation(ctx, ContextDropRequest{Actor: person, Project: recipeOf(first), ID: kept.Target})
	require.NoError(t, err)
	verdict, err = workspace.GateVerdict(key, time.Now(), writesSince(t, ws, key, head))
	require.NoError(t, err)
	_, err = app.PushProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	judge(t, dir, verdict)
	removal, err := app.PullProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	assert.Equal(t, []connector.WaitingChange{{Kind: connector.ConflictTerm, Name: "utilise", Change: connector.ChangeRemoved}}, removal.Waiting)
}

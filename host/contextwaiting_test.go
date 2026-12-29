package host

import (
	"context"
	"slices"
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
	t.Setenv("KAPI_ACTOR", "person")
	apply := NewEnvCommand(ctx, "apply")
	AddProjectFlag(apply)
	require.NoError(t, apply.Flags().Set("project", recipeOf(first)))
	_, err = applyJSON(t, app, apply, changeSetOf(t, map[string]any{"op": "term", "action": "upsert", "term": "quay", "status": "approved"}), ApplyOptions{})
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
		{Kind: connector.ConflictTerm, Name: "quay", Change: connector.ChangeAdded},
		{Kind: connector.ConflictTerm, Name: "Kapi", Change: connector.ChangeAdded},
	}, pulled.Waiting, "a rule with no word to avoid goes by the word to use")
	var text strings.Builder
	require.NoError(t, pulled.FormatText(&text))
	assert.Contains(t, text.String(), "3 changes to the project's rules wait for approval:\n"+
		"  utilise: new. Until then it is a suggestion, and kapi check doesn't fail on it.\n")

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

// TestPullLeavesOutARuleThatIsInForce: two members record the same rules, and
// the first one's are approved. The second one's pull does not name them,
// since they apply, and names the rule that only the second one recorded.
func TestPullLeavesOutARuleThatIsInForce(t *testing.T) {
	first, second := sharedVenueProject(t)
	ctx := t.Context()
	dir := t.TempDir()
	RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return judgingRemote{workspace.NewFileRemote(dir)}, nil
	})
	ann, _ := contextOpsApp(t)
	ben, _ := contextOpsApp(t)
	keep := func(app *App, root string, term string, avoid ...string) {
		t.Helper()
		rule, err := app.RecordContextObservation(ctx, ContextObserveRequest{Actor: person, Project: recipeOf(root), Term: term, InsteadOf: avoid})
		require.NoError(t, err)
		_, err = app.KeepContextOperation(ctx, ContextKeepRequest{Actor: person, Project: recipeOf(root), ID: rule.ID})
		require.NoError(t, err)
	}
	for app, root := range map[*App]string{ann: first, ben: second} {
		keep(app, root, "use", "utilise")
		keep(app, root, "kapi", "Kapi")
	}
	keep(ben, second, "ship", "vessel")
	ws, err := ben.Workspace(ctx)
	require.NoError(t, err)
	key := workspace.ProjectKey(projectIDFor("ctxsync-shared"))
	verdict, err := workspace.GateVerdict(key, time.Now(), writesSince(t, ws, key, 0))
	require.NoError(t, err)

	_, err = ann.PushProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	_, err = ben.PushProjectContext(ctx, recipeOf(second))
	require.NoError(t, err)
	judge(t, dir, verdict)
	pulled, err := ben.PullProjectContext(ctx, recipeOf(second))
	require.NoError(t, err)
	assert.Equal(t, []connector.WaitingChange{{Kind: connector.ConflictTerm, Name: "vessel", Change: connector.ChangeAdded}}, pulled.Waiting)
}

// TestPullLeavesOutARuleSomebodyDropped: one pull reads that rules wait and that
// another member has dropped some of them since. It lists only what still waits: a
// rule nobody answered, and a term that stays in review although its rule was
// dropped.
func TestPullLeavesOutARuleSomebodyDropped(t *testing.T) {
	first, second := sharedVenueProject(t)
	ctx := t.Context()
	dir := t.TempDir()
	RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return judgingRemote{workspace.NewFileRemote(dir)}, nil
	})
	owner, _ := contextOpsApp(t)
	member, _ := contextOpsApp(t)
	ws, err := member.Workspace(ctx)
	require.NoError(t, err)
	key := workspace.ProjectKey(projectIDFor("ctxsync-shared"))

	t.Setenv("KAPI_ACTOR", "person")
	apply := NewEnvCommand(ctx, "apply")
	AddProjectFlag(apply)
	require.NoError(t, apply.Flags().Set("project", recipeOf(second)))
	// wrote returns the operations that record adds to the member's log.
	wrote := func(record func()) []string {
		head, err := ws.Head(ctx)
		require.NoError(t, err)
		record()
		return writesSince(t, ws, key, head)
	}
	word := func(term, replacement string) []string {
		return wrote(func() {
			_, err := applyJSON(t, member, apply, changeSetOf(t, map[string]any{
				"op": "term", "action": "upsert", "term": term, "status": "forbidden", "replacement": replacement,
			}), ApplyOptions{})
			require.NoError(t, err)
		})
	}
	dropped, approved, waits := word("ascertain", "find out"), word("prior", "before"), word("commence", "start")
	// termOf splits what a word wrote into its rule and its term.
	termOf := func(ids []string) (rule, term []string) {
		ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
		require.NoError(t, err)
		for _, id := range ids {
			if slices.ContainsFunc(ops, func(op workspace.Op) bool { return op.ID == id }) {
				term = append(term, id)
			} else {
				rule = append(rule, id)
			}
		}
		require.NotEmpty(t, rule)
		require.NotEmpty(t, term)
		return rule, term
	}
	// The server asks no reviewer about the term of a word that the workspace has,
	// and one that says more than its rule stays in review without it.
	known, unasked := termOf(word("utilise", "use"))
	more, stays := termOf(word("facilitate", "help"))
	// The terms store holds no rule about case, and nobody reviews what a member
	// who may only suggest sends.
	cased := wrote(func() {
		rule, err := member.RecordContextObservation(ctx, ContextObserveRequest{Actor: person, Project: recipeOf(second), Term: "kapi", InsteadOf: []string{"Kapi"}})
		require.NoError(t, err)
		_, err = member.KeepContextOperation(ctx, ContextKeepRequest{Actor: person, Project: recipeOf(second), ID: rule.ID})
		require.NoError(t, err)
	})
	_, err = member.PushProjectContext(ctx, recipeOf(second))
	require.NoError(t, err)
	review := slices.Concat(dropped, approved, waits, known, more, stays)
	held, err := workspace.GateVerdictOn(key, time.Now(), workspace.Verdict{Demoted: slices.Concat(review, cased, unasked), Review: review, By: "ben"})
	require.NoError(t, err)
	judge(t, dir, held)

	_, err = owner.PullProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	shared, err := owner.Workspace(ctx)
	require.NoError(t, err)
	records, err := owner.contextLedger(ctx, shared).Records(ctx, contextop.Filter{Project: key})
	require.NoError(t, err)
	drops := 0
	for _, r := range records {
		if r.Kind.Bears() && slices.Contains(slices.Concat(dropped, known, more, cased), r.ID) {
			_, err = owner.DropContextOperation(ctx, ContextDropRequest{Actor: person, Project: recipeOf(first), ID: r.ID})
			require.NoError(t, err)
			drops++
		}
	}
	require.Equal(t, 4, drops)
	_, err = owner.PushProjectContext(ctx, recipeOf(first))
	require.NoError(t, err)
	settled, err := workspace.GateVerdictBy(key, time.Now(), slices.Concat(dropped, known, more), nil, "ann")
	require.NoError(t, err)
	judge(t, dir, settled)
	approval, err := workspace.GateApproval(key, time.Now(), approved, "ann")
	require.NoError(t, err)
	judge(t, dir, approval)

	pulled, err := member.PullProjectContext(ctx, recipeOf(second))
	require.NoError(t, err)
	assert.Equal(t, []connector.WaitingChange{
		{Kind: connector.ConflictTerm, Name: "commence", Change: connector.ChangeAdded},
		{Kind: connector.ConflictTerm, Name: "facilitate", Change: connector.ChangeAdded},
	}, pulled.Waiting)
}

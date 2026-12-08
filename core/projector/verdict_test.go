package projector_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// A verdict pulled after the store applied the write it names makes the
// projector fold again without that write, which then reads as a suggestion.
// The fold is not a new write: the log gains nothing but the verdict.
func TestAVerdictDemotesAnAppliedWrite(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()
	require.NoError(t, p.Terms().AddConcept(ctx, concept("c-berth", "berth", model.TermApproved)))
	require.NoError(t, p.Terms().AddConcept(ctx, concept("c-berth", "berth", model.TermForbidden)))
	writes, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	require.Len(t, writes, 2)
	edit := writes[1]

	verdict, err := workspace.GateVerdict(key, time.Now(), []string{edit.ID})
	require.NoError(t, err)
	_, err = ws.Record(ctx, verdict)
	require.NoError(t, err)
	before, err := ws.Select(ctx, workspace.OpQuery{Project: key})
	require.NoError(t, err)

	require.NoError(t, p.CatchUp(ctx))
	c, held, err := db.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, model.TermApproved, c.Terms[0].Status, "the store no longer applies the demoted write")

	concepts, err := projector.ConceptsAsOf(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	require.Len(t, concepts, 1)
	assert.Equal(t, model.TermApproved, concepts[0].Terms[0].Status)
	fold, err := projector.FoldTerms(ctx, ws, key, time.Time{}, nil)
	require.NoError(t, err)
	require.Len(t, fold.Suggestions, 1)
	assert.Equal(t, edit.ID, fold.Suggestions[0].ID, "the demoted write is a suggestion")

	after, err := ws.Select(ctx, workspace.OpQuery{Project: key})
	require.NoError(t, err)
	assert.Len(t, after, len(before), "folding again records nothing")
}

// governedRemote is a remote that judges what it holds, as a hosted venue is.
type governedRemote struct{ workspace.Remote }

func (r governedRemote) Describe() workspace.RemoteDescriptor {
	d := r.Remote.Describe()
	d.Governed = true
	return d
}

// A verdict comes only from a remote that judges what it holds. From any
// other remote, where anyone who can write could have put it, a pull leaves
// it behind and judges the write by the actor it records: a person's applies,
// and one that names nobody stands as a suggestion under a verdict of the
// workspace's own.
func TestAVerdictIsMergedOnlyFromAGovernedRemote(t *testing.T) {
	ctx := t.Context()
	at := time.Now()
	put, err := projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{
		PutConcepts: []terms.Concept{concept("c-berth", "berth", model.TermForbidden)},
	})
	require.NoError(t, err)
	put.ID = workspace.NewOpID(at, "")
	byPerson, err := projector.Attribute(put, testPerson)
	require.NoError(t, err)
	verdict, err := workspace.GateVerdict(key, at, []string{put.ID})
	require.NoError(t, err)
	verdict.ID = workspace.NewOpID(at, put.ID)
	verdicts, err := workspace.EncodeSegment([]workspace.Op{verdict})
	require.NoError(t, err)
	objects := func(t *testing.T, write workspace.Op) []workspace.Object {
		writes, err := workspace.EncodeSegment([]workspace.Op{write})
		require.NoError(t, err)
		return []workspace.Object{
			{Name: workspace.SegmentName("writer", write.ID), Data: writes},
			{Name: workspace.SegmentName("bowrain", verdict.ID), Data: verdicts},
		}
	}

	for _, tc := range []struct {
		name     string
		governed bool
		write    workspace.Op
		applies  bool
		// verdictOf is the operation the workspace's one verdict demotes,
		// empty when it holds none.
		verdictOf string
	}{
		{name: "governed", governed: true, write: put, verdictOf: put.ID},
		{name: "ungoverned, by a person", write: byPerson, applies: true},
		{name: "ungoverned, by nobody", write: put, verdictOf: put.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, ws, db := open(t)
			mem, err := workspace.NewMemoryRemote("shared", objects(t, tc.write)...)
			require.NoError(t, err)
			var remote workspace.Remote = mem
			if tc.governed {
				remote = governedRemote{mem}
			}
			_, err = ws.NewSync(remote, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled}).Pull(ctx)
			require.NoError(t, err)
			_, held, err := db.Terms().GetConcept(ctx, "c-berth")
			require.NoError(t, err)
			assert.Equal(t, tc.applies, held)
			got, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: workspace.OpGateVerdict})
			require.NoError(t, err)
			if tc.verdictOf == "" {
				assert.Empty(t, got, "the remote's verdict was left behind")
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, []string{tc.verdictOf}, workspace.VerdictDemotes(got[0]))
			if !tc.governed {
				assert.NotEqual(t, verdict.ID, got[0].ID, "the verdict is the workspace's own, not the remote's")
			}
		})
	}
}

// agentLog is a workspace's log on which every store write records an agent
// as its author, and no admission judges it: a machine whose stores, and so
// whose checkpoints, hold an agent's write as if it took effect.
type agentLog struct{ *workspace.Workspace }

func (l agentLog) Record(ctx context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	return l.RecordIf(ctx, nil, ops...)
}

func (l agentLog) RecordIf(ctx context.Context, expect []workspace.Expect, ops ...workspace.Op) ([]workspace.Op, error) {
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		attributed, err := projector.Attribute(op, contextop.Actor{Kind: contextop.ActorAgent, Name: "claude", Session: "s1"})
		if err != nil {
			return nil, err
		}
		out[i] = attributed
	}
	return l.Workspace.RecordIf(ctx, expect, out...)
}

// A checkpoint is the stores as the machine that wrote it folded them. A
// first pull from a remote that does not govern what it holds never installs
// one: it replays the log and judges it, so an agent's write the writer's
// stores hold as admitted stays a suggestion. From a governed remote the
// checkpoint is installed.
func TestAnUngovernedRemotesCheckpointIsNotInstalled(t *testing.T) {
	ctx := t.Context()
	_, fromWS, fromDB := open(t)
	from, err := projector.ForProject(agentLog{fromWS}, key, fromDB)
	require.NoError(t, err)
	require.NoError(t, from.Terms().AddConcept(ctx, concept("c-berth", "berth", model.TermForbidden)))
	_, held, err := fromDB.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	require.True(t, held, "the writer's stores hold the agent's write")

	remote := workspace.NewFileRemote(t.TempDir())
	opts := workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled, CheckpointEvery: 1}
	pushed, err := fromWS.NewSync(remote, key, from.Syncer(), opts).Push(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, pushed.Checkpoint)

	to, toWS, toDB := open(t)
	pulled, err := toWS.NewSync(remote, key, to.Syncer(), opts).Pull(ctx)
	require.NoError(t, err)
	assert.Empty(t, pulled.Checkpoint, "the checkpoint is not installed")
	_, held, err = toDB.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.False(t, held, "the agent's write is a suggestion on the machine that pulled it")

	trusting, trustingWS, trustingDB := open(t)
	pulled, err = trustingWS.NewSync(governedRemote{remote}, key, trusting.Syncer(), opts).Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, pushed.Checkpoint, pulled.Checkpoint, "a governed remote's checkpoint is installed")
	_, held, err = trustingDB.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held)
}

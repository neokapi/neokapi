package projector_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
type governedRemote struct{ *workspace.MemoryRemote }

func (r governedRemote) Describe() workspace.RemoteDescriptor {
	d := r.MemoryRemote.Describe()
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

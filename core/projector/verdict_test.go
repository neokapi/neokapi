package projector_test

import (
	"context"
	"slices"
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

// governedRemote is a remote that judges what it holds, as a hosted venue is,
// and lists the admitted markers it records (workspace.RemoteJudgedDir).
type governedRemote struct {
	*workspace.MemoryRemote
	judged map[string][]byte
}

func (r governedRemote) Describe() workspace.RemoteDescriptor {
	d := r.MemoryRemote.Describe()
	d.Governed = true
	return d
}

func (r governedRemote) List(ctx context.Context, dir string) ([]string, error) {
	if dir != workspace.RemoteJudgedDir {
		return r.MemoryRemote.List(ctx, dir)
	}
	names := make([]string, 0, len(r.judged))
	for name := range r.judged {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

func (r governedRemote) Get(ctx context.Context, name string) ([]byte, error) {
	if data, ok := r.judged[name]; ok {
		return data, nil
	}
	return r.MemoryRemote.Get(ctx, name)
}

// mark records an admitted marker naming ids, as the venue records one.
func (r governedRemote) mark(t *testing.T, ids ...string) {
	t.Helper()
	data, err := workspace.EncodeJudgement(ids)
	require.NoError(t, err)
	r.judged[workspace.JudgementName("bowrain", workspace.NewOpID(time.Now(), ""))] = data
}

// A verdict comes only from a remote that judges what it holds. From any
// other remote, where anyone who can write could have put it, a pull leaves
// it behind and the write it names applies.
func TestAVerdictIsMergedOnlyFromAGovernedRemote(t *testing.T) {
	ctx := t.Context()
	at := time.Now()
	put, err := projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{
		PutConcepts: []terms.Concept{concept("c-berth", "berth", model.TermForbidden)},
	})
	require.NoError(t, err)
	put.ID = workspace.NewOpID(at, "")
	verdict, err := workspace.GateVerdict(key, at, []string{put.ID})
	require.NoError(t, err)
	verdict.ID = workspace.NewOpID(at, put.ID)
	writes, err := workspace.EncodeSegment([]workspace.Op{put})
	require.NoError(t, err)
	verdicts, err := workspace.EncodeSegment([]workspace.Op{verdict})
	require.NoError(t, err)
	objects := []workspace.Object{
		{Name: workspace.SegmentName("writer", put.ID), Data: writes},
		{Name: workspace.SegmentName("bowrain", verdict.ID), Data: verdicts},
	}

	for _, tc := range []struct {
		name     string
		governed bool
	}{{"governed", true}, {"ungoverned", false}} {
		t.Run(tc.name, func(t *testing.T) {
			p, ws, db := open(t)
			mem, err := workspace.NewMemoryRemote("shared", objects...)
			require.NoError(t, err)
			var remote workspace.Remote = mem
			if tc.governed {
				remote = governedRemote{mem, map[string][]byte{}}
			}
			_, err = ws.NewSync(remote, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
			require.NoError(t, err)
			_, held, err := db.Terms().GetConcept(ctx, "c-berth")
			require.NoError(t, err)
			got, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: workspace.OpGateVerdict})
			require.NoError(t, err)
			if tc.governed {
				assert.False(t, held, "the demoted write applies nothing")
				ids := make([]string, 0, len(got))
				for _, v := range got {
					ids = append(ids, v.ID)
				}
				assert.Contains(t, ids, verdict.ID, "the remote's verdict is merged")
				return
			}
			assert.True(t, held, "the write applies, and the verdict was left behind")
			assert.Empty(t, got)
		})
	}
}

// termsWriteAt is a terms write of one concept with an id minted at at.
func termsWriteAt(t *testing.T, at time.Time, after string, c terms.Concept) workspace.Op {
	t.Helper()
	op, err := projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{c}})
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, after)
	return op
}

// segmentObject is a remote segment holding ops, under writer.
func segmentObject(t *testing.T, writer string, ops ...workspace.Op) workspace.Object {
	t.Helper()
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	return workspace.Object{Name: workspace.SegmentName(writer, ops[0].ID), Data: data}
}

// From a governing remote, a judged write takes effect only when the remote's
// admitted marker names it; one no marker names stands as a suggestion. The
// checkout applies the markers and judges nothing, and what it keeps as a
// suggestion never travels: a push to the remote carries no verdict. When the
// remote later reinstates the write and marks it, the next pull applies it.
func TestAJudgedWriteFromAGoverningRemoteTakesEffectOnlyWhenMarked(t *testing.T) {
	ctx := t.Context()
	at := time.Now().Add(-time.Minute)
	marked := termsWriteAt(t, at, "", concept("c-berth", "berth", model.TermApproved))
	unmarked := termsWriteAt(t, at, marked.ID, concept("c-quay", "quay", model.TermApproved))
	mem, err := workspace.NewMemoryRemote("venue", segmentObject(t, "writer", marked, unmarked))
	require.NoError(t, err)
	remote := governedRemote{mem, map[string][]byte{}}
	remote.mark(t, marked.ID)

	p, ws, db := open(t)
	sync := ws.NewSync(remote, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	_, held, err := db.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held, "the marked write applies")
	_, held, err = db.Terms().GetConcept(ctx, "c-quay")
	require.NoError(t, err)
	assert.False(t, held, "the unmarked write applies nothing")
	fold, err := projector.FoldTerms(ctx, ws, key, time.Time{}, nil)
	require.NoError(t, err)
	require.Len(t, fold.Suggestions, 1)
	assert.Equal(t, unmarked.ID, fold.Suggestions[0].ID, "the unmarked write is a suggestion")

	require.NoError(t, p.Terms().AddConcept(ctx, concept("c-pier", "pier", model.TermApproved)))
	_, err = sync.Push(ctx)
	require.NoError(t, err)
	names, err := mem.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	for _, name := range names {
		data, err := mem.Get(ctx, name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(data, key)
		require.NoError(t, err)
		for _, op := range ops {
			assert.NotEqual(t, workspace.OpGateVerdict, op.Kind, "%s carries the checkout's reading of the markers", name)
		}
	}

	reinstate, err := workspace.GateVerdictBy(key, time.Now(), nil, []string{unmarked.ID}, "ann")
	require.NoError(t, err)
	reinstate.ID = workspace.NewOpID(time.Now(), unmarked.ID)
	require.NoError(t, mem.Put(ctx, segmentObject(t, "bowrain", reinstate)))
	remote.mark(t, unmarked.ID)
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	_, held, err = db.Terms().GetConcept(ctx, "c-quay")
	require.NoError(t, err)
	assert.True(t, held, "the reinstated write applies")
}

// bareApplier is an Applier that does not say which kinds a governing remote
// judges.
type bareApplier struct{ workspace.Applier }

// A pull from a governing remote through an Applier that cannot say which
// kinds the remote judges is refused, so no judged write takes effect for
// want of knowing it is judged.
func TestAPullFromAGoverningRemoteNeedsTheJudgedKinds(t *testing.T) {
	ctx := t.Context()
	put := termsWriteAt(t, time.Now(), "", concept("c-berth", "berth", model.TermApproved))
	mem, err := workspace.NewMemoryRemote("venue", segmentObject(t, "writer", put))
	require.NoError(t, err)
	p, ws, db := open(t)
	_, err = ws.NewSync(governedRemote{mem, map[string][]byte{}}, key, bareApplier{p.Syncer()}, workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
	require.Error(t, err)
	_, held, err := db.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.False(t, held)
}

// olderVenue is a governing remote that serves no admitted markers.
type olderVenue struct{ governedRemote }

func (r olderVenue) List(ctx context.Context, dir string) ([]string, error) {
	if dir == workspace.RemoteJudgedDir {
		return nil, workspace.ErrNoJudgements
	}
	return r.governedRemote.List(ctx, dir)
}

// A venue older than the admitted markers serves verdicts and no markers. A
// pull from it applies the verdicts and keeps nothing as a suggestion for
// want of a marker, as a pull did before the venue served them.
func TestAPullFromAVenueWithoutMarkersAppliesItsVerdicts(t *testing.T) {
	ctx := t.Context()
	put := termsWriteAt(t, time.Now().Add(-time.Minute), "", concept("c-berth", "berth", model.TermApproved))
	mem, err := workspace.NewMemoryRemote("venue", segmentObject(t, "writer", put))
	require.NoError(t, err)
	p, ws, db := open(t)
	_, err = ws.NewSync(olderVenue{governedRemote{mem, map[string][]byte{}}}, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
	require.NoError(t, err)
	_, held, err := db.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held)
}

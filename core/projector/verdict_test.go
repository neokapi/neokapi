package projector_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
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
	workspace.Remote
	judged map[string][]byte
}

// governed returns r as a remote that governs what it holds and has marked
// nothing admitted yet.
func governed(r workspace.Remote) governedRemote {
	return governedRemote{r, map[string][]byte{}}
}

func (r governedRemote) Describe() workspace.RemoteDescriptor {
	d := r.Remote.Describe()
	d.Governed = true
	return d
}

func (r governedRemote) List(ctx context.Context, dir string) ([]string, error) {
	if dir != workspace.RemoteJudgedDir {
		return r.Remote.List(ctx, dir)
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
	return r.Remote.Get(ctx, name)
}

// markAll records an admitted marker naming every operation the remote's
// segments hold, as a venue that admitted all of them would.
func (r governedRemote) markAll(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	names, err := r.Remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	var ids []string
	for _, name := range names {
		data, err := r.Remote.Get(ctx, name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(data, key)
		require.NoError(t, err)
		for _, op := range ops {
			ids = append(ids, op.ID)
		}
	}
	if len(ids) > 0 {
		r.mark(t, ids...)
	}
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
// it behind and judges the write by the actor it records: a person's applies,
// and one that names nobody stands as a suggestion under a verdict of the
// workspace's own.
func TestAVerdictIsMergedOnlyFromAGovernedRemote(t *testing.T) {
	ctx := t.Context()
	at := time.Now()
	put, err := projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{concept("c-berth", "berth", model.TermForbidden)},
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
				remote = governed(mem)
			}
			_, err = ws.NewSync(remote, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled}).Pull(ctx)
			require.NoError(t, err)
			_, held, err := db.Terms().GetConcept(ctx, "c-berth")
			require.NoError(t, err)
			assert.Equal(t, tc.applies, held)
			got, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: workspace.OpGateVerdict})
			require.NoError(t, err)
			if tc.governed {
				ids := make([]string, 0, len(got))
				for _, v := range got {
					ids = append(ids, v.ID)
				}
				assert.Contains(t, ids, verdict.ID, "the remote's verdict is merged")
				return
			}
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
		attributed, err := projector.Attribute(op, optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"})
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
	venue := governed(remote)
	venue.markAll(t)
	pulled, err = trustingWS.NewSync(venue, key, trusting.Syncer(), opts).Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, pushed.Checkpoint, pulled.Checkpoint, "a governed remote's checkpoint is installed")
	_, held, err = trustingDB.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held)
}

// termsWriteAt is a terms write of one concept with an id minted at at.
func termsWriteAt(t *testing.T, at time.Time, after string, c termtypes.Concept) workspace.Op {
	t.Helper()
	op, err := projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{PutConcepts: []termtypes.Concept{c}})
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
	remote := governed(mem)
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
	_, err = ws.NewSync(governed(mem), key, bareApplier{p.Syncer()}, workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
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
	_, err = ws.NewSync(olderVenue{governed(mem)}, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
	require.NoError(t, err)
	_, held, err := db.Terms().GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held)
}

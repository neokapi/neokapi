package termslog_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// roles is a set of project permissions a test changes as it goes: a role
// granted or revoked after a write was accepted.
type roles struct {
	mu   sync.Mutex
	perm map[string]platauth.Permission
}

func (r *roles) set(user string, p platauth.Permission) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.perm[user] = p
}

func (r *roles) project(_ context.Context, _ string, by platstore.Pusher) (platauth.Permission, error) {
	user := by.UserID
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.perm[user], nil
}

// The seed never copies a version a log holds into another project. A
// concept limited to two projects whose row and folded version differ is a
// conflict: the rows stay as written, the other project's log gets nothing,
// and the workspace's writes go to the rows directly.
func TestSeed_ALogsVersionIsNeverSpreadAsTheServers(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	pier := concept("c-pier", "pier")
	termscope.Limit(&pier, "p-a", "p-b")
	require.NoError(t, direct(t, cs).AddConcept(ctx, pier))
	// p-a's log holds another version of it; p-b's log does not mention it.
	banned := concept("c-pier", "pier")
	banned.Terms[0].Status = model.TermForbidden
	pushOp(t, cs, "p-a", "ann")(projector.TermsWrite(keyA, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{banned}}))
	n := segments(t, cs)

	rec := tb.RecorderOf().(*termslog.Log)
	conflicts, err := rec.Conflicts(ctx, tb)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	assert.Contains(t, conflicts[0], "c-pier")
	projected, err := rec.Projected(ctx, tb)
	require.NoError(t, err)
	assert.False(t, projected)

	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-pier": {"approved", "p-a,p-b"}}, rows(t, tb), "the row stays as written")
	assert.Equal(t, n, segments(t, cs), "nothing is seeded")
	assert.NotContains(t, folded(t, cs, "p-b", keyB), "c-pier", "p-a's version reaches p-b's log under no name")
}

// The seed spreads a concept only as its row holds it: when the row and the
// folded version agree, the project that lacks it gets the row's content.
func TestSeed_TheRowsOwnVersionIsSpread(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	pier := concept("c-pier", "pier")
	termscope.Limit(&pier, "p-a", "p-b")
	require.NoError(t, direct(t, cs).AddConcept(ctx, pier))
	pushOp(t, cs, "p-a", "ann")(projector.TermsWrite(keyA, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{concept("c-pier", "pier")}}))

	rec := tb.RecorderOf().(*termslog.Log)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-pier": {"approved", "p-a,p-b"}}, rows(t, tb))
	assert.Equal(t, map[string]string{"c-pier": "pier"}, folded(t, cs, "p-b", keyB))
}

// A write is judged once, when the server accepts it. Revoking the author's
// role afterwards neither takes the write back nor deletes the row; granting
// a role to the author of a refused write does not make it stand.
func TestGate_AWriteIsJudgedOnceWhenAccepted(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	r := &roles{perm: map[string]platauth.Permission{"mo": platauth.PermAll, "tr": platauth.PermViewContent}}
	rec := &termslog.Log{WorkspaceID: "ws-harbour", Content: cs, Permissions: r.project, WorkspacePermissions: workspacePermissions}
	tb = tb.WithRecorder(rec)
	g := &termslog.Gate{Project: r.project, Workspace: workspacePermissions}
	accepted := func(projectID string, key workspace.ProjectKey, user string, c terms.Concept) {
		t.Helper()
		op, err := projector.TermsWrite(key, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{c}})
		require.NoError(t, err)
		op.ID = nextOpID()
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		accept(t, cs, g, projectID, platstore.Pusher{UserID: user},
			platstore.ContextObject{Name: workspace.SegmentName("kapi"+user, op.ID), Data: data}, op.ID)
	}

	accepted("p-a", keyA, "mo", concept("c-berth", "berth"))
	banned := concept("c-quay", "quay")
	banned.Terms[0].Status = model.TermForbidden
	accepted("p-a", keyA, "tr", banned)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	want := map[string][2]string{"c-berth": {"approved", "p-a"}}
	require.Equal(t, want, rows(t, tb))

	r.set("mo", platauth.PermViewContent)
	r.set("tr", platauth.PermAll)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, want, rows(t, tb), "a role changed after acceptance changes no row")
	f, err := rec.Fold(ctx, cs.DB())
	require.NoError(t, err)
	require.Len(t, f.Suggestions["p-a"], 1, "the refused write stays a suggestion")
	assert.Equal(t, "tr", f.SuggestedBy[f.Suggestions["p-a"][0].ID].UserID)
}

// A put of a concept other projects hold needs manage_terms where it lands,
// judged when the server accepts it: a member who manages terms in one of the
// projects alone writes a suggestion, and the verdict is recorded then.
func TestGate_ASharedConceptIsJudgedWhereItLandsOnAcceptance(t *testing.T) {
	cs, tb, rec := authorityFixture(t)
	ctx := t.Context()
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, nextOpID())(putIn(keyA, concept("c-pier", "pier")))
	store(t, cs, "p-b", "kapi", platstore.Pusher{UserID: "ann"}, nextOpID())(putIn(keyB, concept("c-pier", "pier")))
	banned := concept("c-pier", "pier")
	banned.Terms[0].Status = model.TermForbidden
	id := nextOpID()
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "pa"}, id)(putIn(keyA, banned))

	// The verdict naming pa's write is in the server's own segment of p-a.
	entries, err := termslog.ReadProjectLog(ctx, cs.LedgerReadsOn(cs.DB()), "p-a", keyA)
	require.NoError(t, err)
	var demoted []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && e.Writer == termslog.Writer {
			demoted = append(demoted, e.Op)
		}
	}
	assert.True(t, workspace.Demoted(demoted)[id], "the verdict was recorded when the write was accepted")
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-pier": {"approved", "p-a,p-b"}}, rows(t, tb))
}

// A governed operation no judgement names folds as a suggestion, fail
// closed, until the backfill judges it with the gate as it stands. The
// backfill records each judgement once: a second run records nothing. An
// operation the server wrote itself needs no judgement.
func TestGate_AnUnjudgedOperationIsASuggestionUntilTheBackfillJudgesIt(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	rec := tb.RecorderOf().(*termslog.Log)
	planted := func(user, id string, c terms.Concept) {
		t.Helper()
		op, err := putIn(keyA, c)
		require.NoError(t, err)
		op.ID = id
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		// Stored as a server stored operations before it judged them.
		require.NoError(t, cs.PutContextObjects(ctx, "p-a", platstore.Pusher{UserID: user},
			[]platstore.ContextObject{{Name: workspace.SegmentName("kapi"+user, id), Data: data}}))
	}
	planted("ann", nextOpID(), concept("c-berth", "berth"))
	banned := concept("c-quay", "quay")
	banned.Terms[0].Status = model.TermForbidden
	planted("vi", nextOpID(), banned)
	server, err := putIn(keyA, concept("c-server", "bollard"))
	require.NoError(t, err)
	server.ID = nextOpID()
	require.NoError(t, termslog.AppendServerSegment(ctx, cs.DB(), "p-a", []workspace.Op{server}))

	f, err := rec.Fold(ctx, cs.DB())
	require.NoError(t, err)
	held := map[string]bool{}
	for _, pc := range f.Concepts {
		held[pc.Concept.ID] = true
	}
	assert.Equal(t, map[string]bool{"c-server": true}, held, "only the server's own operation takes effect unjudged")
	assert.Len(t, f.Suggestions["p-a"], 2, "an unjudged operation is a suggestion")

	gate := func(string) *termslog.Gate { return fixtureGate }
	require.NoError(t, termslog.BackfillJudgements(ctx, cs.DB(), gate))
	judged, err := cs.ListContextObjects(ctx, "p-a", bstore.JudgedDir)
	require.NoError(t, err)
	require.NoError(t, termslog.BackfillJudgements(ctx, cs.DB(), gate))
	again, err := cs.ListContextObjects(ctx, "p-a", bstore.JudgedDir)
	require.NoError(t, err)
	assert.Equal(t, judged, again, "a second backfill records nothing")

	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-berth": {"approved", "p-a"}, "c-server": {"approved", "p-a"}}, rows(t, tb),
		"the manager's write is admitted, the viewer's stays a suggestion")
}

// On a store with no transaction to judge on, the judgement demotes an
// operation the request's own permissions deny, such as a push through a
// token narrower than its member's role, even where the role would admit it.
func TestJudgeBatch_ANarrowedRequestsOperationIsDemoted(t *testing.T) {
	cs, _ := fixture(t)
	ctx := managerCtx(t)
	allowed, err := putIn(keyA, concept("c-berth", "berth"))
	require.NoError(t, err)
	allowed.ID = nextOpID()
	narrowed, err := putIn(keyA, concept("c-quay", "quay"))
	require.NoError(t, err)
	narrowed.ID = nextOpID()

	// "ann" manages terms: her role admits both writes.
	objs, err := termslog.JudgeBatch(ctx, cs.LedgerReadsOn(cs.DB()), fixtureGate, "p-a", keyA,
		platstore.Pusher{UserID: "ann", TokenID: "tok-narrow"}, []workspace.Op{allowed, narrowed}, map[string]bool{narrowed.ID: true})
	require.NoError(t, err)
	var demoted []string
	var judgedBoth bool
	for _, o := range objs {
		if strings.HasPrefix(o.Name, workspace.RemoteLogDir) {
			ops, err := workspace.DecodeSegment(o.Data, keyA)
			require.NoError(t, err)
			for _, op := range ops {
				demoted = append(demoted, workspace.VerdictDemotes(op)...)
			}
			continue
		}
		judgedBoth = strings.Contains(string(o.Data), allowed.ID) && strings.Contains(string(o.Data), narrowed.ID)
	}
	assert.True(t, judgedBoth, "the judgement names both operations")
	assert.Equal(t, []string{narrowed.ID}, demoted, "the verdict demotes the operation the request may not make, and only it")
}

// A write whose change cannot be read when it is accepted cannot be judged
// where it lands: the gate refuses it.
func TestGate_AnUnreadableWriteIsRefused(t *testing.T) {
	cs, _ := fixture(t)
	ctx := managerCtx(t)
	blob := []byte("not a list of steps")
	address := workspace.BlobAddress(blob)
	op := workspace.Op{Project: keyA, Kind: projector.KindTerms, Payload: []byte(`{"blob":"` + address + `"}`), At: time.Now().UTC(), ID: nextOpID()}
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	require.NoError(t, cs.PutContextObjectsThen(ctx, "p-a", platstore.Pusher{UserID: "ann"}, []platstore.ContextObject{
		{Name: workspace.BlobObjectName(address), Data: blob},
		{Name: workspace.SegmentName("kapiann", op.ID), Data: data},
	}, func(ctx context.Context, q bstore.Runner) error {
		n, err := termslog.RecordVerdicts(ctx, q, fixtureGate, "p-a", []string{op.ID})
		assert.Equal(t, 1, n, "the verdict names the unreadable write")
		return err
	}))
	rd, err := termslog.ReadGated(ctx, cs.LedgerReadsOn(cs.DB()), fixtureGate, "p-a", keyA)
	require.NoError(t, err)
	for _, e := range rd.Admitted {
		assert.NotEqual(t, op.ID, e.Op.ID, "an operation the gate could not judge is never admitted")
	}
}

// Replace never deletes a row no log recorded: it refuses, and the row stays.
func TestReplace_RefusesToDeleteWhatNoLogRecorded(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	require.NoError(t, direct(t, cs).AddConcept(ctx, concept("c-only-row", "bollard")))
	require.NoError(t, direct(t, cs).AddConcept(ctx, concept("c-logged", "quay")))

	err := tb.Replace(ctx, sqlterms.Projection{Recorded: map[string]bool{"c-logged": true}})
	require.ErrorIs(t, err, sqlterms.ErrUnrecorded)
	assert.True(t, strings.Contains(err.Error(), "c-only-row"))
	assert.Len(t, rows(t, tb), 2, "a refused Replace changes nothing")

	require.NoError(t, tb.Replace(ctx, sqlterms.Projection{
		Concepts: []sqlterms.ProjectedConcept{{Concept: concept("c-only-row", "bollard"), Revision: "r1"}},
		Recorded: map[string]bool{"c-logged": true},
	}))
	assert.Equal(t, map[string][2]string{"c-only-row": {"approved", "workspace"}}, rows(t, tb), "a recorded row goes")
}

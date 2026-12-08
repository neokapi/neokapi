package termslog_test

import (
	"context"
	"errors"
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
	"github.com/neokapi/neokapi/core/contextop"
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

// direct is the workspace's terms store with no recorder: it writes rows the
// way the server wrote them before every write was recorded in a log.
func direct(t *testing.T, cs *bstore.PostgresStore) *sqlterms.PostgresStore {
	t.Helper()
	tb, err := sqlterms.NewPostgresStoreFromDB(cs.DB(), "harbour")
	require.NoError(t, err)
	return tb
}

// segments counts the segments of both projects' logs.
func segments(t *testing.T, cs *bstore.PostgresStore) int {
	t.Helper()
	n := 0
	for _, p := range []string{"p-a", "p-b"} {
		names, err := cs.ListContextObjects(t.Context(), p, workspace.RemoteLogDir)
		require.NoError(t, err)
		n += len(names)
	}
	return n
}

// The rows are what the admitted operations fold to and nothing more. A row
// written before every write was recorded, which no admitted operation
// accounts for, is dropped when the rows are brought to the logs, and nothing
// is recorded in a log on the server's account to keep it. A row a judged
// write accounts for stays. Bringing the rows to the logs again changes
// nothing.
func TestMaterialize_ARowNoAdmittedOperationAccountsForIsDropped(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	pier := concept("c-pier", "pier")
	termscope.Limit(&pier, "p-a", "p-b")
	require.NoError(t, direct(t, cs).AddConcept(ctx, pier))
	require.NoError(t, direct(t, cs).AddConcept(ctx, concept("c-bollard", "bollard")))
	require.NoError(t, tb.AddConcept(ctx, concept("c-quay", "quay")))
	n := segments(t, cs)

	rec := tb.RecorderOf().(*termslog.Log)
	projected, err := rec.Projected(ctx, tb)
	require.NoError(t, err)
	require.True(t, projected)
	for range 2 {
		require.NoError(t, rec.MaterializeStore(ctx, tb))
		assert.Equal(t, map[string][2]string{"c-quay": {"approved", "workspace"}}, rows(t, tb),
			"only the row an admitted write accounts for stays")
		assert.Equal(t, n, segments(t, cs), "nothing is recorded on the server's account")
	}
}

// A write is judged once, when the server accepts it. Revoking the author's
// role afterwards neither takes the write back nor deletes the row; granting
// a role to the author of a refused write does not make it stand.
func TestGate_AWriteIsJudgedOnceWhenAccepted(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	r := &roles{perm: map[string]platauth.Permission{"mo": platauth.PermAll, "tr": platauth.PermViewContent | platauth.PermTranslate}}
	rec := &termslog.Log{WorkspaceID: "ws-harbour", Content: cs, Permissions: r.project, WorkspacePermissions: workspacePermissions, Principals: principalsFor(r.project, workspacePermissions)}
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
// closed: admission is the only way an operation takes effect. The server's
// mark admits only the closed set of system writes, and no terms write is one.
func TestGate_AnUnjudgedOperationIsASuggestion(t *testing.T) {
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
	// A seed recorded on the server's account before the server stopped
	// seeding, under its mark. A store refuses that mark on a terms write
	// now, so it is stored the way the server stored it.
	server, err := putIn(keyA, concept("c-server", "bollard"))
	require.NoError(t, err)
	server.ID = nextOpID()
	data, err := workspace.EncodeSegment([]workspace.Op{server})
	require.NoError(t, err)
	name := workspace.SegmentName(termslog.Writer, server.ID)
	require.ErrorIs(t, cs.PutContextObjects(ctx, "p-a", platstore.ServerPusher(), []platstore.ContextObject{{Name: name, Data: data}}),
		platstore.ErrServerObject)
	_, err = cs.DB().ExecContext(ctx,
		`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by, pushed_server) VALUES ($1, $2, $3, '', '', TRUE)`,
		"p-a", name, data)
	require.NoError(t, err)

	f, err := rec.Fold(ctx, cs.DB())
	require.NoError(t, err)
	assert.Empty(t, f.Concepts, "no unjudged operation takes effect, the one under the server's mark included")
	assert.Len(t, f.Suggestions["p-a"], 2, "an unjudged member's operation is a suggestion; the server's mark suggests nothing")

	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Empty(t, rows(t, tb), "no unjudged operation reaches the rows, the manager's and the server's included")
}

// A write whose change cannot be read when it is accepted cannot be judged
// where it lands: admission refuses it, and nothing of it is stored.
func TestGate_AnUnreadableWriteIsRefused(t *testing.T) {
	cs, _ := fixture(t)
	ctx := managerCtx(t)
	blob := []byte("not a list of steps")
	address := workspace.BlobAddress(blob)
	op := workspace.Op{Project: keyA, Kind: projector.KindTerms, Payload: []byte(`{"blob":"` + address + `"}`), At: time.Now().UTC(), ID: nextOpID()}
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	err = admitPushed(t, cs, fixtureGate, "p-a", platstore.Pusher{UserID: "ann"},
		platstore.ContextObject{Name: workspace.BlobObjectName(address), Data: blob},
		platstore.ContextObject{Name: workspace.SegmentName("kapiann", op.ID), Data: data})
	refusal, ok := errors.AsType[*contextop.AdmitError](err)
	require.True(t, ok, "admission refuses the unreadable write: %v", err)
	assert.Equal(t, contextop.RefusedUnreadable, refusal.Reason)
	names, err := cs.ListContextObjects(ctx, "p-a", workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.NotContains(t, names, workspace.SegmentName("kapiann", op.ID), "a refused write stores nothing")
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

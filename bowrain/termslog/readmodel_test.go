package termslog_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// lastOpID is the last operation id the tests minted: each next one sorts
// after it, as the log's writer mints them.
var lastOpID string

func nextOpID() string {
	lastOpID = workspace.NewOpID(time.Now(), lastOpID)
	return lastOpID
}

// pushOp stores one operation in a project's log as a segment pushed by
// member, as a push from a checkout lands it, judged by the fixture's gate.
func pushOp(t *testing.T, cs *bstore.PostgresStore, projectID, member string) func(workspace.Op, error) {
	return func(op workspace.Op, err error) {
		t.Helper()
		require.NoError(t, err)
		op.ID = nextOpID()
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		accept(t, cs, fixtureGate, projectID, platstore.Pusher{UserID: member},
			platstore.ContextObject{Name: workspace.SegmentName("kapi"+member, op.ID), Data: data}, op.ID)
	}
}

// fixtureGate is the review gate of fixture's recorder.
var fixtureGate = &termslog.Gate{Project: rolePermissions, Workspace: workspacePermissions}

// accept stores one segment of a project's log as the server accepts a push:
// through admission, which records its judgement on the same transaction.
func accept(t *testing.T, cs *bstore.PostgresStore, g *termslog.Gate, projectID string, pushedBy platstore.Pusher, obj platstore.ContextObject, _ ...string) {
	t.Helper()
	require.NoError(t, admitPushed(t, cs, g, projectID, pushedBy, obj))
}

// rows reads the workspace's terms as the store holds them: each concept's
// first term's status and the projects it is limited to.
func rows(t *testing.T, tb *sqlterms.PostgresStore) map[string][2]string {
	t.Helper()
	all, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	out := map[string][2]string{}
	for _, c := range all {
		scope := "workspace"
		if ps := termscope.Projects(c); len(ps) > 0 {
			scope = strings.Join(ps, ",")
		}
		out[c.ID] = [2]string{string(c.Terms[0].Status), scope}
	}
	return out
}

// The rows are what the logs fold to. A concept a project's log holds applies
// in that project only, until a person widens it. A write by a member who may
// not manage terms stands as a suggestion and changes no row, until a person
// keeps it; a tool's write likewise. Folding the logs again into empty rows
// gives the same rows.
func TestReadModel_ScopeWideningAndTheReviewGate(t *testing.T) {
	cs, tb := fixture(t)
	ctx := t.Context()
	rec := tb.RecorderOf().(*termslog.Log)
	at := time.Now()
	put := func(c terms.Concept) (workspace.Op, error) {
		return projector.TermsWrite(keyA, at, projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{c}})
	}
	materialize := func() {
		t.Helper()
		require.NoError(t, rec.MaterializeStore(ctx, tb))
	}

	// A manager's push to project A: the concept applies in A alone.
	pushOp(t, cs, "p-a", "ann")(put(concept("c-berth", "berth")))
	materialize()
	assert.Equal(t, map[string][2]string{"c-berth": {"approved", "p-a"}}, rows(t, tb))

	// A translator's push banning the term stands as a suggestion.
	banned := concept("c-berth", "berth")
	banned.Terms[0].Status = model.TermForbidden
	pushOp(t, cs, "p-a", "tr")(put(banned))
	// So does a tool's, acting for the manager.
	tool := concept("c-quay", "quay")
	op, err := put(tool)
	require.NoError(t, err)
	op.ID = nextOpID()
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	accept(t, cs, fixtureGate, "p-a", platstore.Pusher{UserID: "ann", Tool: "agent"},
		platstore.ContextObject{Name: workspace.SegmentName("kapitool", op.ID), Data: data}, op.ID)
	materialize()
	assert.Equal(t, map[string][2]string{"c-berth": {"approved", "p-a"}}, rows(t, tb), "neither suggestion changed a row")
	folded, err := rec.Fold(ctx, cs.DB())
	require.NoError(t, err)
	require.Len(t, folded.Suggestions["p-a"], 2)

	// The manager widens the concept: it applies across the workspace.
	pushOp(t, cs, "p-a", "ann")(projector.WidenConcept(keyA, at, projector.Origin{}, "c-berth"))
	materialize()
	assert.Equal(t, map[string][2]string{"c-berth": {"approved", "workspace"}}, rows(t, tb))

	// The manager keeps the translator's suggestion: it takes effect.
	rd, err := rec.ProjectLog(ctx, cs.DB(), "p-a", keyA)
	require.NoError(t, err)
	reader := rd.Reader
	var viewers workspace.Op
	for _, sg := range folded.Suggestions["p-a"] {
		if folded.SuggestedBy[sg.ID].UserID == "tr" {
			viewers = sg
		}
	}
	require.NotEmpty(t, viewers.ID, "the translator's suggestion")
	pushOp(t, cs, "p-a", "ann")(projector.KeepSuggestion(ctx, reader, viewers, at))
	materialize()
	assert.Equal(t, map[string][2]string{"c-berth": {"forbidden", "workspace"}}, rows(t, tb))

	// A concept in two projects' logs applies in both.
	pushOp(t, cs, "p-a", "ann")(put(concept("c-pier", "pier")))
	pushOp(t, cs, "p-b", "ann")(func() (workspace.Op, error) {
		return projector.TermsWrite(keyB, at, projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{concept("c-pier", "pier")}})
	}())
	materialize()
	want := map[string][2]string{"c-berth": {"forbidden", "workspace"}, "c-pier": {"approved", "p-a,p-b"}}
	assert.Equal(t, want, rows(t, tb))

	// The rows hold nothing the logs do not: folding again into a store that
	// holds no row gives the same rows.
	empty, err := sqlterms.NewPostgresStoreFromDB(cs.DB(), "harbour-copy")
	require.NoError(t, err)
	copyRec := &termslog.Log{WorkspaceID: "ws-harbour", Content: cs, Permissions: rolePermissions, WorkspacePermissions: workspacePermissions, Principals: principalsFor(rolePermissions, workspacePermissions)}
	require.NoError(t, copyRec.MaterializeStore(ctx, empty.WithRecorder(copyRec)))
	assert.Equal(t, want, rows(t, empty.WithRecorder(copyRec)))
	assert.Equal(t, rows(t, tb), rows(t, empty))
}

// A viewer writes nothing: admission refuses the write and nothing is
// recorded.
func TestReadModel_AWriteByAViewerIsRefused(t *testing.T) {
	cs, tb := fixture(t)
	viewer := termslog.WithWriter(t.Context(), platstore.Pusher{UserID: "vi"})
	_, err := tb.CreateConcept(viewer, concept("c-berth", "berth"), "")
	refusal, ok := errors.AsType[*contextop.AdmitError](err)
	require.True(t, ok, "admission refuses the write: %v", err)
	assert.Equal(t, contextop.RefusedNoWrite, refusal.Reason)
	_, held, err := tb.GetConcept(t.Context(), "c-berth")
	require.NoError(t, err)
	assert.False(t, held)
	folded, err := tb.RecorderOf().(*termslog.Log).Fold(context.Background(), cs.DB())
	require.NoError(t, err)
	assert.Empty(t, folded.Suggestions, "a refused write records nothing")
}

// A route's write by a member who may write to the projects but not manage
// terms is recorded and stands as a suggestion: the store answers as if
// nothing was written.
func TestReadModel_AWriteByATranslatorIsASuggestion(t *testing.T) {
	cs, tb := fixture(t)
	translator := termslog.WithWriter(t.Context(), platstore.Pusher{UserID: "tr"})
	rev, err := tb.CreateConcept(translator, concept("c-berth", "berth"), "")
	require.NoError(t, err)
	assert.Empty(t, rev, "the write stands as a suggestion")
	_, held, err := tb.GetConcept(t.Context(), "c-berth")
	require.NoError(t, err)
	assert.False(t, held)

	folded, err := tb.RecorderOf().(*termslog.Log).Fold(context.Background(), cs.DB())
	require.NoError(t, err)
	// The concept was put for the whole workspace: its put and its widening
	// both stand as suggestions, in every project's log.
	for _, p := range []string{"p-a", "p-b"} {
		require.Len(t, folded.Suggestions[p], 2, p)
		assert.Equal(t, projector.KindTerms, folded.Suggestions[p][0].Kind)
		assert.Equal(t, projector.KindRules, folded.Suggestions[p][1].Kind)
	}
}

// A workspace with a project no push has bound keeps its rows as written: the
// terms that apply in that project have no log to live in, so the store writes
// its rows directly and records each write in the logs it can reach, and
// nothing folds the rows away.
func TestReadModel_AnUnboundProjectKeepsTheRowsAsWritten(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p-web", Name: "web", DefaultSourceLanguage: "en", WorkspaceID: "ws-harbour", Properties: map[string]string{},
	}))
	rec := tb.RecorderOf().(*termslog.Log)
	projected, err := rec.Projected(ctx, tb)
	require.NoError(t, err)
	assert.False(t, projected)

	limited := concept("c-web", "web")
	termscope.Limit(&limited, "p-web")
	require.NoError(t, tb.AddConcept(ctx, limited))
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	_, held, err := tb.GetConcept(ctx, "c-web")
	require.NoError(t, err)
	assert.True(t, held, "a concept of the unbound project stays")
	assert.Empty(t, folded(t, cs, "p-a", keyA), "and reaches no bound project's log")
}

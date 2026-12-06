package termslog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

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

// Rows written before the logs held them survive the first fold: a concept
// only the server held, one limited to a project, one put for the whole
// workspace whose log holds no widening, and a relation only the server held.
// Folding again records nothing more and changes no row.
func TestSeed_TheFirstFoldKeepsWhatTheRowsHeld(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	rows0 := direct(t, cs)

	require.NoError(t, rows0.AddConcept(ctx, concept("c-old", "bollard")))
	scoped := concept("c-scoped", "slipway")
	termscope.Limit(&scoped, "p-a")
	require.NoError(t, rows0.AddConcept(ctx, scoped))
	require.NoError(t, rows0.AddConcept(ctx, concept("c-wide", "berth")))
	require.NoError(t, rows0.AddRelation(ctx, terms.ConceptRelation{ID: "r-1", SourceID: "c-old", TargetID: "c-wide", RelationType: graph.LabelRelated}))
	// A checkout's log holds the workspace-wide concept, put in its project
	// alone, as the recorder before widenings were recorded left it.
	pushOp(t, cs, "p-a", "ann")(projector.TermsWrite(keyA, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{concept("c-wide", "berth")}}))

	before := rows(t, tb)
	require.Len(t, before, 3)

	rec := tb.RecorderOf().(*termslog.Log)
	conflicts, err := rec.Conflicts(ctx, tb)
	require.NoError(t, err)
	assert.Empty(t, conflicts)
	require.NoError(t, rec.MaterializeStore(ctx, tb))

	want := map[string][2]string{
		"c-old":    {"approved", "workspace"},
		"c-scoped": {"approved", "p-a"},
		"c-wide":   {"approved", "workspace"},
	}
	assert.Equal(t, want, rows(t, tb), "every concept survives, at the scope it had")
	rels, err := tb.ListRelations(ctx, nil)
	require.NoError(t, err)
	require.Len(t, rels, 1)
	assert.Equal(t, "r-1", rels[0].ID)

	// The logs now hold them: the projects' own folds agree.
	assert.Equal(t, map[string]string{"c-old": "bollard", "c-scoped": "slipway", "c-wide": "berth"}, folded(t, cs, "p-a", keyA))
	assert.Equal(t, map[string]string{"c-old": "bollard", "c-wide": "berth"}, folded(t, cs, "p-b", keyB),
		"p-b's log holds c-wide, so the relation r-1 stands there too")

	// A second fold records nothing and changes nothing.
	n := segments(t, cs)
	revision, err := tb.Revision(ctx)
	require.NoError(t, err)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, n, segments(t, cs), "nothing more is recorded")
	again, err := tb.Revision(ctx)
	require.NoError(t, err)
	assert.Equal(t, revision, again, "no row changed")
	assert.Equal(t, want, rows(t, tb))

	// The workspace is a read model now: a delete takes effect, and is not
	// seeded back.
	_, rev, ok, err := tb.GetConceptAt(ctx, "c-old")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, tb.DeleteConceptAt(ctx, "c-old", rev))
	_, ok, err = tb.GetConcept(ctx, "c-old")
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Len(t, rows(t, tb), 2)
}

// A concept a checkout created under its own id, which the server stored
// again under a new id, is one concept after the fold, under the server's id.
func TestSeed_ACheckoutsCopyCollapsesOntoTheServersConcept(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	require.NoError(t, direct(t, cs).AddConcept(ctx, concept("c-server", "harbour master")))
	pushOp(t, cs, "p-a", "ann")(projector.TermsWrite(keyA, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{concept("c-local", "Harbour master")}}))

	rec := tb.RecorderOf().(*termslog.Log)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-server": {"approved", "workspace"}}, rows(t, tb))
	assert.Equal(t, map[string]string{"c-server": "harbour master"}, folded(t, cs, "p-a", keyA))

	n := segments(t, cs)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, n, segments(t, cs), "a second fold records nothing")
	assert.Len(t, rows(t, tb), 1)
}

// When which copy is which cannot be told, nothing is folded: the rows stay
// as written and the workspace's writes keep going to them.
func TestSeed_AnAmbiguousCopyKeepsTheRowsAsWritten(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	rows0 := direct(t, cs)
	require.NoError(t, rows0.AddConcept(ctx, concept("c-s1", "pier")))
	require.NoError(t, rows0.AddConcept(ctx, concept("c-s2", "pier")))
	pushOp(t, cs, "p-a", "ann")(projector.TermsWrite(keyA, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []terms.Concept{concept("c-local", "pier")}}))
	n := segments(t, cs)

	rec := tb.RecorderOf().(*termslog.Log)
	conflicts, err := rec.Conflicts(ctx, tb)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	projected, err := rec.Projected(ctx, tb)
	require.NoError(t, err)
	assert.False(t, projected)

	require.NoError(t, rec.MaterializeStore(ctx, tb))
	want := map[string][2]string{"c-s1": {"approved", "workspace"}, "c-s2": {"approved", "workspace"}}
	assert.Equal(t, want, rows(t, tb), "the rows stay as written")
	assert.Equal(t, n, segments(t, cs), "nothing is seeded")

	// A write lands in the rows directly.
	require.NoError(t, tb.AddConcept(ctx, concept("c-new", "quay")))
	_, ok, err := tb.GetConcept(ctx, "c-new")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Len(t, rows(t, tb), 3)
}

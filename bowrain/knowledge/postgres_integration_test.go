//go:build integration

package knowledge

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	pgterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testWS = "ws-1"

func newTestStore(t *testing.T) *PostgresKnowledgeStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	store, err := NewPostgresKnowledgeStore(db)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// derefOps copies a slice of stored op pointers into values for the pure
// classification helpers.
func derefOps(ops []*ChangeSetOp) []ChangeSetOp {
	out := make([]ChangeSetOp, len(ops))
	for i, op := range ops {
		out[i] = *op
	}
	return out
}

// derefReviews copies a slice of stored review pointers into values for CanMerge.
func derefReviews(reviews []*ChangeSetReview) []ChangeSetReview {
	out := make([]ChangeSetReview, len(reviews))
	for i, r := range reviews {
		out[i] = *r
	}
	return out
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// TestGovernedChangeSetLifecycle walks the full governed flow: create → append a
// governed op → submit → approve by a second reviewer → merge.
func TestGovernedChangeSetLifecycle(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "ban legacy term", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))
	require.NotEmpty(t, cs.ID)
	assert.Equal(t, ChangeSetDraft, cs.Status)

	// A term.status approved → preferred is governed.
	op := &ChangeSetOp{
		WorkspaceID: testWS,
		ChangesetID: cs.ID,
		Op:          OpTermStatus,
		Payload: mustJSON(t, TermStatusPayload{
			ConceptID: "c1", Locale: "en-US", Text: "sign in",
			From: model.TermApproved, To: model.TermPreferred,
		}),
		CreatedBy: "alice",
	}
	require.NoError(t, store.AppendOp(ctx, op))
	assert.Equal(t, int64(1), op.Seq)

	ops, err := store.ListOps(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, ops, 1)
	governed, err := ChangeSetIsGoverned(derefOps(ops))
	require.NoError(t, err)
	assert.True(t, governed)

	// draft → in_review stamps SubmittedAt.
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetInReview))
	got, err := store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Equal(t, ChangeSetInReview, got.Status)
	require.NotNil(t, got.SubmittedAt)

	// Self-approval never satisfies separation of duties.
	require.NoError(t, store.AddReview(ctx, &ChangeSetReview{
		WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: "alice", Verdict: VerdictApprove,
	}))
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetApproved))
	got, err = store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	reviews, err := store.ListReviews(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Error(t, CanMerge(*got, nil, true, derefReviews(reviews)), "self-approval must not satisfy SoD")

	// A second reviewer's approval clears the gate.
	require.NoError(t, store.AddReview(ctx, &ChangeSetReview{
		WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: "bob", Verdict: VerdictApprove,
	}))
	reviews, err = store.ListReviews(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, reviews, 2)
	require.NoError(t, CanMerge(*got, nil, true, derefReviews(reviews)))

	mergedAt := time.Now().UTC()
	require.NoError(t, store.SetMergeResult(ctx, testWS, cs.ID, "bob", mergedAt))
	got, err = store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Equal(t, ChangeSetMerged, got.Status)
	assert.Equal(t, "bob", got.MergedBy)
	require.NotNil(t, got.MergedAt)
	require.NotNil(t, got.SubmittedAt)
}

// TestReviewUpsertAndReopen covers reject (verdict upsert) and the in_review →
// draft reopen edge.
func TestReviewUpsertAndReopen(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "rename concept", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetInReview))

	// A reviewer rejects, then changes their mind. AddReview upserts by reviewer.
	require.NoError(t, store.AddReview(ctx, &ChangeSetReview{
		WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: "bob", Verdict: VerdictReject, Comment: "needs work",
	}))
	require.NoError(t, store.AddReview(ctx, &ChangeSetReview{
		WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: "bob", Verdict: VerdictApprove, Comment: "ok now",
	}))
	reviews, err := store.ListReviews(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	assert.Equal(t, VerdictApprove, reviews[0].Verdict)
	assert.Equal(t, "ok now", reviews[0].Comment)

	// Reject reopens the change-set for more work.
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetDraft))
	got, err := store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Equal(t, ChangeSetDraft, got.Status)
}

// TestStatusTransitionGuards verifies the store rejects illegal status edges.
func TestStatusTransitionGuards(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "guards", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))

	// SetChangeSetStatus refuses to finalize a merge. Merging flows through
	// SetMergeResult, which stamps merged_by/merged_at.
	require.Error(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetMerged))
	// An illegal edge (draft → approved) is rejected.
	require.Error(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetApproved))

	// From a terminal state, SetMergeResult refuses the exit (no merge-after-end).
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, ChangeSetAbandoned))
	assert.Error(t, store.SetMergeResult(ctx, testWS, cs.ID, "bob", time.Now()))
}

// TestOrdinaryDraftMerge exercises the ordinary fast-path: an ungoverned
// change-set clears CanMerge from draft and the store merges it straight from
// draft via SetMergeResult, with no review step. A second merge is rejected
// because merged is terminal (no double-merge).
func TestOrdinaryDraftMerge(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "fast path", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))
	require.Equal(t, ChangeSetDraft, cs.Status)

	// The merging service gates first, then merges. An ops-less (ungoverned)
	// draft passes the gate.
	require.NoError(t, CanMerge(*cs, nil, false, nil))

	mergedAt := time.Now().UTC()
	require.NoError(t, store.SetMergeResult(ctx, testWS, cs.ID, "alice", mergedAt))

	got, err := store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Equal(t, ChangeSetMerged, got.Status)
	assert.Equal(t, "alice", got.MergedBy)
	require.NotNil(t, got.MergedAt)

	// merged is terminal: a second merge is rejected.
	assert.Error(t, store.SetMergeResult(ctx, testWS, cs.ID, "alice", time.Now()))
}

// TestOrdinaryChangeSetOps confirms an all-ordinary change-set is classified as
// ungoverned and lists ops in seq order.
func TestOrdinaryChangeSetOps(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "add terms", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))

	for i, text := range []string{"alpha", "beta", "gamma"} {
		op := &ChangeSetOp{
			WorkspaceID: testWS,
			ChangesetID: cs.ID,
			Op:          OpTermAdd,
			Payload: mustJSON(t, TermAddPayload{
				ConceptID: "c1",
				Term:      termtypes.Term{Text: text, Locale: "en-US", Status: model.TermApproved},
			}),
			CreatedBy: "alice",
		}
		require.NoError(t, store.AppendOp(ctx, op))
		assert.Equal(t, int64(i+1), op.Seq)
	}

	ops, err := store.ListOps(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, ops, 3)
	governed, err := ChangeSetIsGoverned(derefOps(ops))
	require.NoError(t, err)
	assert.False(t, governed)
	require.NoError(t, CanMerge(*cs, nil, false, nil))

	// RemoveOp drops a single op; remaining seqs are untouched.
	require.NoError(t, store.RemoveOp(ctx, testWS, cs.ID, 2))
	ops, err = store.ListOps(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, ops, 2)
	assert.Equal(t, int64(1), ops[0].Seq)
	assert.Equal(t, int64(3), ops[1].Seq)

	// Once it is sent for review, neither adds or removes one.
	for _, status := range []ChangeSetStatus{ChangeSetInReview, ChangeSetApproved} {
		require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, status))
		_, refused := refusal.Of(store.AppendOp(ctx, &ChangeSetOp{WorkspaceID: testWS, ChangesetID: cs.ID, Op: OpTermAdd, Payload: ops[0].Payload}))
		assert.True(t, refused, status)
		_, refused = refusal.Of(store.RemoveOp(ctx, testWS, cs.ID, 1))
		assert.True(t, refused, status)
	}
	still, err := store.ListOps(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Len(t, still, 2)
}

// The approval a change-set rests on is the latest one.
func TestStandingApproval(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	cs := &ChangeSet{WorkspaceID: testWS, Name: "terms", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))
	standing := func() string {
		t.Helper()
		reviews, err := store.ListReviews(ctx, testWS, cs.ID)
		require.NoError(t, err)
		if approval := StandingApproval(reviews); approval != nil {
			return approval.Reviewer
		}
		return ""
	}
	verdict := func(reviewer string, v ReviewVerdict) {
		t.Helper()
		require.NoError(t, store.AddReview(ctx, &ChangeSetReview{WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: reviewer, Verdict: v}))
	}
	assert.Empty(t, standing())
	verdict("bob", VerdictReject)
	assert.Empty(t, standing())
	verdict("bob", VerdictApprove)
	verdict("carol", VerdictApprove)
	assert.Equal(t, "carol", standing())
	verdict("carol", VerdictReject)
	assert.Equal(t, "bob", standing())
	verdict("carol", VerdictApprove)
	verdict("bob", VerdictApprove)
	assert.Equal(t, "bob", standing(), "who approved last, however often they reviewed")
}

// TestRevisionsMonotonic checks auto-assigned and caller-supplied revisions.
func TestRevisionsMonotonic(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	latest, err := store.LatestRev(ctx, testWS, "c1")
	require.NoError(t, err)
	assert.Equal(t, int64(0), latest)

	r1 := &ConceptRevision{WorkspaceID: testWS, ConceptID: "c1", Actor: "alice", Snapshot: json.RawMessage(`{"id":"c1"}`)}
	require.NoError(t, store.AddRevision(ctx, r1))
	assert.Equal(t, int64(1), r1.Rev)

	r2 := &ConceptRevision{WorkspaceID: testWS, ConceptID: "c1", Actor: "bob"}
	require.NoError(t, store.AddRevision(ctx, r2))
	assert.Equal(t, int64(2), r2.Rev)

	// Caller-supplied rev (the documented LatestRev+1 path) is honored.
	r3 := &ConceptRevision{WorkspaceID: testWS, ConceptID: "c1", Rev: 3, Actor: "carol", ChangesetID: "cs-1"}
	require.NoError(t, store.AddRevision(ctx, r3))

	latest, err = store.LatestRev(ctx, testWS, "c1")
	require.NoError(t, err)
	assert.Equal(t, int64(3), latest)

	revs, err := store.ListRevisions(ctx, testWS, "c1")
	require.NoError(t, err)
	require.Len(t, revs, 3)
	assert.Equal(t, int64(1), revs[0].Rev)
	assert.Equal(t, int64(3), revs[2].Rev)
	assert.JSONEq(t, `{"id":"c1"}`, string(revs[0].Snapshot))

	require.NoError(t, store.AddRevision(ctx, &ConceptRevision{WorkspaceID: testWS, ConceptID: "c2", Actor: "dave"}))
	require.NoError(t, store.AddRevision(ctx, &ConceptRevision{WorkspaceID: "ws-other", ConceptID: "c9", Actor: "erin"}))
	byConcept, err := store.LatestRevisions(ctx, testWS)
	require.NoError(t, err)
	require.Len(t, byConcept, 2, "one latest revision per concept of the workspace")
	assert.Equal(t, int64(3), byConcept["c1"].Rev)
	assert.Equal(t, "carol", byConcept["c1"].Actor)
	assert.Equal(t, int64(1), byConcept["c2"].Rev)

	listed, err := store.RevisionsOf(ctx, testWS, []string{"c1", "c9", "none"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]*ConceptRevision{"c1": revs}, listed, "a concept's revisions as ListRevisions has them")
}

// TestMarketsLocalesRoundtrip covers market CRUD and the JSONB locales array.
func TestMarketsLocalesRoundtrip(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	m := &Market{WorkspaceID: testWS, Name: "dach", Locales: []model.LocaleID{"de-DE", "de-AT", "de-CH"}}
	require.NoError(t, store.CreateMarket(ctx, m))
	require.NotEmpty(t, m.ID)

	got, err := store.GetMarket(ctx, testWS, m.ID)
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"de-DE", "de-AT", "de-CH"}, got.Locales)

	m.Name = "dach-region"
	m.Locales = []model.LocaleID{"de-DE"}
	base := m.Revision
	require.NoError(t, store.UpdateMarket(ctx, m, base))
	got, err = store.GetMarket(ctx, testWS, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "dach-region", got.Name)
	require.Len(t, got.Locales, 1)
	assert.NotEqual(t, base, got.Revision)

	// An update based on the revision before that one is refused.
	m.Name = "stale"
	require.ErrorIs(t, store.UpdateMarket(ctx, m, base), storage.ErrStale)
	got, err = store.GetMarket(ctx, testWS, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "dach-region", got.Name)

	list, err := store.ListMarkets(ctx, testWS)
	require.NoError(t, err)
	require.Len(t, list, 1)

	require.ErrorIs(t, store.DeleteMarketAt(ctx, testWS, m.ID, base), storage.ErrStale, "a delete on an older revision is refused")
	got, err = store.GetMarket(ctx, testWS, m.ID)
	require.NoError(t, err)
	require.NoError(t, store.DeleteMarketAt(ctx, testWS, m.ID, got.Revision))
	_, err = store.GetMarket(ctx, testWS, m.ID)
	assert.Error(t, err)
}

// TestObservations covers observation insert/list/delete.
func TestObservations(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	o := &Observation{
		WorkspaceID: testWS, ConceptID: "c1", Kind: ObservationCompetitor,
		Quote: "Sign on", Source: "acme.com", URL: "https://acme.com", CreatedBy: "alice",
	}
	require.NoError(t, store.AddObservation(ctx, o))
	require.NotEmpty(t, o.ID)

	list, err := store.ListObservationsByConcept(ctx, testWS, "c1")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, ObservationCompetitor, list[0].Kind)
	assert.Equal(t, "acme.com", list[0].Source)

	require.ErrorIs(t, store.DeleteObservation(ctx, testWS, "c2", o.ID), sql.ErrNoRows, "an observation of another concept")
	require.NoError(t, store.DeleteObservation(ctx, testWS, "c1", o.ID))
	list, err = store.ListObservationsByConcept(ctx, testWS, "c1")
	require.NoError(t, err)
	assert.Empty(t, list)
}

// TestThreadedComments covers concept and change-set comment threads plus resolve.
func TestThreadedComments(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	parent := &Comment{WorkspaceID: testWS, ConceptID: "c1", Body: "top-level", Author: "alice"}
	require.NoError(t, store.AddComment(ctx, parent))
	reply := &Comment{WorkspaceID: testWS, ConceptID: "c1", ParentID: parent.ID, Body: "a reply", Author: "bob"}
	require.NoError(t, store.AddComment(ctx, reply))
	onCS := &Comment{WorkspaceID: testWS, ConceptID: "c1", ChangesetID: "cs-1", Body: "review note", Author: "alice"}
	require.NoError(t, store.AddComment(ctx, onCS))

	byConcept, err := store.ListCommentsByConcept(ctx, testWS, "c1")
	require.NoError(t, err)
	require.Len(t, byConcept, 3)
	assert.Equal(t, parent.ID, byConcept[0].ID)
	assert.Equal(t, parent.ID, byConcept[1].ParentID)

	byCS, err := store.ListCommentsByChangeset(ctx, testWS, "cs-1")
	require.NoError(t, err)
	require.Len(t, byCS, 1)
	assert.Equal(t, onCS.ID, byCS[0].ID)

	require.ErrorIs(t, store.ResolveComment(ctx, testWS, "c2", parent.ID, true), sql.ErrNoRows, "a comment of another concept")
	require.NoError(t, store.ResolveComment(ctx, testWS, "c1", parent.ID, true))
	byConcept, err = store.ListCommentsByConcept(ctx, testWS, "c1")
	require.NoError(t, err)
	for _, c := range byConcept {
		if c.ID == parent.ID {
			assert.True(t, c.Resolved)
		}
	}

	require.ErrorIs(t, store.DeleteComment(ctx, testWS, "c2", reply.ID), sql.ErrNoRows, "a comment of another concept")
	require.NoError(t, store.DeleteComment(ctx, testWS, "c1", reply.ID))
	byConcept, err = store.ListCommentsByConcept(ctx, testWS, "c1")
	require.NoError(t, err)
	assert.Len(t, byConcept, 2)
}

// TestPilots covers pilot binding idempotency, listing, and stream lookup.
func TestPilots(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "pilot me", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))

	p := &Pilot{WorkspaceID: testWS, ChangesetID: cs.ID, ProjectID: "p1", Stream: "main", CreatedBy: "alice"}
	require.NoError(t, store.AddPilot(ctx, p))
	require.NoError(t, store.AddPilot(ctx, p)) // idempotent re-bind

	list, err := store.ListPilots(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)

	byStream, err := store.ListPilotsForStream(ctx, testWS, "p1", "main")
	require.NoError(t, err)
	require.Len(t, byStream, 1)
	assert.Equal(t, cs.ID, byStream[0].ChangesetID)

	require.NoError(t, store.RemovePilot(ctx, testWS, cs.ID, "p1", "main"))
	list, err = store.ListPilots(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Empty(t, list)
}

// TestListChangeSetsStatusFilter checks the status filter and newest-first order.
func TestListChangeSetsStatusFilter(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	for _, name := range []string{"one", "two", "three"} {
		require.NoError(t, store.CreateChangeSet(ctx, &ChangeSet{WorkspaceID: testWS, Name: name, CreatedBy: "alice"}))
	}
	// Move one into review.
	all, err := store.ListChangeSets(ctx, testWS, "")
	require.NoError(t, err)
	require.Len(t, all, 3)
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, all[0].ID, ChangeSetInReview))

	drafts, err := store.ListChangeSets(ctx, testWS, ChangeSetDraft)
	require.NoError(t, err)
	assert.Len(t, drafts, 2)

	inReview, err := store.ListChangeSets(ctx, testWS, ChangeSetInReview)
	require.NoError(t, err)
	require.Len(t, inReview, 1)
	assert.Equal(t, ChangeSetInReview, inReview[0].Status)
}

func TestPostgresPilotProjectsSharingAStream(t *testing.T) {
	kg := newTestStore(t)
	tb, err := pgterms.NewPostgresStoreFromDB(kg.db, storekeytest.Key(t, "workspace-slug"))
	require.NoError(t, err)
	testPilotProjectsSharingAStream(t, tb, kg)
}

func TestPostgresPilotRollbackAndRetry(t *testing.T) {
	ctx := t.Context()
	kg := newTestStore(t)
	tb, err := pgterms.NewPostgresStoreFromDB(kg.db, storekeytest.Key(t, "workspace-slug"))
	require.NoError(t, err)
	cs := ChangeSet{ID: "cs", WorkspaceID: testWS, Name: "Pilot", CreatedBy: "alice"}
	require.NoError(t, kg.CreateChangeSet(ctx, &cs))
	appendOp(t, kg, testWS, cs.ID, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("new", term("name", "en-US", model.TermPreferred))})
	engine := NewEngine(nil, tb, kg)
	_, err = kg.db.ExecContext(ctx, "ALTER TABLE kg_pilots ADD CONSTRAINT reject_test_project CHECK (project_id <> 'blocked')")
	require.NoError(t, err)
	_, err = engine.StartPilot(ctx, testWS, kg, cs, "blocked", "main")
	require.Error(t, err)
	page, total, err := tb.SearchForStream(ctx, "", "", "", "main", nil, 0, 20)
	require.NoError(t, err)
	assert.Empty(t, page)
	assert.Zero(t, total)
	_, err = kg.db.ExecContext(ctx, "ALTER TABLE kg_pilots DROP CONSTRAINT reject_test_project")
	require.NoError(t, err)
	first, err := engine.StartPilot(ctx, testWS, kg, cs, "blocked", "main")
	require.NoError(t, err)
	retry, err := engine.StartPilot(ctx, testWS, kg, cs, "blocked", "main")
	require.NoError(t, err)
	assert.Equal(t, first, retry)
	page, total, err = tb.SearchForStream(ctx, "", "", "", "main", nil, 0, 20)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, 1, total)
	assert.Equal(t, first.shadowID("c", "new"), page[0].ID)

	abort := errors.New("abort enclosing change")
	err = kg.db.Transition(ctx, func(tx storage.Runner) error {
		bound := kg.Bind(tx)
		inner := NewEngine(nil, tb.Bind(tx), bound)
		stopped, _, err := inner.StopAllPilots(ctx, testWS, bound, cs)
		if err != nil {
			return err
		}
		assert.Equal(t, 1, stopped)
		return abort
	})
	require.ErrorIs(t, err, abort)
	pilots, err := kg.ListPilots(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, pilots, 1)
	_, found, err := tb.GetConcept(ctx, first.shadowID("c", "new"))
	require.NoError(t, err)
	assert.True(t, found)

	_, err = kg.db.ExecContext(ctx, `CREATE TABLE held_concepts (
		workspace_id TEXT, id TEXT,
		FOREIGN KEY (workspace_id, id) REFERENCES tb_concepts (workspace_id, id)
	)`)
	require.NoError(t, err)
	_, err = kg.db.ExecContext(ctx, "INSERT INTO held_concepts VALUES ($1, $2)", "workspace-slug", first.shadowID("c", "new"))
	require.NoError(t, err)
	events, err := engine.AbandonChangeSet(ctx, testWS, kg, cs)
	require.Error(t, err)
	assert.Empty(t, events)
	after, err := kg.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Equal(t, ChangeSetDraft, after.Status)
	pilots, err = kg.ListPilots(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.Len(t, pilots, 1)
}

func TestPostgresStartPilotWaitsForChangeSetRetirement(t *testing.T) {
	for _, status := range []ChangeSetStatus{ChangeSetMerged, ChangeSetAbandoned, ChangeSetSuperseded} {
		t.Run(string(status), func(t *testing.T) {
			ctx := t.Context()
			kg := newTestStore(t)
			tb, err := pgterms.NewPostgresStoreFromDB(kg.db, storekeytest.Key(t, "workspace-slug"))
			require.NoError(t, err)
			engine := NewEngine(nil, tb, kg)
			cs := ChangeSet{ID: "draft", WorkspaceID: testWS, Name: "Pilot", CreatedBy: "alice"}
			require.NoError(t, kg.CreateChangeSet(ctx, &cs))
			appendOp(t, kg, testWS, cs.ID, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("new", term("name", "en-US", model.TermPreferred))})
			first, err := engine.StartPilot(ctx, testWS, kg, cs, "project", "main")
			require.NoError(t, err)

			if status == ChangeSetMerged {
				// Piloting the preferred term leaves its review requirement in place.
				_, err = engine.MergeChangeSet(ctx, testWS, kg, cs)
				require.ErrorContains(t, err, "must be approved before merge")
				driveToApproved(t, kg, testWS, cs.ID)
				require.NoError(t, kg.AddReview(ctx, &ChangeSetReview{
					WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: "bob", Verdict: VerdictApprove,
				}))
				approved, err := kg.GetChangeSet(ctx, testWS, cs.ID)
				require.NoError(t, err)
				cs = *approved
			}

			closeTx, err := kg.db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = closeTx.Rollback() }()
			var closingPID int
			require.NoError(t, closeTx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&closingPID))
			bound := kg.Bind(closeTx)
			closing := NewEngine(nil, tb.Bind(closeTx), bound)
			switch status {
			case ChangeSetMerged:
				_, err = closing.MergeChangeSet(ctx, testWS, bound, cs)
			case ChangeSetAbandoned:
				_, err = closing.AbandonChangeSet(ctx, testWS, bound, cs)
			case ChangeSetSuperseded:
				_, err = closing.SupersedeChangeSet(ctx, testWS, bound, cs, "next")
			}
			require.NoError(t, err)
			started := make(chan error, 1)
			go func() {
				_, err := engine.StartPilot(ctx, testWS, kg, cs, first.ProjectID, first.Stream)
				started <- err
			}()
			require.Eventually(t, func() bool {
				var waiting bool
				err := kg.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))", closingPID).Scan(&waiting)
				return err == nil && waiting
			}, 10*time.Second, 20*time.Millisecond)
			require.NoError(t, closeTx.Commit())
			require.ErrorIs(t, <-started, ErrPilotChangeSetClosed)

			pilots, err := kg.ListPilots(ctx, testWS, cs.ID)
			require.NoError(t, err)
			assert.Empty(t, pilots)
			_, found, err := tb.GetConcept(ctx, first.shadowID("c", "new"))
			require.NoError(t, err)
			assert.False(t, found)
		})
	}
}

func TestPostgresSubmissionRollsBackPilotRetirement(t *testing.T) {
	ctx := t.Context()
	kg := newTestStore(t)
	tb, err := pgterms.NewPostgresStoreFromDB(kg.db, storekeytest.Key(t, "tenant"))
	require.NoError(t, err)
	engine := NewEngine(nil, tb, kg)
	prior := ChangeSet{ID: "previous", WorkspaceID: testWS, Origin: "terms-push"}
	require.NoError(t, kg.CreateChangeSet(ctx, &prior))
	appendOp(t, kg, testWS, prior.ID, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("old")})
	ops, err := kg.ListOps(ctx, testWS, prior.ID)
	require.NoError(t, err)
	_, err = SubmitChangeSet(ctx, kg, &prior, ops)
	require.NoError(t, err)
	pilot, err := engine.StartPilot(ctx, testWS, kg, prior, "project", "preview")
	require.NoError(t, err)
	draft := ChangeSet{ID: "next", WorkspaceID: testWS, Origin: "terms-push"}
	require.NoError(t, kg.CreateChangeSet(ctx, &draft))
	appendOp(t, kg, testWS, draft.ID, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("new")})
	ops, err = kg.ListOps(ctx, testWS, draft.ID)
	require.NoError(t, err)
	_, err = SubmitChangeSet(ctx, kg, &draft, ops)
	require.ErrorContains(t, err, "requires the workspace terms store")
	_, err = kg.db.ExecContext(ctx, `ALTER TABLE kg_changesets ADD CONSTRAINT keep_next_draft CHECK (id <> 'next' OR status <> 'in_review')`)
	require.NoError(t, err)
	result, err := engine.SubmitChangeSet(ctx, &draft, ops)
	require.Error(t, err)
	require.Empty(t, result.RetirementEvents("author", ""))
	got, err := kg.GetChangeSet(ctx, testWS, prior.ID)
	require.NoError(t, err)
	assert.Equal(t, ChangeSetInReview, got.Status)
	pilots, err := kg.ListPilots(ctx, testWS, prior.ID)
	require.NoError(t, err)
	require.Len(t, pilots, 1)
	_, exists, err := tb.GetConcept(ctx, pilot.shadowID("c", "old"))
	require.NoError(t, err)
	assert.True(t, exists)
	_, err = kg.db.ExecContext(ctx, `ALTER TABLE kg_changesets DROP CONSTRAINT keep_next_draft`)
	require.NoError(t, err)
	result, err = engine.SubmitChangeSet(ctx, &draft, ops)
	require.NoError(t, err)
	assert.Equal(t, []string{prior.ID}, result.Superseded)
	_, exists, err = tb.GetConcept(ctx, pilot.shadowID("c", "old"))
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestPostgresTermRemovalReview(t *testing.T) {
	ctx := t.Context()
	kg := newTestStore(t)
	tb, err := pgterms.NewPostgresStoreFromDB(kg.db, storekeytest.Key(t, "workspace-slug"))
	require.NoError(t, err)
	engine := NewEngine(nil, tb, kg)
	for _, status := range []model.TermStatus{model.TermPreferred, model.TermForbidden, model.TermApproved} {
		t.Run(string(status), func(t *testing.T) {
			id := "concept-" + string(status)
			_, err := tb.CreateConcept(ctx, concept(id, term("warning", "en", model.TermApproved), term("Warnung", "de", status)), "")
			require.NoError(t, err)
			cs := ChangeSet{WorkspaceID: testWS, Name: "Remove translation", CreatedBy: "alice"}
			require.NoError(t, kg.CreateChangeSet(ctx, &cs))
			appendOp(t, kg, testWS, cs.ID, 0, OpTermRemove, TermRemovePayload{ConceptID: id, Locale: "de", Text: "Warnung", From: status})
			if status != model.TermApproved {
				_, err = engine.MergeChangeSet(ctx, testWS, kg, cs)
				require.ErrorContains(t, err, "must be approved before merge")
				driveToApproved(t, kg, testWS, cs.ID)
				require.NoError(t, kg.AddReview(ctx, &ChangeSetReview{WorkspaceID: testWS, ChangesetID: cs.ID, Reviewer: "bob", Verdict: VerdictApprove}))
				approved, err := kg.GetChangeSet(ctx, testWS, cs.ID)
				require.NoError(t, err)
				cs = *approved
			}
			_, err = engine.MergeChangeSet(ctx, testWS, kg, cs)
			require.NoError(t, err)
			c, held, err := tb.GetConcept(ctx, id)
			require.NoError(t, err)
			require.True(t, held)
			require.Len(t, c.Terms, 1)
			assert.Equal(t, "warning", c.Terms[0].Text)
		})
	}
}

func TestPostgresRefusesTermEditsBeforeWriting(t *testing.T) {
	ctx := t.Context()
	kg := newTestStore(t)
	tb, err := pgterms.NewPostgresStoreFromDB(kg.db, storekeytest.Key(t, "workspace-slug"))
	require.NoError(t, err)
	_, err = tb.CreateConcept(ctx, concept("c1", term("warning", "en", model.TermForbidden)), "")
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		kind    OpType
		payload any
	}{
		{"status in update", OpTermUpdate, TermUpdatePayload{ConceptID: "c1", Locale: "en", Text: "warning", Term: term("warning", "en", model.TermApproved)}},
		{"stale removal", OpTermRemove, TermRemovePayload{ConceptID: "c1", Locale: "en", Text: "warning", From: model.TermApproved}},
		{"legacy removal", OpTermRemove, map[string]string{"concept_id": "c1", "locale": "en", "text": "warning"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := ChangeSet{WorkspaceID: testWS, Name: tc.name, CreatedBy: "alice"}
			require.NoError(t, kg.CreateChangeSet(ctx, &cs))
			appendOp(t, kg, testWS, cs.ID, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("c2", term("note", "en", model.TermApproved))})
			appendOp(t, kg, testWS, cs.ID, 0, tc.kind, tc.payload)
			res, err := NewEngine(nil, tb, kg).MergeChangeSet(ctx, testWS, kg, cs)
			require.ErrorIs(t, err, ErrMergeConflict)
			require.Len(t, res.Conflicts, 1)
			assert.Contains(t, res.Conflicts[0].Reason, "forbidden")
			assert.Empty(t, res.AppliedOps)
			_, held, err := tb.GetConcept(ctx, "c2")
			require.NoError(t, err)
			assert.False(t, held)
		})
	}
}

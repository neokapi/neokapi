//go:build integration

package knowledge

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// TestListChangeSetSummariesCountsOps proves the list answers "N changes" from
// its own query — the reason a dashboard no longer reads every change-set's
// detail to render a row.
func TestListChangeSetSummariesCountsOps(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	empty := &ChangeSet{WorkspaceID: testWS, Name: "empty", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, empty))
	full := &ChangeSet{WorkspaceID: testWS, Name: "full", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, full))
	for range 3 {
		require.NoError(t, store.AppendOp(ctx, &ChangeSetOp{
			WorkspaceID: testWS, ChangesetID: full.ID, Op: OpConceptDelete,
			Payload: mustJSON(t, ConceptDeletePayload{ConceptID: "c1"}), CreatedBy: "alice",
		}))
	}

	summaries, err := store.ListChangeSetSummaries(ctx, testWS, "")
	require.NoError(t, err)
	counts := map[string]int{}
	for _, cs := range summaries {
		counts[cs.Name] = cs.OpsCount
	}
	assert.Equal(t, map[string]int{"empty": 0, "full": 3}, counts)

	// The status filter narrows the same query.
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, full.ID, ChangeSetInReview))
	inReview, err := store.ListChangeSetSummaries(ctx, testWS, ChangeSetInReview)
	require.NoError(t, err)
	require.Len(t, inReview, 1)
	assert.Equal(t, "full", inReview[0].Name)
	assert.Equal(t, 3, inReview[0].OpsCount)
}

// The ops of several change-sets come from one read, each in the order they were
// added and of this workspace alone.
func TestOpsOf(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	add := func(workspace, name string, concepts ...string) string {
		cs := &ChangeSet{WorkspaceID: workspace, Name: name, CreatedBy: "alice"}
		require.NoError(t, store.CreateChangeSet(ctx, cs))
		for _, id := range concepts {
			require.NoError(t, store.AppendOp(ctx, &ChangeSetOp{
				WorkspaceID: workspace, ChangesetID: cs.ID, Op: OpConceptDelete,
				Payload: mustJSON(t, ConceptDeletePayload{ConceptID: id}), CreatedBy: "alice",
			}))
		}
		return cs.ID
	}
	one, two := add(testWS, "one", "c3", "c1", "c2"), add(testWS, "two", "c4")
	empty, other := add(testWS, "empty"), add("ws-other", "other", "c5")
	add(testWS, "not asked for", "c6")

	ops, err := store.OpsOf(ctx, testWS, []string{one, two, empty, other})
	require.NoError(t, err)
	concepts := map[string][]string{}
	for id, of := range ops {
		for _, op := range of {
			var p ConceptDeletePayload
			require.NoError(t, json.Unmarshal(op.Payload, &p))
			concepts[id] = append(concepts[id], p.ConceptID)
		}
	}
	assert.Equal(t, map[string][]string{one: {"c3", "c1", "c2"}, two: {"c4"}}, concepts)

	ops, err = store.OpsOf(ctx, testWS, nil)
	require.NoError(t, err)
	assert.Empty(t, ops)
}

func TestCountChangeSetsByStatus(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	submitted := &ChangeSet{WorkspaceID: testWS, Name: "submitted", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, submitted))
	require.NoError(t, store.AppendOp(ctx, &ChangeSetOp{
		WorkspaceID: testWS, ChangesetID: submitted.ID, Op: OpConceptDelete,
		Payload: mustJSON(t, ConceptDeletePayload{ConceptID: "c1"}), CreatedBy: "alice",
	}))
	require.NoError(t, store.SetChangeSetStatus(ctx, testWS, submitted.ID, ChangeSetInReview))
	require.NoError(t, store.CreateChangeSet(ctx,
		&ChangeSet{WorkspaceID: testWS, Name: "draft", CreatedBy: "alice"}))

	counts, err := store.CountChangeSetsByStatus(ctx, testWS)
	require.NoError(t, err)
	assert.Equal(t, 1, counts[ChangeSetDraft])
	assert.Equal(t, 1, counts[ChangeSetInReview])
	assert.Zero(t, counts[ChangeSetMerged])
}

// TestSetChangeSetImpactRoundtrips proves the summary survives the JSONB column
// and reaches every read of the change-set, and that storing it is not an edit.
func TestSetChangeSetImpactRoundtrips(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()

	cs := &ChangeSet{WorkspaceID: testWS, Name: "impact", CreatedBy: "alice"}
	require.NoError(t, store.CreateChangeSet(ctx, cs))

	before, err := store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Nil(t, before.Impact, "a change-set carries no summary until one is computed")

	summary := &ImpactSummary{
		TotalBlocks: 900, AffectedBlocks: 12, NewViolations: 7, Words: 340, Projects: 2,
		Partial: true, PartialReason: "time budget exhausted",
		ComputedAt: time.Date(2026, 8, 9, 10, 0, 0, 0, time.UTC),
		// The cost split rides the same JSONB column. It is the number a reviewer
		// reads first and the stored summary is what they read by default, so a
		// nested field that did not survive the column would take the split off
		// the page for every submitted change-set while the totals stayed.
		Reach: &ReachSummary{
			AnnotateBlocks: 9, AnnotateTargets: 20, AnnotateApproved: 6,
			TransformBlocks: 3, TransformTargets: 7, TransformApproved: 2,
			TransformProjects: 1,
		},
		Places: []AffectedPlace{{
			ProjectID: "p", ProjectName: "Docs", Stream: "main", NewViolations: 1,
			Place: passage.At("guide.md", "u-1", model.Variant("de")),
		}},
	}
	require.NoError(t, store.SetChangeSetImpact(ctx, testWS, cs.ID, summary))

	got, err := store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Impact)
	assert.Equal(t, *summary, *got.Impact)
	assert.WithinDuration(t, before.UpdatedAt, got.UpdatedAt, 0,
		"a computed summary is not an edit and must not move the change-set up a recency list")

	// The list read carries it too, so a dashboard needs no second call.
	summaries, err := store.ListChangeSetSummaries(ctx, testWS, "")
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.NotNil(t, summaries[0].Impact)
	assert.Equal(t, 12, summaries[0].Impact.AffectedBlocks)

	require.NoError(t, store.SetChangeSetImpact(ctx, testWS, cs.ID, nil))
	cleared, err := store.GetChangeSet(ctx, testWS, cs.ID)
	require.NoError(t, err)
	assert.Nil(t, cleared.Impact)
}

// ListOpenChanges lists what still waits, with everyone who wrote a part of
// it.
func TestListOpenChangesNamesTheAuthors(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	add := func(name string, to ...ChangeSetStatus) *ChangeSet {
		t.Helper()
		cs := &ChangeSet{WorkspaceID: testWS, Name: name, CreatedBy: "alice"}
		require.NoError(t, store.CreateChangeSet(ctx, cs))
		for _, by := range []string{"bea", "alice"} {
			require.NoError(t, store.AppendOp(ctx, &ChangeSetOp{
				WorkspaceID: testWS, ChangesetID: cs.ID, Op: OpConceptDelete,
				Payload: mustJSON(t, ConceptDeletePayload{ConceptID: "c1"}), CreatedBy: by,
			}))
		}
		for _, status := range to {
			require.NoError(t, store.SetChangeSetStatus(ctx, testWS, cs.ID, status))
		}
		return cs
	}
	add("draft")
	add("in review", ChangeSetInReview)
	add("approved", ChangeSetInReview, ChangeSetApproved)
	add("abandoned", ChangeSetInReview, ChangeSetAbandoned)
	require.NoError(t, store.CreateChangeSet(ctx, &ChangeSet{WorkspaceID: testWS, Name: "empty", CreatedBy: "carl"}))

	open, err := store.ListOpenChanges(ctx, testWS)
	require.NoError(t, err)
	authors, ops := map[string][]string{}, map[string]int{}
	for _, cs := range open {
		authors[cs.Name], ops[cs.Name] = cs.Authors, cs.OpsCount
	}
	assert.Equal(t, map[string][]string{
		"draft": {"alice", "bea"}, "in review": {"alice", "bea"}, "approved": {"alice", "bea"}, "empty": {"carl"},
	}, authors)
	assert.Equal(t, map[string]int{"draft": 2, "in review": 2, "approved": 2, "empty": 0}, ops)
}

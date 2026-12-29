package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// dropTheTerm leaves a converged project in which two of b.json's model
// drafts in French lack "Bravo", a term the project keeps as it is.
func dropTheTerm(t *testing.T, h *outageHarness, name string) string {
	t.Helper()
	ctx := context.Background()
	p := h.projectIn(name, "ws-"+name)
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)

	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	var stored []*model.Block
	for _, sb := range blocks {
		switch sb.Block.SourceText() {
		case "Bravo sentence number 1":
			sb.Block.SetTargetText(model.LocaleFrench, "Phrase numéro 1")
		case "Bravo sentence number 2":
			sb.Block.SetTargetText(model.LocaleFrench, "Phrase numéro 2")
		}
		stored = append(stored, sb.Block)
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", stored))
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.Properties = map[string]string{"dnt_terms": "Bravo"}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))
	return p
}

// recheckAndWait asks for a recheck of French and waits for the run it starts.
func recheckAndWait(t *testing.T, h *outageHarness, p string) *bstore.ConvergenceRun {
	t.Helper()
	rec, err := recheckStream(t, h.s, p, `{"locale":"fr"}`, platauth.PermManageProject)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out RecheckResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(t, out.RunID)
	return h.await(out.RunID)
}

// bravoCalls counts the calls after the first `from` that carry b.json's
// failing sentences.
func bravoCalls(from int) int {
	n := 0
	for _, c := range theOutageFake.asked()[from:] {
		if strings.Contains(c, "sentence number 1") || strings.Contains(c, "sentence number 2") {
			n++
		}
	}
	return n
}

// Marks an earlier recheck left are owed whether or not this run's first
// derive runs the checks. A push that leaves French short of full coverage
// keeps the checks from running there; the run drafts the marked item anyway.
func TestRecheckMarks_SurvivingMarksAreDraftedBesideAFreshPush(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := dropTheTerm(t, h, "recheck-surviving-marks")
	// An earlier recheck marked b.json failing in French, and its run ended
	// before drafting it.
	_, err := h.runs.MarkCheckFailed(ctx, p, "main", []bstore.WorkRow{{Item: "b.json", Locale: "fr"}})
	require.NoError(t, err)
	h.addItem(p, "c.json", "Charlie", 1)
	from := len(theOutageFake.snapshot())

	recheckAndWait(t, h, p)
	h.awaitSettled(p)

	assert.Positive(t, bravoCalls(from), "the marked item is drafted")
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for _, sb := range blocks {
		assert.Contains(t, sb.Block.TargetText(model.LocaleFrench), "Bravo", "every translation keeps the term")
	}
}

// A redraft that fails the same check again leaves that translation for
// review, and only that translation: the item stays with the runs. The next
// recheck sends it to no model, since one redraft per source revision is all
// a failing translation gets.
func TestRecheckMarks_ARedraftThatFailsAgainWaitsForReview(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := dropTheTerm(t, h, "recheck-fails-again")
	// The model keeps losing the term, which reaches it masked as a sentinel.
	theOutageFake.drop("[[DNT_0]]")

	from := len(theOutageFake.snapshot())
	recheckAndWait(t, h, p)
	require.Positive(t, bravoCalls(from), "the first recheck drafts the failing translations")
	assert.Equal(t, bstore.WorkNeedsWork, draftScopeState(t, h, p), "the item is not left for a person")
	assert.Equal(t, map[string]string{"b.json/1": platstore.CheckRedraftHeld, "b.json/2": platstore.CheckRedraftHeld}, redraftStates(t, h, p),
		"each redraft that failed again waits for review")

	from = len(theOutageFake.snapshot())
	run := recheckAndWait(t, h, p)
	assert.Zero(t, bravoCalls(from), "no model is asked again")
	assert.Equal(t, bstore.ConvergenceRunParked, run.State)
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason, "the run waits on the failing translations, not on no progress")
	failing := map[string]int{}
	for _, l := range run.Standing {
		failing[l.Locale] = l.FailingChecks
	}
	assert.Equal(t, map[string]int{"fr": 2}, failing, "the run says in which language")
	left, err := h.runs.NeedsPerson(ctx, p, "main")
	require.NoError(t, err)
	assert.False(t, left["fr"]["b.json"], "the item is not left for a person")
}

// draftScopeState is the state of b.json's French row.
func draftScopeState(t *testing.T, h *outageHarness, p string) string {
	t.Helper()
	scope, err := h.runs.ReadDraftScope(context.Background(), p, "main", "b.json", "fr")
	require.NoError(t, err)
	return scope.State
}

// redraftStates is the state of each French check redraft of the project, by
// item and the number of the sentence it translates.
func redraftStates(t *testing.T, h *outageHarness, p string) map[string]string {
	t.Helper()
	ctx := context.Background()
	rows, err := h.cs.ListCheckRedrafts(ctx, p, "main", "")
	require.NoError(t, err)
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main"})
	require.NoError(t, err)
	byUnit := map[string]string{}
	for _, sb := range blocks {
		src := sb.Block.SourceText()
		byUnit[sb.ItemName+"\x00"+jobs.CheckRedraftUnit(sb)] = src[strings.LastIndex(src, " ")+1:]
	}
	out := map[string]string{}
	for _, r := range rows {
		if r.Variant == "fr" {
			out[r.ItemName+"/"+byUnit[r.ItemName+"\x00"+r.Unit]] = r.State
		}
	}
	return out
}

// A run finds a model's draft failing the checks with no recheck before it,
// and drafts it once more, told what failed. The redraft that passes
// converges the run.
func TestCheckRedraft_ARunDraftsAFailingTranslationOnceMore(t *testing.T) {
	h := newOutageHarness(t)
	p := dropTheTerm(t, h, "redraft-once")

	from := len(theOutageFake.snapshot())
	run := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, run.State)
	require.Positive(t, bravoCalls(from), "the failing translations are drafted again")
	told := 0
	for _, c := range theOutageFake.snapshot()[from:] {
		if strings.Contains(c, "it fails the") {
			told++
		}
	}
	assert.Positive(t, told, "the redraft is told which check failed")
	assert.Equal(t, map[string]string{"b.json/1": platstore.CheckRedraftDrafted, "b.json/2": platstore.CheckRedraftDrafted}, redraftStates(t, h, p))
	blocks, err := h.cs.GetBlocks(context.Background(), platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for _, sb := range blocks {
		assert.Contains(t, sb.Block.TargetText(model.LocaleFrench), "Bravo", "every translation keeps the term")
	}
}

// A redraft that fails again parks the run on the failing checks, never as a
// run that made no progress, and the next run asks no model about it.
func TestCheckRedraft_ASecondFailureParksOnTheChecks(t *testing.T) {
	h := newOutageHarness(t)
	p := dropTheTerm(t, h, "redraft-fails-again")
	theOutageFake.drop("[[DNT_0]]")

	from := len(theOutageFake.snapshot())
	run := h.await(h.start(h.s, p).ID)
	require.Positive(t, bravoCalls(from))
	assert.Equal(t, bstore.ConvergenceRunParked, run.State)
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
	assert.Equal(t, map[string]string{"b.json/1": platstore.CheckRedraftHeld, "b.json/2": platstore.CheckRedraftHeld}, redraftStates(t, h, p))

	from = len(theOutageFake.snapshot())
	run = h.await(h.start(h.s, p).ID)
	assert.Zero(t, bravoCalls(from), "a translation that failed its redraft is drafted no more")
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
}

// A change to a held translation's source returns it to the loop with a
// redraft of its own: the next run drafts the new source and, when that
// draft fails the checks too, drafts it once more before it waits for
// review. The translation whose source is unchanged is not drafted.
func TestCheckRedraft_AChangedSourceEarnsAnotherRedraft(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := dropTheTerm(t, h, "redraft-source-changed")
	theOutageFake.drop("[[DNT_0]]")
	run := h.await(h.start(h.s, p).ID)
	require.Equal(t, convergence.StallChecksFailing, run.StallReason)
	require.Equal(t, map[string]string{"b.json/1": platstore.CheckRedraftHeld, "b.json/2": platstore.CheckRedraftHeld}, redraftStates(t, h, p))

	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	var stored []*model.Block
	for _, sb := range blocks {
		if sb.Block.SourceText() == "Bravo sentence number 1" {
			sb.Block.SetSourceText("Bravo sentence number 1 revised")
		}
		stored = append(stored, sb.Block)
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", stored))

	from := len(theOutageFake.snapshot())
	run = h.await(h.start(h.s, p).ID)
	assert.Equal(t, 2, countIn(from, "number 1 revised"), "the new source is drafted, then redrafted once")
	assert.Zero(t, countIn(from, "sentence number 2"), "the unchanged held translation is not drafted")
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
}

// countIn counts the calls after the first `from` that ask for a translation of a
// text with s.
func countIn(from int, s string) int {
	n := 0
	for _, c := range theOutageFake.asked()[from:] {
		if strings.Contains(c, s) {
			n++
		}
	}
	return n
}

// A target that fails the checks only because the voice bound at its point
// does not resolve is never sent to a model: a new draft cannot change a
// binding. Two rechecks ask no model, and the item stays owed.
func TestRecheckMarks_AnUnresolvedVoiceBindingIsNotRedrafted(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.projectIn("recheck-unresolved-voice", "ws-recheck-unresolved-voice")
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)

	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	if proj.Properties == nil {
		proj.Properties = map[string]string{}
	}
	proj.Properties["voice_profile_id"] = "0b9c4f1e-2a7d-4f61-9a55-3c1d2e8f7a10"
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	from := len(theOutageFake.snapshot())
	for range 2 {
		run := recheckAndWait(t, h, p)
		assert.NotEqual(t, bstore.ConvergenceRunConverged, run.State, "a target the voice was not checked against is owed")
	}
	assert.Empty(t, theOutageFake.snapshot()[from:], "no model is asked to draft a target only a binding fails")
}

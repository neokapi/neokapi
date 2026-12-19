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
	bstore "github.com/neokapi/neokapi/bowrain/store"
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
	for _, c := range theOutageFake.snapshot()[from:] {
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

// A redraft that fails the same check again leaves the item for a person at
// once. The next recheck sends it to no model: drafting it again against the
// same source and checks would repeat the attempt.
func TestRecheckMarks_ARedraftThatFailsAgainIsLeftForAPerson(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := dropTheTerm(t, h, "recheck-fails-again")
	// The model keeps losing the term, which reaches it masked as a sentinel.
	theOutageFake.drop("[[DNT_0]]")

	from := len(theOutageFake.snapshot())
	recheckAndWait(t, h, p)
	require.Positive(t, bravoCalls(from), "the first recheck drafts the failing translations")
	scope, err := h.runs.ReadDraftScope(ctx, p, "main", "b.json", "fr")
	require.NoError(t, err)
	require.Equal(t, bstore.WorkNeedsPerson, scope.State, "the redraft failed the same check again")

	from = len(theOutageFake.snapshot())
	recheckAndWait(t, h, p)
	assert.Zero(t, bravoCalls(from), "no model is asked again")
	scope, err = h.runs.ReadDraftScope(ctx, p, "main", "b.json", "fr")
	require.NoError(t, err)
	assert.Equal(t, bstore.WorkNeedsPerson, scope.State)
	left, err := h.runs.NeedsPerson(ctx, p, "main")
	require.NoError(t, err)
	assert.True(t, left["fr"]["b.json"], "the item surfaces for a person")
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

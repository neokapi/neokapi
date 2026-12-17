package server

import (
	"context"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// draftedIn counts the project's blocks on main that hold a target in the
// language.
func (h *outageHarness) draftedIn(projectID string, locale model.LocaleID) int {
	h.t.Helper()
	blocks, err := h.cs.GetBlocks(h.t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(h.t, err)
	n := 0
	for _, b := range blocks {
		if b.Block != nil && b.Block.HasTarget(locale) {
			n++
		}
	}
	return n
}

// addGerman adds German to the project's targets, and returns the
// recipe.changed event the project update publishes.
func (h *outageHarness) addGerman(projectID, source string) platev.Event {
	h.t.Helper()
	ctx := h.t.Context()
	proj, err := h.cs.GetProject(ctx, projectID)
	require.NoError(h.t, err)
	proj.TargetLanguages = []model.LocaleID{model.LocaleFrench, model.LocaleGerman}
	require.NoError(h.t, h.cs.UpdateProject(ctx, proj))
	return platev.Event{
		ID: id.New(), Type: platev.EventRecipeChanged, ProjectID: projectID,
		Data: platev.RecipeChange{
			Source:  source,
			Targets: &platev.TargetsChange{Before: []string{"fr"}, After: []string{"fr", "de"}},
		}.Data(),
	}
}

// A language added to an on-push project that has converged is drafted:
// the change marks every item in it, and the reconciler's view derives the
// whole stream.
func TestAddedLanguage_IsDraftedOnAConvergedStream(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("added")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)

	require.NoError(t, h.s.markAddedLanguages(h.addGerman(p, "project")))
	require.Eventually(t, func() bool { return h.draftedIn(p, model.LocaleGerman) == 6 },
		30*time.Second, 50*time.Millisecond, "every block is drafted in German")
	h.awaitSettled(p)
	assert.Equal(t, 6, h.draftedIn(p, model.LocaleFrench), "French is untouched")
}

// A language added to an on-push project is drafted once. The change starts
// one view, and the same event delivered again marks nothing and starts no
// other view.
func TestAddedLanguage_IsDraftedOnce(t *testing.T) {
	h := newOutageHarness(t)
	h.s.EventClaims = newTestEventClaims(t)
	p := h.project("added-once")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)
	before := h.runCount(p)

	ev := h.addGerman(p, "project")
	require.NoError(t, h.s.markAddedLanguages(ev))
	require.Eventually(t, func() bool { return h.draftedIn(p, model.LocaleGerman) == 6 },
		30*time.Second, 50*time.Millisecond, "every block is drafted in German")
	h.awaitSettled(p)
	assert.Equal(t, before+1, h.runCount(p), "adding the language starts one view")

	require.NoError(t, h.s.markAddedLanguages(ev))
	assert.Empty(t, h.workLeft(p), "a redelivered change marks nothing")
	h.awaitSettled(p)
	assert.Equal(t, before+1, h.runCount(p), "a redelivered change starts no view")
}

// A manual project starts no view when a language is added, and its next run
// drafts the language. A proposed change marks nothing.
func TestAddedLanguage_ManualProjectDraftsItOnTheNextRun(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("added-manual")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	require.NoError(t, h.s.markAddedLanguages(h.addGerman(p, recipeChangeSourceProposal)))
	assert.Empty(t, h.workLeft(p), "a proposal adds no language")

	require.NoError(t, h.s.markAddedLanguages(h.addGerman(p, "project")))
	assert.Equal(t, []string{"/de"}, h.workLeft(p), "every item is marked in German")
	assert.Equal(t, 1, h.runCount(p), "a manual project starts no view")

	run, opened, err := h.s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, opened)
	view := h.await(run.ID)
	require.Equal(t, bstore.ConvergenceRunConverged, view.State)
	assert.Equal(t, 6, h.draftedIn(p, model.LocaleGerman), "the run drafts German")
	h.awaitSettled(p)
}

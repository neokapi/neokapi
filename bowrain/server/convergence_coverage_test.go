package server

import (
	"context"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blocksWithTarget counts the project's blocks on main that hold a target in
// the language.
func (h *outageHarness) blocksWithTarget(projectID string, locale model.LocaleID) int {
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

// A target language no derive has covered is behind, never passed, and the
// stream's next view derives the whole stream for it, even when a mark would
// scope the view to one item and the last full pass is recent.
func TestCoverage_AnUncoveredLanguageIsBehindUntilAWholeDeriveCoversIt(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	o := h.s.convergence
	p := h.project("coverage")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)
	covered, err := h.runs.CoveredLanguages(ctx, p, "main")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"fr": true}, covered, "the whole pass covered French")

	// German is added without a mark, and a French edit marks one item.
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{model.LocaleFrench, model.LocaleGerman}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))
	passed, behind, newlyPassed, _ := o.languageStates(ctx, proj, "main")
	assert.Equal(t, []string{"fr"}, passed)
	assert.Equal(t, []string{"de"}, behind, "no derive has covered German")
	assert.Equal(t, []string{"fr"}, newlyPassed, "the stream's first comparison")

	require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{
		{Item: "a.json", Locale: "fr", Kind: bstore.WorkDraft, Read: true},
	}))
	run, opened, err := o.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, opened)
	view := h.await(run.ID)
	require.Equal(t, bstore.ConvergenceRunConverged, view.State)
	assert.Equal(t, 6, h.blocksWithTarget(p, model.LocaleGerman), "the view derives the whole stream in German")
	h.awaitSettled(p)

	passed, behind, newlyPassed, _ = o.languageStates(ctx, proj, "main")
	assert.Equal(t, []string{"de", "fr"}, passed)
	assert.Empty(t, behind)
	assert.Equal(t, []string{"de"}, newlyPassed, "German passes once a derive has covered it")
}

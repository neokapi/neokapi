//go:build !js

package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
)

// The local map grades decisions per file through one join of the ledger and
// the block history with the block cache (projectdb.DB.DecisionHealth). These
// tests hold its counts to the ones `kapi status` derives by reading every
// file, at each step of a project's life: settled, a source edit under an
// approval and under the loop's own translation, and a re-draft.

// statusHealth is the project's stale and awaiting-review counts as `kapi
// status` grades them.
func statusHealth(t *testing.T, a *App, recipe string) (stale, awaitingReview int) {
	t.Helper()
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	root := filepath.Dir(recipe)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	tally, err := a.ProjectCoverageTally(context.Background(), proj, root, units, nil)
	require.NoError(t, err)
	for _, lc := range tally.Rollup(gate.RuleSet{}) {
		stale += lc.Stale
		awaitingReview += lc.StaleAwaitingReview
	}
	return stale, awaitingReview
}

// mapHealth is the same two counts as the local map reports them for the
// project's one file, and over the project.
func mapHealth(t *testing.T, a *App, cmd Command, document string) (stale, awaitingReview int) {
	t.Helper()
	m, err := a.ContextMap(context.Background(), cmd, contextnav.MapRequest{})
	require.NoError(t, err)
	for _, u := range m.Unavailable {
		assert.NotContains(t, u, "stale", "the local map grades decisions")
	}
	for _, tile := range m.Tiles {
		require.NotNil(t, tile.Health.Stale)
		require.NotNil(t, tile.Health.AwaitingReview)
		stale += *tile.Health.Stale
		awaitingReview += *tile.Health.AwaitingReview
	}
	zoom, err := a.ContextMap(context.Background(), cmd, contextnav.MapRequest{Zoom: true})
	require.NoError(t, err)
	var found bool
	for _, tile := range zoom.Tiles {
		if tile.Ref.ID != document {
			continue
		}
		found = true
		assert.Equal(t, stale, *tile.Health.Stale, "the file holds the project's stale units")
		assert.Equal(t, awaitingReview, *tile.Health.AwaitingReview)
	}
	assert.True(t, found, "the zoomed map has a tile for %s", document)
	return stale, awaitingReview
}

// extractNow re-reads the project into the block cache, as the next `kapi up`
// does on drift.
func extractNow(t *testing.T, a *App, recipe string) {
	t.Helper()
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	pctx := project.NewProjectContext(proj, recipe)
	resolved, err := pctx.ResolveContent(a.FormatReg)
	require.NoError(t, err)
	_, err = a.ExtractToProjectStore(context.Background(), a.FormatReg, filepath.Dir(recipe), pctx, resolved)
	require.NoError(t, err)
}

func TestContextMapHealthAgreesWithStatus(t *testing.T) {
	a, cmd, recipe := newFlowProject(t, project.MaterializeManual)
	root := filepath.Dir(recipe)
	src := filepath.Join(root, "src", "en.json")
	ctx := context.Background()
	agree := func(step string, wantStale, wantReview int) {
		t.Helper()
		stale, review := statusHealth(t, a, recipe)
		require.Equal(t, wantStale, stale, "%s: kapi status's stale count", step)
		require.Equal(t, wantReview, review, "%s: kapi status's awaiting-review count", step)
		mStale, mReview := mapHealth(t, a, cmd, "src/en.json")
		assert.Equal(t, stale, mStale, "%s: the map's stale count is kapi status's", step)
		assert.Equal(t, review, mReview, "%s: the map's awaiting-review count is kapi status's", step)
	}

	runOnePass(t, a, cmd, recipe)
	agree("the loop's translations", 0, 0)

	for _, key := range []string{"greeting", "farewell"} {
		_, err := decideUnit(ctx, a, recipe, ReviewUnitRef{File: "src/qps.json", Key: key, Locale: "qps"}, ReviewDecisionApproved, "")
		require.NoError(t, err)
	}
	agree("two approvals", 0, 0)

	// The source moves under one approval and under one translation nobody
	// decided.
	require.NoError(t, os.WriteFile(src,
		[]byte(`{"greeting": "Hello there", "farewell": "Goodbye now", "thanks": "Thank you kindly"}`+"\n"), 0o644))
	extractNow(t, a, recipe)
	agree("a source edit under an approval and under the loop's translation", 2, 0)

	// The loop re-drafts both. The undecided one is current again; the
	// approved one stays stale and now waits on a person.
	runOnePass(t, a, cmd, recipe)
	agree("a re-draft", 1, 1)

	_, err := decideUnit(ctx, a, recipe, ReviewUnitRef{File: "src/qps.json", Key: "greeting", Locale: "qps"}, ReviewDecisionApproved, "")
	require.NoError(t, err)
	agree("the re-approval", 0, 0)
}

// TestContextMapHealthWaitsForReextraction: a block cache written before it
// carried revisions grades nothing, and the map says why rather than report
// zero.
func TestContextMapHealthWaitsForReextraction(t *testing.T) {
	a, cmd, recipe := newFlowProject(t, project.MaterializeManual)
	runOnePass(t, a, cmd, recipe)
	db, err := a.ProjectDB(context.Background(), filepath.Dir(recipe))
	require.NoError(t, err)
	require.NoError(t, db.PutMeta(context.Background(), projectdb.MetaBlocksSchemaVersion, "2026-10-30.1"))
	require.True(t, db.BlockStoreStale(context.Background()))

	m, err := a.ContextMap(context.Background(), cmd, contextnav.MapRequest{})
	require.NoError(t, err)
	for _, tile := range m.Tiles {
		assert.Nil(t, tile.Health.Stale)
	}
	assert.Contains(t, m.Unavailable, "stale and awaiting_review: the block cache predates this kapi; run `kapi up` to re-extract it.")
}

// The project map counts each file's blocks over a limit as the last check of
// the whole project recorded them in the check cache. A file no such check has
// recorded says nothing, and a check whose flags change which findings a block
// gets leaves the count as the project's own check left it.
func TestContextMapCountsBlocksOverALimitFromTheProjectCheck(t *testing.T) {
	root := constraintsCheckProject(t)
	app := &App{}
	app.InitRegistries()
	t.Cleanup(app.Shutdown)
	recipe := recipeOf(root)
	extractNow(t, app, recipe)
	overLimit := func() *int {
		t.Helper()
		cmd := executionCommand(t)
		cmd.Flags().String(projectFlagName, recipe, "")
		m, err := app.ContextMap(t.Context(), cmd, contextnav.MapRequest{Zoom: true, Point: "app/mobile"})
		require.NoError(t, err)
		for _, u := range m.Unavailable {
			assert.NotContains(t, u, "over_limit", "the local project counts blocks over a limit")
		}
		assert.Contains(t, m.Measures, "over_limit counts the blocks over a limit as the last check of each file found them.")
		assert.Empty(t, m.Notes, "how a number is counted is no note")
		for _, tile := range m.Tiles {
			if tile.Ref.ID == "locales/en/app.json" {
				return tile.Health.OverLimit
			}
		}
		t.Fatalf("no tile for the catalog in %+v", m.Tiles)
		return nil
	}
	assert.Nil(t, overLimit(), "no check of the project has recorded the file")

	report, _ := cacheCheck(t, app, root, true, nil)
	require.NotEmpty(t, report.Findings)
	got := overLimit()
	require.NotNil(t, got)
	assert.Equal(t, 1, *got, "the long string breaks the catalog's hard limit")

	cacheCheck(t, app, root, true, func(cmd *EnvCommand) {
		cmd.Flags().Int("max-chars", 0, "")
		require.NoError(t, cmd.Flags().Set("max-chars", "4"))
	})
	got = overLimit()
	require.NotNil(t, got)
	assert.Equal(t, 1, *got, "a check with --max-chars is not the project's check")
}

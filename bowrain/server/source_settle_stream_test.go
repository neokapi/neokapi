package server

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storeStreamSource stores one source item on a stream of the project.
func storeStreamSource(t *testing.T, cs platstore.ContentStore, projectID, stream, item, id, text string) {
	t.Helper()
	require.NoError(t, cs.StoreItem(t.Context(), projectID, stream, &platstore.Item{
		ProjectID: projectID, Name: item, Format: "json",
	}))
	b := model.NewBlock(id, text)
	b.Translatable = true
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), projectID, stream, item, []*model.Block{b}))
}

// A run on a branch stream settles and gates that stream's source. Main holds
// source that cannot settle and the branch holds source that can, so a run
// that read main would hold the branch on main's source, and stamp main.
func TestSettleSource_ABranchRunSettlesItsOwnStream(t *testing.T) {
	cs, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	const projectID, branch = "settle-branch-stream", "feature-x"
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: projectID, Name: projectID, DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
	}))
	require.NoError(t, cs.CreateStream(t.Context(), &platstore.Stream{ProjectID: projectID, Name: branch, Parent: "main"}))
	storeStreamSource(t, cs, projectID, "main", "held.json", "k", "   ")
	storeStreamSource(t, cs, projectID, branch, "ready.json", "k", "A well-formed sentence.")

	s := &Server{ContentStore: cs}
	s.convergence = newConvergenceOrchestrator(s)
	o := s.convergence

	run := &bstore.ConvergenceRun{ID: "run-branch", ProjectID: projectID, Stream: branch}
	res := o.runSettleSource(t.Context(), run, convergence.NewEmitter(nil), nil, true)
	assert.Equal(t, 1, res.Total, "the run settles the branch's one source block")
	assert.Zero(t, res.BlockedOnSource, "the branch's source clears the gate")
	assert.Zero(t, run.BlockedOnSource)

	got, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: branch})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, model.SourceStatusWritten, sourceStatusOf(got[0].Block), "the branch's block is stamped")

	onMain, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, onMain, 1)
	assert.Equal(t, model.SourceStatusNew, sourceStatusOf(onMain[0].Block), "a branch run leaves main's source as it was")

	producible, held, err := o.gateItemsBySource(t.Context(), projectID, branch, []string{"ready.json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ready.json"}, producible, "the branch's item is produced")
	assert.Zero(t, held)

	// Main, settled by a run of its own, holds its unsettled source.
	mainRun := &bstore.ConvergenceRun{ID: "run-main", ProjectID: projectID, Stream: "main"}
	res = o.runSettleSource(t.Context(), mainRun, convergence.NewEmitter(nil), nil, true)
	assert.Equal(t, 1, res.Total)
	assert.Equal(t, 1, res.BlockedOnSource, "main's blank source is held")
	producible, held, err = o.gateItemsBySource(t.Context(), projectID, "main", []string{"held.json"})
	require.NoError(t, err)
	assert.Empty(t, producible)
	assert.Equal(t, []string{"held.json"}, held)
}

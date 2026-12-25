package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	sqlmemory "github.com/neokapi/neokapi/bowrain/memory"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A job on a pull request's overlay (#4487) recycles what content memory
// holds and drafts nothing: the block content memory does not cover stays
// untranslated, and the job records no block sent to AI. The same job on a
// branch stream drafts that block.
func TestWorkerOverlay_RecyclesAndDraftsNothing(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)

	const (
		projectID = "proj-overlay"
		wsSlug    = "acme-overlay"
	)
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    projectID,
		Name:                  "Overlay Test",
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr"},
	}))
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{
		ProjectID: projectID, Name: "pr-7", Parent: "main", Kind: store.StreamKindOverlay,
	}))
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{ProjectID: projectID, Name: "feature-x", Parent: "main"}))
	for _, stream := range []string{"pr-7", "feature-x"} {
		require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, stream, "en.json", []*model.Block{
			model.NewBlock("b1", "Hello"),
			model.NewBlock("b2", "Brand new string"),
		}))
	}

	storekeytest.Workspace(t, db, "ws-1", wsSlug)
	tm, err := sqlmemory.NewPostgresStoreFromDB(db, storekeytest.Key(t, wsSlug))
	require.NoError(t, err)
	require.NoError(t, tm.Add(ctx, fwmemory.Entry{
		ID: "e-hello",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Hello"}}},
			"fr": {{Text: &model.TextRun{Text: "Bonjour"}}},
		},
		HintSrcLang: "en",
	}))

	deps := &WorkerDeps{
		JobStore:      js,
		ContentStore:  cs,
		Platform:      &PlatformProviderConfig{Provider: "demo"},
		ProviderStore: &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: "demo"}},
		MemoryResolver: MemoryResolverFunc(func(workspaceID string) (fwmemory.Store, error) {
			return sqlmemory.NewPostgresStoreFromDB(db, storekeytest.Of(t, db, workspaceID))
		}),
	}

	run := func(stream string) (map[string]string, *TranslationJob) {
		t.Helper()
		job := &TranslationJob{
			ID:               "job-" + stream,
			WorkspaceSlug:    wsSlug,
			WorkspaceID:      "ws-1",
			ProjectID:        projectID,
			ItemName:         "en.json",
			Stream:           stream,
			TargetLocale:     "fr",
			ProviderConfigID: "platform",
			Model:            "demo",
			Status:           StatusQueued,
		}
		require.NoError(t, js.CreateJob(ctx, job))
		claimed, epoch, err := js.ClaimJob(ctx, job.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, executeTranslationWithDeps(ctx, deps, job, epoch))
		stored, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: "en.json"})
		require.NoError(t, err)
		targets := map[string]string{}
		for _, sb := range stored {
			targets[sb.Block.SourceText()] = sb.Block.TargetText("fr")
		}
		reloaded, err := js.GetJob(ctx, job.ID)
		require.NoError(t, err)
		return targets, reloaded
	}

	targets, job := run("pr-7")
	assert.Equal(t, "Bonjour", targets["Hello"], "an overlay recycles from content memory")
	assert.Empty(t, targets["Brand new string"], "an overlay drafts nothing with AI")
	assert.Equal(t, 1, job.ViaMemory)
	assert.Equal(t, 0, job.ViaAI, "no block of an overlay goes to AI")

	targets, job = run("feature-x")
	assert.Equal(t, "Bonjour", targets["Hello"])
	assert.NotEmpty(t, targets["Brand new string"], "a branch stream drafts what content memory does not cover")
	assert.Equal(t, 1, job.ViaAI)
}

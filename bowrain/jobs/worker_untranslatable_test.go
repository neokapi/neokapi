package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A block with no translatable text is never owed a draft, whether its format
// keeps it as written or its original is empty: a job over its item counts only
// the blocks it sends to the translator, and a second job over the same item
// owes nothing.
func TestWorker_ABlockWithNoTranslatableTextIsNotOwed(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)

	const projectID = "proj-untranslatable"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    projectID,
		Name:                  "Untranslatable",
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr"},
	}))
	kept := model.NewBlock("b2", "text-processing")
	kept.Translatable = false
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "metadata.json", []*model.Block{
		model.NewBlock("b1", "Batch Collector"),
		kept,
		model.NewBlock("b3", ""),
	}))

	deps := &WorkerDeps{
		JobStore:      js,
		ContentStore:  cs,
		Platform:      &PlatformProviderConfig{Provider: "demo"},
		ProviderStore: &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: "demo"}},
	}
	run := func(id string) *TranslationJob {
		job := &TranslationJob{
			ID: id, WorkspaceSlug: "acme", ProjectID: projectID, ItemName: "metadata.json",
			TargetLocale: "fr", ProviderConfigID: "platform", Model: "demo", Status: StatusQueued,
		}
		require.NoError(t, js.CreateJob(ctx, job))
		claimed, epoch, err := js.ClaimJob(ctx, job.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, executeTranslationWithDeps(ctx, deps, job, epoch))
		done, err := js.CompleteJob(ctx, job.ID, epoch)
		require.NoError(t, err)
		require.True(t, done)
		reloaded, err := js.GetJob(ctx, job.ID)
		require.NoError(t, err)
		return reloaded
	}

	first := run("job-1")
	assert.Equal(t, 1, first.ViaAI, "only the translatable block goes to the translator")

	second := run("job-2")
	assert.Equal(t, 0, second.ViaAI, "a second job owes nothing")
	assert.Equal(t, 0, second.TotalBlocks)
}

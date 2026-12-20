package jobs

import (
	"io"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/formats/arb"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// arbBlocks reads an ARB catalog with the ARB reader.
func arbBlocks(t *testing.T, content string) []*model.Block {
	t.Helper()
	r := arb.NewReader()
	require.NoError(t, r.Open(t.Context(), &model.RawDocument{
		URI: "app_en.arb", SourceLocale: "en", Encoding: "UTF-8",
		Reader: io.NopCloser(strings.NewReader(content)),
	}))
	defer r.Close()
	var blocks []*model.Block
	for res := range r.Read(t.Context()) {
		require.NoError(t, res.Error)
		if b, ok := res.Part.Resource.(*model.Block); ok && res.Part.Type == model.PartBlock {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

// An ARB message made of one placeholder is a translatable block whose source
// is an inline code alone. The translator has nothing to draft in it, so the
// job keeps its source as its translation, as kapi does, sends only the other
// block to the translator, and a second job owes nothing.
func TestWorker_ABlockOfCodesAloneConverges(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)

	const projectID = "proj-codes-alone"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Codes alone", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
	}))
	blocks := arbBlocks(t, `{"@@locale": "en", "who": "{name}", "@who": {"placeholders": {"name": {}}}, `+
		`"greeting": "Hello {name}", "@greeting": {"placeholders": {"name": {}}}}`)
	require.Len(t, blocks, 2)
	require.True(t, blocks[0].Translatable)
	require.Empty(t, blocks[0].SourceText(), "the reader holds the message as a placeholder")
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "app_en.arb", blocks))

	deps := &WorkerDeps{
		JobStore:      js,
		ContentStore:  cs,
		Platform:      &PlatformProviderConfig{Provider: "demo"},
		ProviderStore: &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: "demo"}},
	}
	run := func(id string) *TranslationJob {
		job := &TranslationJob{
			ID: id, WorkspaceSlug: "acme", ProjectID: projectID, ItemName: "app_en.arb",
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
	assert.Equal(t, 1, first.ViaAI, "only the block with text goes to the translator")

	stored, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: "main", ItemName: "app_en.arb"})
	require.NoError(t, err)
	ledger := loadDecisionLedger(ctx, cs, projectID, "main")
	for _, sb := range stored {
		assert.False(t, ledger.needsDraft(sb, "fr"), "%s owes no draft", sb.Block.Name)
		if sb.Block.Name == "who" {
			fr, ok := sb.Block.TargetEdition("fr")
			require.True(t, ok, "the block holds a translation")
			assert.Equal(t, model.RunsRevision(model.EditionKey{}, sb.Block.SourceRuns()),
				model.RunsRevision(model.EditionKey{}, fr.Runs), "its translation is its source")
		}
	}

	// The coverage the convergence derive reads counts both blocks as
	// translated into French.
	stats, err := cs.GetBlockStats(ctx, projectID, "main")
	require.NoError(t, err)
	require.Len(t, stats, 2)
	for _, st := range stats {
		assert.Contains(t, st.TargetLocales, "fr")
	}

	second := run("job-2")
	assert.Equal(t, 0, second.ViaAI, "a second job owes nothing")
	assert.Equal(t, 0, second.TotalBlocks)
}

package jobs

import (
	"strings"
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

// A target content memory recycles is written through the logged change
// path, as a draft is, so a convergence view that only recycled finds a
// target change past its cursor and delivers main.
func TestWorkerRecycle_LogsTheTargetItWrote(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)

	const (
		projectID = "proj-recycle-log"
		wsSlug    = "acme"
	)
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Recycle Log", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"},
	}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{
		model.NewBlock("b1", "Hello"),
	}))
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
	recycle := func(jobID string) {
		t.Helper()
		job := &TranslationJob{
			ID: jobID, WorkspaceSlug: wsSlug, WorkspaceID: "ws-1", ProjectID: projectID, ItemName: "en.json",
			TargetLocale: "fr", ProviderConfigID: "platform", Model: "demo", Status: StatusQueued,
		}
		require.NoError(t, js.CreateJob(ctx, job))
		claimed, epoch, err := js.ClaimJob(ctx, job.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, executeTranslationWithDeps(ctx, deps, job, epoch))
	}
	targetChanges := func(since int64) int {
		t.Helper()
		page, err := cs.GetChanges(ctx, projectID, "main", since, nil, 100)
		require.NoError(t, err)
		n := 0
		for _, c := range page.Changes {
			if strings.HasPrefix(c.ChangeType, "target_") && c.Locale == "fr" {
				n++
			}
		}
		return n
	}

	before, err := cs.LatestCursor(ctx, projectID, "main")
	require.NoError(t, err)
	recycle("job-recycle-1")
	stored, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, "Bonjour", stored[0].Block.TargetText("fr"), "the target is recycled")
	reloaded, err := js.GetJob(ctx, "job-recycle-1")
	require.NoError(t, err)
	require.Equal(t, 1, reloaded.ViaMemory)
	require.Equal(t, 0, reloaded.ViaAI, "nothing reached the translator")
	assert.Equal(t, 1, targetChanges(before), "the recycled target is logged as a change")
}

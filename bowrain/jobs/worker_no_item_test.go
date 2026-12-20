package jobs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/id"
)

// A translation job that names no item is refused before it reads anything:
// its block query would be the whole stream.
func TestExecuteTranslation_RefusesAJobThatNamesNoItem(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := context.Background()
	projectID := "no-item-" + id.New()
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "No item", DefaultSourceLanguage: "en",
	}))
	job := &TranslationJob{
		ID: id.New(), WorkspaceSlug: "_anon", ProjectID: projectID,
		TargetLocale: "fr", Status: StatusQueued,
	}

	require.ErrorIs(t, executeTranslationWithDeps(ctx, deps, job, 0), errNoItem)
	require.False(t, isTransientError(errNoItem), "a job with no item fails for good")
}

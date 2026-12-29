package jobs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// unreadAccess is a content store that cannot say who may edit a block.
type unreadAccess struct{ *bstore.PostgresStore }

func (unreadAccess) GetBlockAccess(context.Context, string, string, string) (string, string, error) {
	return "", "", errors.New("the database does not answer")
}

// A re-draft writes only while its block has the access state the request was
// permitted at. A block somebody restricted or published since keeps its
// translation, whether the state moved before the job ran or while the model
// was drafting, and the job says why.
func TestWorker_ARedraftWritesOnlyAtTheAccessItWasPermittedAt(t *testing.T) {
	const moved = "the access to this block changed after the draft was requested, so nothing was written; request the draft again"
	for name, tc := range map[string]struct {
		permitted string // the state on the job
		at        string // the state when the job starts
		during    string // the state the block gets while the model drafts
		unread    bool
		sentence  string // "" when the draft lands
		asked     bool   // the model was asked
	}{
		"open, as it was":              {permitted: bstore.BlockAccessOpen, at: bstore.BlockAccessOpen, asked: true},
		"restricted, as it was":        {permitted: bstore.BlockAccessRestricted, at: bstore.BlockAccessRestricted, asked: true},
		"published, as it was":         {permitted: bstore.BlockAccessPublished, at: bstore.BlockAccessPublished, asked: true},
		"restricted since":             {permitted: bstore.BlockAccessOpen, at: bstore.BlockAccessRestricted, sentence: moved},
		"published since":              {permitted: bstore.BlockAccessRestricted, at: bstore.BlockAccessPublished, sentence: moved},
		"opened since":                 {permitted: bstore.BlockAccessRestricted, at: bstore.BlockAccessOpen, sentence: moved},
		"judged at no state":           {at: bstore.BlockAccessRestricted, sentence: moved},
		"restricted while it is made":  {permitted: bstore.BlockAccessOpen, at: bstore.BlockAccessOpen, during: bstore.BlockAccessRestricted, sentence: moved, asked: true},
		"a state that cannot be read":  {permitted: bstore.BlockAccessOpen, at: bstore.BlockAccessOpen, unread: true, sentence: "read who may edit the text to draft again: the database does not answer"},
		"a job from before, open text": {at: bstore.BlockAccessOpen, asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPriorFixture(t)
			ctx := t.Context()
			read := func() (string, string) {
				stored, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
				require.NoError(t, err)
				require.Len(t, stored, 1)
				return stored[0].Block.ID, stored[0].Block.TargetText("fr")
			}
			block, before := read()
			require.NoError(t, f.cs.SetBlockAccess(ctx, f.projectID, "main", block, tc.at, ""))
			exchanges := recordExchanges(t)
			if tc.during != "" {
				t.Cleanup(aiprovider.AddRecorder(func(context.Context, aiprovider.Exchange) {
					assert.NoError(t, f.cs.SetBlockAccess(ctx, f.projectID, "main", block, tc.during, ""))
				}))
			}
			if tc.unread {
				f.deps.ContentStore = unreadAccess{f.cs}
			}

			job := f.job("job-redraft-access")
			job.RedraftBlock, job.RedraftEdition, job.RedraftAccess = block, "fr", tc.permitted
			require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
			err := processJobWithDeps(ctx, f.deps, job.ID)

			done, gerr := f.deps.JobStore.GetJob(ctx, job.ID)
			require.NoError(t, gerr)
			assert.Equal(t, tc.permitted, done.RedraftAccess)
			_, after := read()
			assert.Equal(t, tc.asked, exchanges() != "", "whether the model was asked")
			if tc.sentence == "" {
				require.NoError(t, err)
				assert.Equal(t, StatusCompleted, done.Status)
				assert.NotEqual(t, before, after)
				return
			}
			require.Error(t, err)
			assert.Equal(t, StatusFailed, done.Status)
			assert.Equal(t, tc.sentence, done.Error)
			assert.Equal(t, before, after, "nothing is written")
		})
	}
}

// A text of inline codes alone gets its source as its translation without a
// model, and only at the same access.
func TestWorker_ARedraftOfCodesAloneKeepsToTheAccessToo(t *testing.T) {
	f := newPriorFixture(t)
	ctx := t.Context()
	b := &model.Block{ID: "codes", Translatable: true}
	b.SetSourceRuns([]model.Run{{Ph: &model.PlaceholderRun{ID: "1", Data: "{name}"}}})
	require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", "codes.json", []*model.Block{b}))
	stored, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: "codes.json"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.NoError(t, f.cs.SetBlockAccess(ctx, f.projectID, "main", stored[0].Block.ID, bstore.BlockAccessRestricted, ""))

	job := f.job("job-codes")
	job.ItemName, job.RedraftBlock, job.RedraftAccess = "codes.json", stored[0].Block.ID, bstore.BlockAccessOpen
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	require.Error(t, processJobWithDeps(ctx, f.deps, job.ID))
	stored, err = f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: "codes.json"})
	require.NoError(t, err)
	assert.False(t, stored[0].Block.HasTarget("fr"))
}

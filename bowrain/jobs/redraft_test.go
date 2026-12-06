package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A block a person approved is owed no draft, so an ordinary job leaves it.
// A re-draft job drafts that block alone, with its approved pair in the
// prompt, and its new translation lands as a draft for review.
func TestWorker_ARedraftDraftsAnApprovedBlockAgain(t *testing.T) {
	f := newPriorFixture(t)
	ctx := t.Context()
	fp := f.fingerprint(t)
	f.approve(t, fp)
	_, err := f.cs.UpsertUnitDecisions(ctx, f.projectID, "main", []venue.UnitDecision{{
		ItemName: priorItem, Unit: priorUnit, Variant: "fr", Status: string(model.TargetStatusEstablished),
		ReviewState: venue.ReviewStateApproved, Revision: frRevision(priorOldTarget),
		Basis: srcRevision(priorOldSource), DecidedAt: "2026-11-01T10:00:00Z", GoverningFingerprint: fp,
	}})
	require.NoError(t, err)

	plain := f.translate(t, "job-plain")
	assert.Equal(t, 0, plain.TotalBlocks, "an approved, current block is owed nothing")

	stored, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	exchanges := recordExchanges(t)

	job := f.job("job-redraft")
	job.RedraftBlock = stored[0].Block.ID
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	read, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, stored[0].Block.ID, read.RedraftBlock, "the job row keeps the block it re-drafts")
	claimed, epoch, err := f.deps.JobStore.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, executeTranslationWithDeps(ctx, f.deps, read, epoch))
	done, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, done.TotalBlocks, "the re-draft drafts its one block")
	assert.Zero(t, done.ViaMemory, "a re-draft never recycles the answer the block holds")
	sent := exchanges()
	assert.Contains(t, sent, priorOldSource, "the block's source reaches the model")
	assert.Contains(t, sent, priorOldTarget, "with the approved answer as its prior version")

	after, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	require.Len(t, after, 1)
	target, ok := after[0].Block.TargetEdition("fr")
	require.True(t, ok)
	assert.NotEqual(t, priorOldTarget, model.RunsText(target.Runs), "the demo provider's draft replaced the approved wording")
	assert.NotEqual(t, model.TargetStatusEstablished, target.Status, "the draft waits for review")
}

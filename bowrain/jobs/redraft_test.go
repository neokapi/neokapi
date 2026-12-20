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

	stored, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	stored[0].Block.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", priorItem, []*model.Block{stored[0].Block}))

	plain := f.translate(t, "job-plain")
	assert.Equal(t, 0, plain.TotalBlocks, "an approved, current block is owed nothing")
	exchanges := recordExchanges(t)

	job := f.job("job-redraft")
	job.RedraftBlock = stored[0].Block.ID
	job.RedraftEdition = "fr"
	job.RedraftCleared = true
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	read, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, stored[0].Block.ID, read.RedraftBlock, "the job row keeps the block it re-drafts")
	assert.Equal(t, "fr", read.RedraftEdition, "and the edition")
	assert.True(t, read.RedraftCleared, "and that its requester may withdraw an approval")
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

// A re-draft whose requester was not cleared for review permission keeps an
// approved translation: the translation was approved after the request was
// checked, or the job was queued before jobs recorded the clearance (no
// edition, not cleared). Its draft lands only where nothing is approved.
func TestWorker_AnUnclearedRedraftKeepsAnApprovedTranslation(t *testing.T) {
	for name, edition := range map[string]string{"approved after the request": "fr", "a job from before the clearance": ""} {
		t.Run(name, func(t *testing.T) {
			f := newPriorFixture(t)
			ctx := t.Context()
			fp := f.fingerprint(t)
			f.approve(t, fp)
			stored, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			// A reviewer approves the translation.
			stored[0].Block.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
			require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", priorItem, []*model.Block{stored[0].Block}))

			job := f.job("job-redraft-uncleared")
			job.RedraftBlock = stored[0].Block.ID
			job.RedraftEdition = edition
			require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
			read, err := f.deps.JobStore.GetJob(ctx, job.ID)
			require.NoError(t, err)
			require.False(t, read.RedraftCleared)
			claimed, epoch, err := f.deps.JobStore.ClaimJob(ctx, job.ID)
			require.NoError(t, err)
			require.True(t, claimed)
			require.NoError(t, executeTranslationWithDeps(ctx, f.deps, read, epoch))

			after, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
			require.NoError(t, err)
			require.Len(t, after, 1)
			target, ok := after[0].Block.TargetEdition("fr")
			require.True(t, ok)
			assert.Equal(t, priorOldTarget, model.RunsText(target.Runs), "the approved wording stays")
			assert.Equal(t, model.Status(model.TargetStatusEstablished), target.Status)
		})
	}
}

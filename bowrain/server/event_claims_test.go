package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// The tests below deliver one event twice to a server consumer, as the Redis
// bus does when an acknowledgement is lost or a consumer exits mid-handler,
// and count what the consumer did. The claims are kept in PostgreSQL.

func newTestEventClaims(t *testing.T) *bstore.EventClaimStore {
	t.Helper()
	return bstore.NewEventClaimStore(pgtest.NewTestDB(t).DB)
}

// claimSettled waits for consumer's claim on eventID to record the end of its act.
func claimSettled(t *testing.T, claims *bstore.EventClaimStore, consumer, eventID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, prior, err := claims.Claim(context.Background(), consumer, eventID)
		return err == nil && prior != nil && prior.Settled
	}, 15*time.Second, 10*time.Millisecond, "%s settles its claim on %s", consumer, eventID)
}

// A redelivered changeset.submitted opens one review task and sends one mail.
func TestPushedChangeSet_RedeliverySummonsOnce(t *testing.T) {
	h := newSummonsHarness(t)
	h.srv.EventClaims = newTestEventClaims(t)
	id := h.draftWithGovernedOps(t, "kapi push 2026-11-29", 2)
	require.NoError(t, h.fake.SetChangeSetStatus(context.Background(), summonsWSID, id, knowledge.ChangeSetInReview))

	ev := knowledge.PlatformEvent(knowledge.MergeEvent{
		Type: knowledge.EventChangeSetSubmitted, WorkspaceID: summonsWSID, ChangesetID: id, Actor: "author",
	}, pushWorkerSource, summonsWSSlug, "author", nil, time.Now())
	ev.ID = "evt-cs-1"

	require.NoError(t, h.srv.handlePushedChangeSet(ev))
	require.NoError(t, h.srv.handlePushedChangeSet(ev))

	assert.Len(t, h.openTasks(t), 1, "one review task")
	assert.Len(t, h.sends.messages(), 1, "one review-request mail")
}

// A redelivered run completion delivers to the forge once.
func TestForgeDelivery_RedeliveryPublishesOnce(t *testing.T) {
	s, stub := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	s.EventClaims = newTestEventClaims(t)
	ctx := context.Background()

	require.NoError(t, s.ContentStore.StoreItem(ctx, "proj1", "main", &platstore.Item{
		ID: "item1", ProjectID: "proj1", Name: "locales/en/app.txt", Format: "plaintext",
	}))
	b := model.NewBlock("greeting", "Hello")
	b.SetTargetText("fr", "Bonjour")
	b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "proj1", "main", "locales/en/app.txt", []*model.Block{b}))

	ev := platev.Event{
		ID: "evt-quiet-1", Type: platev.EventConvergenceActivitySummarized, ProjectID: "proj1",
		Data: map[string]string{"stream": "main", "deliver": "true"},
	}
	require.NoError(t, s.handleForgeDelivery(ev))
	claimSettled(t, s.EventClaims, forgeDeliveryGroup, ev.ID)
	require.NoError(t, s.handleForgeDelivery(ev), "a redelivery is acknowledged")

	assert.Equal(t, 1, stub.Publishes(), "the forge was asked to deliver once")
}

// A redelivered push.completed starts one convergence run, even after the
// first run has finished and the active-run guard no longer holds.
func TestConvergeOnPush_RedeliveryStartsOneRun(t *testing.T) {
	s, runStore := newOnPushHarness(t)
	s.EventClaims = newTestEventClaims(t)
	ctx := context.Background()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{ID: "proj-1", Name: "proj-1"}))

	ev := platev.Event{ID: "evt-push-1", Type: platev.EventPushCompleted, ProjectID: "proj-1", Source: "push"}
	require.NoError(t, s.startOnPushRun(ev, "push"))
	finished := func() bool {
		runs, err := runStore.ListRuns(ctx, "proj-1", 10)
		return err == nil && len(runs) == 1 && runs[0].FinishedAt != nil
	}
	require.Eventually(t, finished, 15*time.Second, 10*time.Millisecond)

	require.NoError(t, s.startOnPushRun(ev, "push"))
	runs, err := runStore.ListRuns(ctx, "proj-1", 10)
	require.NoError(t, err)
	assert.Len(t, runs, 1, "the redelivery starts no second run")
}

// A push event delivered again to another server of the platform, after the
// view it started has ended, starts no second view and marks no work: the
// servers share one claim store.
func TestConvergeOnPush_RedeliveryToAnotherServerStartsNoView(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("redelivered")
	ev := pushOf(p, "a.json", "b.json")

	require.NoError(t, h.s.startOnPushRun(ev, "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)
	claimSettled(t, h.claims, convergeOnPushGroup, ev.ID)
	require.Equal(t, 1, h.runCount(p))

	other := h.server(h.s.JobQueue, h.s.EventBus)
	t.Cleanup(func() { other.convergence.Close(context.Background()) })
	require.NoError(t, other.startOnPushRun(ev, "push"))
	assert.Empty(t, h.workLeft(p), "the redelivery marks nothing")
	assert.Equal(t, 1, h.runCount(p), "the redelivery starts no view")
}

// A redelivered review.completed starts one completing run.
func TestReviewCompletion_RedeliveryStartsOneRun(t *testing.T) {
	s, runStore := newOnPushHarness(t)
	s.EventClaims = newTestEventClaims(t)
	ctx := context.Background()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{ID: "proj-1", Name: "proj-1"}))

	ev := platev.Event{ID: "evt-review-1", Type: platev.EventReviewCompleted, ProjectID: "proj-1"}
	require.NoError(t, s.startReviewCompletionRun(ev))
	require.Eventually(t, func() bool {
		runs, err := runStore.ListRuns(ctx, "proj-1", 10)
		return err == nil && len(runs) == 1 && runs[0].FinishedAt != nil
	}, 15*time.Second, 10*time.Millisecond)

	require.NoError(t, s.startReviewCompletionRun(ev))
	runs, err := runStore.ListRuns(ctx, "proj-1", 10)
	require.NoError(t, err)
	assert.Len(t, runs, 1, "the redelivery starts no second run")
}

// A change-set the summons cannot read settles its claim with the error, so
// the sweeper reports it, rather than as a success with nothing summoned.
func TestPushedChangeSet_UnreadableSettlesWithError(t *testing.T) {
	h := newSummonsHarness(t)
	h.srv.EventClaims = newTestEventClaims(t)

	ev := knowledge.PlatformEvent(knowledge.MergeEvent{
		Type: knowledge.EventChangeSetSubmitted, WorkspaceID: summonsWSID, ChangesetID: "cs-missing", Actor: "author",
	}, pushWorkerSource, summonsWSSlug, "author", nil, time.Now())
	ev.ID = "evt-cs-missing"

	require.NoError(t, h.srv.handlePushedChangeSet(ev), "the claim was taken, so the event is acknowledged")
	assert.Empty(t, h.openTasks(t))

	_, prior, err := h.srv.EventClaims.Claim(context.Background(), pushChangeSetGroup, ev.ID)
	require.NoError(t, err)
	require.NotNil(t, prior)
	assert.True(t, prior.Settled)
	assert.Contains(t, prior.Error, "cs-missing", "the claim records why nothing was summoned")
}

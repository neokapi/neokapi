package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// A preview on a pull request's overlay is worked without AI: the view
// recycles what content memory holds and checks it, calls no provider, and
// holds what is left with drafting_off rather than drafting it. Main drafts
// as before.
func TestOverlay_PreviewDraftsNothingAndHoldsTheRest(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("overlay")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	mainView := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, mainView.State)
	h.awaitSettled(p)
	drafted := theOutageFake.total()
	require.Positive(t, drafted, "main drafts with the provider")

	// The pull request adds an item main does not have.
	require.NoError(t, h.cs.CreateStream(ctx, &platstore.Stream{
		ProjectID: p, Name: "pr/1", Kind: platstore.StreamKindOverlay, Parent: "main",
		Visibility: platstore.StreamPublic,
	}))
	require.NoError(t, h.cs.StoreItem(ctx, p, "pr/1", &platstore.Item{Name: "c.json", Format: "json", ItemType: "file"}))
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "pr/1", "c.json", []*model.Block{
		model.NewBlock("Charlie.0", "Charlie sentence number 0"),
	}))

	require.NoError(t, h.s.startOnPushRun(previewOf(p, "pr/1", "c.json"), "preview"))
	view := h.awaitView(p, mainView.ID)

	assert.Equal(t, "pr/1", view.Stream)
	assert.Equal(t, "preview", view.Trigger)
	assert.Equal(t, bstore.ConvergenceRunParked, view.State)
	assert.Equal(t, StallDraftingOff, view.StallReason)
	assert.Equal(t, drafted, theOutageFake.total(), "the overlay calls no provider")
	assert.Zero(t, theOutageFake.callsWith("Charlie"))

	held, err := h.runs.HeldWork(ctx, p, "pr/1")
	require.NoError(t, err)
	assert.Equal(t, [][2]string{{"c.json", "fr"}}, held[StallDraftingOff])
	assert.Empty(t, h.held(p, StallDraftingOff), "main holds nothing")

	h.s.convergence.mu.Lock()
	assert.Empty(t, h.s.convergence.recycled, "the view's end frees what it recycled")
	h.s.convergence.mu.Unlock()
}

// overlayWith stores a pull request's overlay holding one item main lacks.
func (h *outageHarness) overlayWith(projectID, stream, item string) {
	h.t.Helper()
	ctx := h.t.Context()
	require.NoError(h.t, h.cs.CreateStream(ctx, &platstore.Stream{
		ProjectID: projectID, Name: stream, Kind: platstore.StreamKindOverlay, Parent: "main",
		Visibility: platstore.StreamPublic,
	}))
	require.NoError(h.t, h.cs.StoreItem(ctx, projectID, stream, &platstore.Item{Name: item, Format: "json", ItemType: "file"}))
	require.NoError(h.t, h.cs.StoreBlocksForItem(ctx, projectID, stream, item, []*model.Block{
		model.NewBlock("Charlie.0", "Charlie sentence number 0"),
	}))
}

// previewOf is the event a preview push to the overlay publishes.
func previewOf(projectID, stream, item string) platev.Event {
	return platev.Event{
		ID: id.New(), Type: platev.EventPreviewPushed, ProjectID: projectID, Source: "push",
		Data: map[string]string{"stream": stream, "items": item, platev.DataStreamKind: platev.StreamKindOverlay},
	}
}

// A project's convergence policy governs drafting. A manual project starts
// nothing on a push to main, and still recycles and checks a pull request's
// overlay, which drafts nothing.
func TestOverlay_ManualProjectStillRecyclesAndChecks(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("manual-overlay")
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	assert.Zero(t, h.runCount(p), "a manual project starts nothing on a push to main")

	h.overlayWith(p, "pr/2", "c.json")
	require.NoError(t, h.s.startOnPushRun(previewOf(p, "pr/2", "c.json"), "preview"))
	view := h.awaitView(p)
	assert.Equal(t, "pr/2", view.Stream)
	assert.Equal(t, bstore.ConvergenceRunParked, view.State)
	assert.Equal(t, StallDraftingOff, view.StallReason)
	assert.Zero(t, theOutageFake.total(), "nothing calls a provider")
}

// An overlay's summarized activity says it is an overlay's, so the feed and
// the notifications leave it out (#4487).
func TestOverlay_ActivityEventsNameTheOverlay(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("overlay-activity")
	h.overlayWith(p, "pr/3", "c.json")

	var mu sync.Mutex
	var summaries []platev.Event
	sub := h.s.EventBus.Subscribe(platev.EventConvergenceActivitySummarized, func(ev platev.Event) {
		mu.Lock()
		defer mu.Unlock()
		summaries = append(summaries, ev)
	})
	t.Cleanup(func() { h.s.EventBus.Unsubscribe(sub) })

	require.NoError(t, h.s.startOnPushRun(previewOf(p, "pr/3", "c.json"), "preview"))
	h.awaitView(p)
	// The view's activity is recorded after its state is, so wait for the
	// record before summarizing.
	require.Eventually(t, func() bool {
		now := time.Now()
		due, err := h.s.ConvergenceRunStore.ActivityToSummarize(ctx, now, now, now, 100)
		require.NoError(t, err)
		for _, c := range due {
			if c.ProjectID == p && c.Stream == "pr/3" {
				return true
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond, "the overlay's view records its activity")
	// The record is written before the harness's server gives up the
	// stream's lease, and a stream whose lease is held is not quiet. Stopping
	// that server waits for it to give the lease up.
	h.s.convergence.Close(ctx)
	now := time.Now()
	due, err := h.s.ConvergenceRunStore.ActivityToSummarize(ctx, now, now.Add(-time.Hour), now, 100)
	require.NoError(t, err)
	require.Contains(t, due, bstore.ActivityCandidate{ProjectID: p, Stream: "pr/3", Quiet: true}, "the overlay's stream is quiet")

	o := h.server(h.s.JobQueue, h.s.EventBus).convergence
	o.activityQuiet = 0
	o.summarizeActivity(ctx)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(summaries) > 0
	}, 10*time.Second, 20*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, ev := range summaries {
		assert.Equal(t, "pr/3", ev.Data["stream"])
		assert.True(t, ev.OnOverlay(), "the summary names the overlay")
	}
}

// Turning drafting on in an overlay releases the work it held and drafts it
// through the normal translation jobs, so the workspace's credits hold it as
// they hold main: no credit, no provider call. Once credits are back the
// overlay drafts, and it records who turned drafting on.
func TestOverlay_DraftingOnDraftsThroughTheNormalJobs(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	bill := &switchBilling{mockBillingStore: &mockBillingStore{}}
	h.s.BillingStore = bill
	p := h.projectIn("drafting", "ws-drafting")

	h.overlayWith(p, "pr/4", "c.json")
	require.NoError(t, h.s.startOnPushRun(previewOf(p, "pr/4", "c.json"), "preview"))
	off := h.awaitView(p)
	require.Equal(t, StallDraftingOff, off.StallReason)

	changed, err := h.s.setOverlayDrafting(ctx, p, "pr/4", "github:octocat", "head4444",
		map[string]string{platstore.StreamPropertySameRepository: "true"})
	require.NoError(t, err)
	require.True(t, changed)
	st, err := h.cs.GetStream(ctx, p, "pr/4")
	require.NoError(t, err)
	assert.Equal(t, "github:octocat", st.DraftingBy())

	held := h.awaitRelease(p, off.ID)
	assert.Equal(t, bstore.ConvergenceRunParked, held.State)
	assert.Equal(t, StallNeedsCredits, held.StallReason, "an empty balance holds the overlay's drafts as it holds main's")
	assert.Zero(t, theOutageFake.callsWith("Charlie"), "nothing reaches the provider without credits")

	bill.balance.Store(1_000)
	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-drafting")
	drafted := h.awaitRelease(p, held.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, drafted.State)
	assert.Positive(t, theOutageFake.callsWith("Charlie"), "the overlay drafts once credits allow")

	changed, err = h.s.setOverlayDrafting(ctx, p, "pr/4", "", "", nil)
	require.NoError(t, err)
	assert.True(t, changed)
	st, err = h.cs.GetStream(ctx, p, "pr/4")
	require.NoError(t, err)
	assert.Empty(t, st.DraftingBy(), "removing the label turns drafting off")
}

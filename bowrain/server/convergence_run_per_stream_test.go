package server

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A view on a branch stream holds that stream only. A push to main opens
// main's own view, which converges the pushed content while another server
// still works the branch.
func TestRunPerStream_ABranchRunLeavesMainFree(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("branch-and-main")

	// A server takes a stream before it opens a run on it. An open run on a free
	// stream goes to the first server that looks, which would be the harness's.
	now := time.Now()
	took, err := h.runs.TakeStream(ctx, p, "feature", "another-server", now.Add(time.Hour), now)
	require.NoError(t, err)
	require.True(t, took)
	branch := &bstore.ConvergenceRun{
		ProjectID: p, Stream: "feature", Trigger: "push",
		State: bstore.ConvergenceRunRunning,
	}
	require.NoError(t, h.runs.CreateRunGuarded(ctx, branch))

	h.addItem(p, "c.json", "Charlie", 3)
	require.NoError(t, h.s.startOnPushRun(pushEvent(p), "push"))

	active, err := h.runs.ActiveRun(ctx, p, "main")
	require.NoError(t, err)
	require.NotNil(t, active, "the push to main started main's run")
	assert.NotEqual(t, branch.ID, active.ID)
	got := h.await(active.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, got.State)
	assert.Equal(t, 3, h.frenchTargets(p, "Charlie"))

	still, err := h.runs.GetRun(ctx, branch.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunRunning, still.State, "main's run left the branch run alone")
}

// The reconciler opens a view for every stream with work no view has read,
// main first, rather than one stream at a time. The marks are made with the
// reconciler stopped, and one pass by hand sees both.
func TestRunPerStream_EveryStreamWithWorkMainFirst(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("two-streams")
	h.s.convergence.Close(ctx)
	o := h.server(h.s.JobQueue, nil).convergence
	o.markSettle = 0
	t.Cleanup(func() { o.Close(context.Background()) })

	o.markWork(ctx, p, "feature", bstore.WorkMark{})
	o.markWork(ctx, p, "main", bstore.WorkMark{})
	o.reconcile(ctx)

	require.Eventually(t, func() bool { return len(h.runsOf(p)) == 2 }, 30*time.Second, 25*time.Millisecond,
		"one view per stream")
	runs := h.runsOf(p)
	byStream := map[string]*bstore.ConvergenceRun{}
	for _, r := range runs {
		byStream[r.Stream] = r
	}
	require.Contains(t, byStream, "main")
	require.Contains(t, byStream, "feature")
	assert.False(t, byStream["main"].CreatedAt.After(byStream["feature"].CreatedAt), "main starts first")
	for _, r := range runs {
		h.await(r.ID)
	}
	require.Eventually(t, func() bool { return h.frenchTargets(p, "Alpha") == 3 }, 30*time.Second, 50*time.Millisecond)
}

// pushWork marks each item a push changed in every language, also the ones a
// sync left out of the reading for names and terms, and every item for a push
// that lists none. A push changes the source, so its marks reset the items'
// draft attempts.
func TestPushWork(t *testing.T) {
	assert.Equal(t, []bstore.WorkMark{
		{Item: "a.json", Kind: bstore.WorkDraft, Source: true}, {Item: "b.json", Kind: bstore.WorkDraft, Source: true},
	}, pushWork(map[string]string{"items": "a.json, b.json,"}))
	assert.Equal(t, []bstore.WorkMark{{Kind: bstore.WorkDraft, Source: true}},
		pushWork(map[string]string{"repo": "acme/site"}), "a sync that changed nothing")
	assert.Equal(t, []bstore.WorkMark{
		{Item: "a.json", Kind: bstore.WorkDraft, Source: true}, {Item: "hello, world.md", Kind: bstore.WorkDraft, Source: true},
	}, pushWork(map[string]string{jobs.DataFilesLeftOut: `["a.json","hello, world.md"]`}))
}

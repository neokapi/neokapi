package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
)

// streamListed reports whether the reconciler would take the project's main
// stream now, counting every mark however recent.
func (h *outageHarness) streamListed(projectID string) bool {
	h.t.Helper()
	now := time.Now()
	candidates, err := h.runs.StreamsWithWork(context.Background(), now, now.Add(time.Hour), 1000)
	require.NoError(h.t, err)
	for _, c := range candidates {
		if c.ProjectID == projectID && c.Stream == "main" {
			return true
		}
	}
	return false
}

// A view whose drive panics every time is retaken on every round. After
// maxDrivePanics drives in a row the reconciler stops it with a stall reason,
// and the stream waits for a new mark rather than panicking on every tick.
func TestReconciler_AViewThatKeepsPanickingIsStopped(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background())
	ctx := context.Background()
	p := h.project("keeps-panicking")
	require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{{Item: "a.json", Kind: bstore.WorkDraft, Source: true}}))
	before := contained("convergence stream")

	var drives atomic.Int32
	s := h.reconciling(func(*bstore.ConvergenceRun) convergence.LoopFuncs {
		return convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) {
				// The last drive sees a push land before it panics: work no
				// derive has read when the view stops.
				if drives.Add(1) == maxDrivePanics {
					require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{{Item: "b.json", Kind: bstore.WorkDraft, Source: true}}))
				}
				panic("nil map write")
			},
		}
	})
	view, opened, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, opened)

	got := h.await(view.ID)
	assert.Equal(t, bstore.ConvergenceRunFailed, got.State)
	assert.Equal(t, StallDrivePanicked, got.StallReason)
	assert.NotEmpty(t, got.Error)
	assert.Equal(t, float64(maxDrivePanics), contained("convergence stream")-before, "each drive panicked once")
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 10*time.Second, 25*time.Millisecond)

	// Nothing is left for a round to take: the view has ended and the work
	// marked during it is read.
	assert.False(t, h.streamListed(p), "a stopped view's stream waits for a new mark")
	assert.Equal(t, 1, h.runCount(p))

	// A push marks the stream again, and the reconciler would take it. The
	// reconciler is stopped first, so no round takes the stream before the
	// listing is read.
	s.convergence.Close(ctx)
	require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{{Item: "a.json", Kind: bstore.WorkDraft, Source: true}}))
	assert.True(t, h.streamListed(p), "a new mark starts the stream again")
}

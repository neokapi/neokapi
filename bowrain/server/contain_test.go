package server

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
)

// contained is the number of panics reported for work so far.
func contained(work string) float64 {
	return testutil.ToFloat64(observe.PanicsContainedTotal.WithLabelValues(work))
}

// Work started after a request is answered reports its panic with the stack
// and ends alone.
func TestGoContained_ReportsAPanic(t *testing.T) {
	before := contained("contain test")
	(&Server{}).goContained(t.Context(), "contain test", func(context.Context) { panic("nil map write") })
	require.Eventually(t, func() bool { return contained("contain test") == before+1 }, 5*time.Second, 10*time.Millisecond)
}

// A stream whose drive panics is reported, and the reconciler gives up its
// lease, so another round or another server takes it. The view stays open, so
// every round takes the stream again; this server's rounds come only from
// nudges, which keeps the lease free between them for the test to see.
func TestReconciler_APanickingDriveGivesUpTheStream(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background())
	ctx := context.Background()
	p := h.project("panicking")
	before := contained("convergence stream")

	s := h.server(h.s.JobQueue, nil)
	s.convergence.reconcileEvery = time.Hour
	s.convergence.funcsFor = func(*bstore.ConvergenceRun) convergence.LoopFuncs {
		return convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) { panic("nil map write") },
		}
	}
	s.convergence.StartReconciler()
	t.Cleanup(func() { s.convergence.Close(context.Background()) })

	_, _, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return contained("convergence stream") > before }, 30*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 10*time.Second, 25*time.Millisecond)
	// The work ends just after the lease is given up; a round before then
	// would pass the stream by.
	require.Eventually(t, func() bool { return !s.convergence.isWorking(streamKey{p, "main"}) }, 10*time.Second, 25*time.Millisecond)

	// The next round takes the stream again.
	once := contained("convergence stream")
	s.convergence.nudge()
	require.Eventually(t, func() bool { return contained("convergence stream") > once }, 30*time.Second, 25*time.Millisecond)
}

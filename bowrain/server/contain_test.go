package server

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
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
// lease, so another round or another server takes it.
func TestReconciler_APanickingDriveGivesUpTheStream(t *testing.T) {
	h := newOutageHarness(t)
	h.s.convergence.Close(context.Background())
	ctx := context.Background()
	p := h.project("panicking")
	before := contained("convergence stream")

	s := h.reconciling(func(*bstore.ConvergenceRun) convergence.LoopFuncs {
		return convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) { panic("nil map write") },
		}
	})
	_, _, err := s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return contained("convergence stream") > before }, 30*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 10*time.Second, 25*time.Millisecond)
	assert.NotPanics(t, func() { s.convergence.nudge() })
}

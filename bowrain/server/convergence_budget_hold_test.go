package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// These tests drive the credit and quota holds end to end, on the outage
// harness: the real run loop, the real translation worker and PostgreSQL. The
// workspace's balance and its AI quota are switches.

// switchBilling is a billing store whose balance a test sets.
type switchBilling struct {
	*mockBillingStore
	balance atomic.Int64
}

func (b *switchBilling) CheckCredits(context.Context, string) (int64, error) {
	return b.balance.Load(), nil
}

// switchQuota is an AI quota whose remaining tokens a test sets.
type switchQuota struct{ remaining atomic.Int64 }

func (q *switchQuota) CheckQuota(context.Context, string) (int64, error) {
	return q.remaining.Load(), nil
}

func (q *switchQuota) RecordUsage(context.Context, jobs.AIUsageRecord) error { return nil }

func (q *switchQuota) GetUsageSummary(context.Context, string) (*jobs.UsageSummary, error) {
	return &jobs.UsageSummary{}, nil
}

// jobsOf counts the translation jobs queued for the project.
func (h *outageHarness) jobsOf(projectID string) int {
	h.t.Helper()
	all, err := h.jobs.ListJobs(h.t.Context(), "_anon", 200)
	require.NoError(h.t, err)
	n := 0
	for _, j := range all {
		if j.ProjectID == projectID {
			n++
		}
	}
	return n
}

// A workspace out of credits holds its work: the run parks with
// needs_credits, the items are held, and no job is queued or sent to the AI
// service. A recheck while the balance is still empty releases nothing, and a
// change to another workspace's balance releases nothing. Credits added to
// the workspace release its work, and the run that starts converges.
func TestHold_CreditsHoldWorkUntilTheWorkspaceHasCredits(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	bill := &switchBilling{mockBillingStore: &mockBillingStore{}}
	h.s.BillingStore = bill
	p := h.projectIn("credits", "ws-credits")

	calls := theOutageFake.total()
	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallNeedsCredits, r.StallReason)
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p, StallNeedsCredits))
	assert.Zero(t, h.jobsOf(p), "no job is queued while the work is held")
	assert.Equal(t, calls, theOutageFake.total(), "nothing reaches the AI service")
	streams, err := h.runs.StreamsWithUnreadWork(ctx, p)
	require.NoError(t, err)
	assert.Empty(t, streams, "held work starts no follow-up")

	h.s.convergence.releaseBudgetHolds(ctx, "")
	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-credits")
	assert.Equal(t, 1, h.runCount(p), "an empty balance releases nothing")

	bill.balance.Store(1_000)
	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-other")
	assert.Equal(t, 1, h.runCount(p), "another workspace's credits release nothing")

	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-credits")
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Empty(t, h.held(p, StallNeedsCredits))
	assert.Positive(t, h.jobsOf(p))
}

// A workspace over its monthly AI quota holds its work the same way, and the
// hold monitor's slow recheck releases it once the quota has room again, as
// it does after the monthly reset or a raised limit.
func TestHold_QuotaHoldIsReleasedByTheRecheck(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	quota := &switchQuota{}
	h.s.QuotaStore = quota
	p := h.project("quota")

	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallQuotaExceeded, r.StallReason)
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p, StallQuotaExceeded))
	assert.Zero(t, h.jobsOf(p))

	// A recheck while the quota is spent releases nothing.
	h.s.convergence.releaseBudgetHolds(ctx, "")
	assert.Equal(t, 1, h.runCount(p))

	// The limit resets. Nothing tells the server: its monitor's recheck
	// finds the room and releases the work.
	quota.remaining.Store(1_000_000)
	h.s.convergence.outage.tick = 20 * time.Millisecond
	h.s.convergence.outage.budgetEvery = 0
	h.s.convergence.StartHoldMonitor()
	t.Cleanup(func() { h.s.convergence.Close(context.Background()) })
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Empty(t, h.held(p, StallQuotaExceeded))
}

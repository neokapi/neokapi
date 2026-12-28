package server

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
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

// jobsOf counts the drafting jobs queued for the project. A recycle-only
// job, which a gate that holds the work queues for content memory and which
// calls no provider, is not one.
func (h *outageHarness) jobsOf(projectID string) int {
	h.t.Helper()
	proj, err := h.cs.GetProject(h.t.Context(), projectID)
	require.NoError(h.t, err)
	all, err := h.jobs.ListJobs(h.t.Context(), proj.WorkspaceID, nil, 200)
	require.NoError(h.t, err)
	n := 0
	for _, j := range all {
		if j.ProjectID == projectID && !j.RecycleOnly {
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
	assert.Zero(t, h.jobsOf(p), "no drafting job is queued while the work is held")
	assert.Equal(t, calls, theOutageFake.total(), "nothing reaches the AI service")
	streams, err := unreadStreams(ctx, h.runs, p)
	require.NoError(t, err)
	assert.Empty(t, streams, "held work opens no view")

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

// A paid workspace used up its credits last month, and nobody opens the app. The
// slow recheck of the held work finds the credits of the new month, and the worker
// drafts with them.
func TestHold_TheCreditsOfANewMonthReleaseWork(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	bill, err := billing.NewPgBillingStore(h.db)
	require.NoError(t, err)
	h.s.BillingStore = bill
	h.workerBilling.Store = bill
	const ws = "ws-month"
	require.NoError(t, bill.UpsertSubscription(ctx, &billing.Subscription{
		WorkspaceID: ws, Plan: billing.PlanTeam, Status: "active", SeatCount: 2, StripeSubscriptionID: "sub_1",
	}))
	_, err = bill.GrantTrialCredits(ctx, ws, 0)
	require.NoError(t, err)
	require.NoError(t, bill.DeductCredits(ctx, ws, 2*billing.TeamCreditsPerEditor, "ai_translation", "earlier work"))
	p := h.projectIn("month", ws)

	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallNeedsCredits, r.StallReason)
	h.s.convergence.releaseBudgetHolds(ctx, "")
	assert.Equal(t, 1, h.runCount(p), "the month has not ended")

	_, err = h.db.ExecContext(ctx,
		`UPDATE credit_allocations
		 SET week_start = week_start - INTERVAL '1 month', week_end = week_end - INTERVAL '1 month'
		 WHERE workspace_id = $1 AND source = 'plan'`, ws)
	require.NoError(t, err)
	h.s.convergence.releaseBudgetHolds(ctx, "")
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Empty(t, h.held(p, StallNeedsCredits))
	alloc, err := bill.GetCurrentAllocation(ctx, ws)
	require.NoError(t, err)
	assert.Equal(t, int64(2*billing.TeamCreditsPerEditor), alloc.CreditsTotal)
}

// switchPlan is a billing store whose workspaces have no plan until a test gives
// them one.
type switchPlan struct {
	switchBilling
	subscribed atomic.Bool
}

func (b *switchPlan) WorkspacePlan(context.Context, string) (billing.Plan, error) {
	if b.subscribed.Load() {
		return billing.PlanTeam, nil
	}
	return billing.PlanNone, nil
}

// Content that arrived before the end of a trial is held in a read-only workspace,
// and nothing is written, also not from content memory. The subscription of the
// owner releases it.
func TestHold_ReadOnlyHoldsWorkUntilTheOwnerSubscribes(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	bill := &switchPlan{mockBillingStore: &mockBillingStore{}}
	bill.balance.Store(1_000)
	h.s.StripeClient, h.s.PlatformConfig = billing.NewStripeClient("sk_test_1"), openedPayment()
	h.s.BillingStore = bill
	p := h.projectIn("ended", "ws-ended")

	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallReadOnly, r.StallReason)
	assert.Equal(t, errStallReadOnly.message, r.Error)
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p, StallReadOnly))
	all, err := h.jobs.ListJobs(ctx, "ws-ended", nil, 10)
	require.NoError(t, err)
	assert.Empty(t, all)

	h.s.convergence.releaseBudgetHolds(ctx, "")
	assert.Equal(t, 1, h.runCount(p), "the workspace is still read-only")

	bill.subscribed.Store(true)
	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-ended")
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Empty(t, h.held(p, StallReadOnly))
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

// Credits that run out while a job drafts stop the job at its next chunk. The
// chunks already drafted stay, the run parks with needs_credits and holds the
// item, and nobody is told of a failure. Credits added release the work, and
// the drafted blocks are not sent to the AI service again.
func TestHold_CreditsRunOutPartwayThroughAJob(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	bill := &switchBilling{mockBillingStore: &mockBillingStore{}}
	bill.balance.Store(1_000)
	h.s.BillingStore = bill
	h.workerBilling.Store = bill

	// One item long enough for the worker to draft it in more than one chunk.
	const total = 120
	p := &platstore.Project{
		Name: "partway", WorkspaceID: "ws-partway", DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
	}
	require.NoError(t, h.cs.CreateProject(ctx, p))
	require.NoError(t, EnsureDefaultCollection(ctx, h.cs, p.ID))
	require.NoError(t, h.cs.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "c.json", Format: "json", ItemType: "file"}))
	blocks := make([]*model.Block, 0, total)
	for i := range total {
		blocks = append(blocks, model.NewBlock(fmt.Sprintf("c.%d", i), fmt.Sprintf("Charlie-%03d sentence", i)))
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p.ID, "main", "c.json", blocks))

	// The first chunk's call spends the last of the credits.
	var spent atomic.Bool
	theOutageFake.onCall(func(text string) {
		if strings.Contains(text, "Charlie-") && spent.CompareAndSwap(false, true) {
			bill.balance.Store(0)
		}
	})
	r := h.await(h.start(h.s, p.ID).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallNeedsCredits, r.StallReason)
	drafted := h.frenchTargets(p.ID, "Charlie")
	assert.Positive(t, drafted, "the chunks drafted before the credits ran out stay")
	assert.Less(t, drafted, total, "the rest of the job waits for credits")
	assert.Equal(t, []string{"c.json/fr"}, h.held(p.ID, StallNeedsCredits))
	assert.Zero(t, h.failures.Load(), "running out of credits is announced as no failure")
	kept := h.draftedSource(p.ID, "Charlie")
	sentKept := theOutageFake.callsWith(kept)

	bill.balance.Store(1_000)
	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-partway")
	released := h.awaitRelease(p.ID, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, total, h.frenchTargets(p.ID, "Charlie"))
	assert.Empty(t, h.held(p.ID, StallNeedsCredits))
	assert.Equal(t, sentKept, theOutageFake.callsWith(kept),
		"blocks drafted before the credits ran out are not sent again")
}

// draftedSource returns the source of one of the project's blocks holding
// word that has a French target.
func (h *outageHarness) draftedSource(projectID, word string) string {
	h.t.Helper()
	blocks, err := h.cs.GetBlocks(h.t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(h.t, err)
	for _, b := range blocks {
		if b.Block != nil && strings.Contains(b.Block.SourceText(), word) && b.Block.HasTarget(model.LocaleFrench) {
			return b.Block.SourceText()
		}
	}
	h.t.Fatalf("no block holding %q has a French target", word)
	return ""
}

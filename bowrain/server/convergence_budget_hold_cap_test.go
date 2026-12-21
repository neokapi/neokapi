package server

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// workspaceBilling is a billing store with a balance per workspace.
type workspaceBilling struct {
	*mockBillingStore
	mu      sync.Mutex
	balance map[string]int64
}

func (b *workspaceBilling) CheckCredits(_ context.Context, workspaceID string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.balance[workspaceID], nil
}

func (b *workspaceBilling) set(workspaceID string, n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.balance[workspaceID] = n
}

// overTheCap is more held streams than one page of held streams holds.
const overTheCap = heldStreamsPage + 1

// crowd holds overTheCap main streams for reason in their own projects of
// workspaceID, marked after anything the test held before, and returns the
// projects.
func (h *outageHarness) crowd(workspaceID string, reason convergence.StallReason) []string {
	h.t.Helper()
	ctx := h.t.Context()
	ids := make([]string, 0, overTheCap)
	for i := range overTheCap {
		p := &platstore.Project{Name: fmt.Sprintf("crowd-%03d", i), WorkspaceID: workspaceID, DefaultSourceLanguage: model.LocaleEnglish}
		require.NoError(h.t, h.cs.CreateProject(ctx, p))
		require.NoError(h.t, h.runs.HoldWork(ctx, p.ID, "main", "fr", []string{"x.json"}, reason))
		ids = append(ids, p.ID)
	}
	return ids
}

// stillHeld asserts each project's stream is still held for reason and no
// run has started for it.
func (h *outageHarness) stillHeld(projects []string, reason convergence.StallReason) {
	h.t.Helper()
	for _, p := range projects {
		assert.Len(h.t, h.held(p, reason), 1, "project %s stays held", p)
		assert.Zero(h.t, h.runCount(p), "no run starts for project %s", p)
	}
}

// A credit change releases the workspace's held work even when more streams
// than a page of held streams are held in another workspace, newer than its
// own, and releases none of those, though that workspace has credits too.
func TestHold_WorkspaceCreditsReleaseItsWorkPastOtherWorkspaces(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	bill := &workspaceBilling{mockBillingStore: &mockBillingStore{}, balance: map[string]int64{}}
	h.s.BillingStore = bill
	p := h.projectIn("own", "ws-own")

	r := h.await(h.start(h.s, p).ID)
	require.Equal(t, StallNeedsCredits, r.StallReason)
	crowded := h.crowd("ws-crowd", StallNeedsCredits)

	bill.set("ws-own", 1_000)
	bill.set("ws-crowd", 1_000)
	h.s.releaseWorkspaceBudgetHolds(ctx, "ws-own")
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Empty(t, h.held(p, StallNeedsCredits))
	h.stillHeld(crowded, StallNeedsCredits)
}

// The all-workspace recheck visits every held stream: a workspace whose
// credits returned is released although more streams than a page holds are
// held, newer than its own, in a workspace still out of credits.
func TestHold_RecheckReachesEveryHeldStream(t *testing.T) {
	h := newOutageHarness(t)
	bill := &workspaceBilling{mockBillingStore: &mockBillingStore{}, balance: map[string]int64{}}
	h.s.BillingStore = bill
	p := h.projectIn("own", "ws-own")

	r := h.await(h.start(h.s, p).ID)
	require.Equal(t, StallNeedsCredits, r.StallReason)
	crowded := h.crowd("ws-crowd", StallNeedsCredits)

	bill.set("ws-own", 1_000)
	h.s.convergence.releaseBudgetHolds(context.Background(), "")
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Empty(t, h.held(p, StallNeedsCredits))
	h.stillHeld(crowded, StallNeedsCredits)
}

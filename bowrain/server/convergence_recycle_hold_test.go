package server

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// memoryHolding is a content memory with French for every Alpha block and for
// the first bravo Bravo blocks of the harness's project.
func memoryHolding(t *testing.T, bravo int) fwmemory.Store {
	t.Helper()
	mem := fwmemory.NewInMemoryStore()
	add := func(word string, i int) {
		source := fmt.Sprintf("%s sentence number %d", word, i)
		require.NoError(t, mem.Add(t.Context(), fwmemory.Entry{
			ID: "seed-" + source,
			Variants: map[model.LocaleID][]model.Run{
				model.LocaleEnglish: {{Text: &model.TextRun{Text: source}}},
				model.LocaleFrench:  {{Text: &model.TextRun{Text: fmt.Sprintf("%s phrase numéro %d", word, i)}}},
			},
			HintSrcLang: model.LocaleEnglish,
		}))
	}
	for i := range 3 {
		add("Alpha", i)
	}
	for i := range bravo {
		add("Bravo", i)
	}
	return mem
}

// recyclingHarness is the outage harness with the worker reading mem.
func recyclingHarness(t *testing.T, mem fwmemory.Store) *outageHarness {
	t.Helper()
	return newOutageHarnessWith(t, func(d *jobs.WorkerDeps) {
		d.MemoryResolver = jobs.MemoryResolverFunc(func(string) (fwmemory.Store, error) { return mem, nil })
	})
}

// A run whose drafting a budget gate refuses still delivers what content
// memory holds, with no AI call, and holds only what memory did not finish:
// a.json, which memory covers, is translated and not held; b.json, which it
// covers in part, keeps the two recycled blocks and is held for the third.
// When the gate opens, the released run drafts only that block.
func TestHold_ABudgetHoldDeliversWhatContentMemoryHolds(t *testing.T) {
	for _, gate := range []struct {
		name   string
		reason convergence.StallReason
		shut   func(h *outageHarness) (open func())
	}{
		{
			name: "usage limit", reason: StallQuotaExceeded,
			shut: func(h *outageHarness) func() {
				quota := &switchQuota{}
				h.s.QuotaStore = quota
				return func() { quota.remaining.Store(1_000_000) }
			},
		},
		{
			name: "credits", reason: StallNeedsCredits,
			shut: func(h *outageHarness) func() {
				bill := &switchBilling{mockBillingStore: &mockBillingStore{}}
				h.s.BillingStore = bill
				return func() { bill.balance.Store(1_000) }
			},
		},
	} {
		t.Run(gate.name, func(t *testing.T) {
			h := recyclingHarness(t, memoryHolding(t, 2))
			ctx := context.Background()
			open := gate.shut(h)
			p := h.projectIn("recycle-"+gate.name, "ws-recycle")

			calls := theOutageFake.total()
			r := h.await(h.start(h.s, p).ID)
			assert.Equal(t, bstore.ConvergenceRunParked, r.State)
			assert.Equal(t, gate.reason, r.StallReason)
			assert.Equal(t, 3, h.frenchTargets(p, "Alpha"), "content memory's answers are delivered")
			assert.Equal(t, 2, h.frenchTargets(p, "Bravo"))
			assert.Equal(t, []string{"b.json/fr"}, h.held(p, gate.reason), "only what memory did not finish is held")
			assert.Equal(t, calls, theOutageFake.total(), "nothing reaches the AI service")
			assert.Zero(t, h.failures.Load(), "nobody is told of a failure")

			open()
			h.s.convergence.releaseBudgetHolds(ctx, "")
			released := h.awaitRelease(p, r.ID)
			assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
			assert.Equal(t, 3, h.frenchTargets(p, "Bravo"))
			assert.Empty(t, h.held(p, gate.reason))
			assert.Zero(t, theOutageFake.callsWith("Alpha"), "a file with recycled blocks alone makes no request")
			assert.Zero(t, theOutageFake.draftsOf("Bravo sentence number 0"), "no recycled block is drafted")
			assert.Equal(t, 1, theOutageFake.draftsOf("Bravo sentence number 2"), "the remainder is drafted once")
		})
	}
}

// When content memory answers every item a gate refused, nothing is held:
// the run converges with no AI call.
func TestHold_ContentMemoryAnsweringEverythingHoldsNothing(t *testing.T) {
	h := recyclingHarness(t, memoryHolding(t, 3))
	quota := &switchQuota{}
	h.s.QuotaStore = quota
	p := h.project("recycle-all")

	calls := theOutageFake.total()
	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, r.State)
	assert.Equal(t, 3, h.frenchTargets(p, "Alpha"))
	assert.Equal(t, 3, h.frenchTargets(p, "Bravo"))
	assert.Empty(t, h.held(p, StallQuotaExceeded))
	assert.Equal(t, calls, theOutageFake.total())
}

// A refusal of the platform's AI service during a run holds only the items
// its jobs did not finish: the item content memory finished is not held.
func TestAIOutage_HoldsOnlyWhatTheRunsJobsDidNotFinish(t *testing.T) {
	h := recyclingHarness(t, memoryHolding(t, 2))
	p := h.project("recycle-outage")

	theOutageFake.refuse("*")
	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, StallAIUnavailable, r.StallReason)
	assert.Equal(t, 3, h.frenchTargets(p, "Alpha"))
	assert.Equal(t, 2, h.frenchTargets(p, "Bravo"))
	assert.Equal(t, []string{"b.json/fr"}, h.held(p, StallAIUnavailable))
}

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When the AI service refuses one job of a batch on the account's quota, the
// batch's other jobs still recycle what content memory holds, and stop before
// their AI step. The run parks and holds the same items as a refusal always
// has. Once the refusal is released, the next pass drafts only what content
// memory did not cover, and no block is drafted twice.
func TestQuotaRefusal_KeepsTheBatchsContentMemoryReuse(t *testing.T) {
	mem := fwmemory.NewInMemoryStore()
	for i, target := range []string{"Bravo phrase numéro 0", "Bravo phrase numéro 1"} {
		source := "Bravo sentence number " + string(rune('0'+i))
		require.NoError(t, mem.Add(t.Context(), fwmemory.Entry{
			ID: "seed-" + source,
			Variants: map[model.LocaleID][]model.Run{
				model.LocaleEnglish: {{Text: &model.TextRun{Text: source}}},
				model.LocaleFrench:  {{Text: &model.TextRun{Text: target}}},
			},
			HintSrcLang: model.LocaleEnglish,
		}))
	}
	// One job at a time, in the order the run queued them: a.json is refused
	// while b.json is still queued.
	h := newOutageHarnessWith(t, func(d *jobs.WorkerDeps) {
		d.Concurrency = 1
		d.MemoryResolver = jobs.MemoryResolverFunc(func(string) (fwmemory.Store, error) { return mem, nil })
	})
	ctx := context.Background()
	p := h.project("quota-reuse")

	theOutageFake.refuse("Alpha")
	run := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, run.State)
	assert.Equal(t, StallAIUnavailable, run.StallReason)
	assert.Equal(t, resilience.ReasonAIUnavailable, run.Error)
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p, StallAIUnavailable),
		"the items the run was drafting are held")

	var skipped *jobs.TranslationJob
	require.Eventually(t, func() bool {
		all, err := h.jobs.ListJobs(ctx, "_anon", nil, 100)
		require.NoError(t, err)
		for _, j := range all {
			if j.ProjectID == p && j.ItemName == "b.json" && j.Status == jobs.StatusFailed {
				skipped = j
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "b.json's job ends")
	assert.True(t, strings.HasPrefix(skipped.Error, jobs.QuotaSkipPrefix), "ended as a skipped job: %s", skipped.Error)
	assert.Equal(t, string(resilience.FailurePlatformAI), skipped.ErrorClass, "with the refused job's class")
	assert.Equal(t, 2, skipped.ViaMemory)
	assert.Zero(t, skipped.ViaAI)
	assert.Equal(t, 2, h.frenchTargets(p, "Bravo"), "content memory's matches landed")
	assert.Zero(t, h.frenchTargets(p, "Alpha"))
	assert.Zero(t, theOutageFake.callsWith("Bravo"), "the skipped job called no provider")
	assert.Zero(t, h.failures.Load(), "nobody is told about the refusal")

	// The service answers again. The released pass drafts what content
	// memory did not cover, and sends no recycled block.
	theOutageFake.refuse("")
	h.s.convergence.outageTick(ctx)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.awaitRelease(p, run.ID).State)
	assert.Equal(t, 3, h.frenchTargets(p, "Alpha"))
	assert.Equal(t, 3, h.frenchTargets(p, "Bravo"))
	assert.Empty(t, h.held(p, StallAIUnavailable))
	assert.Zero(t, theOutageFake.callsWith("Bravo sentence number 0"))
	assert.Zero(t, theOutageFake.callsWith("Bravo sentence number 1"))
	assert.Equal(t, 1, theOutageFake.callsWith("Bravo sentence number 2"), "the remainder is drafted once")
}

package server

import (
	"context"
	"fmt"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
)

// recyclesBeforeHold reports whether work a gate holds for reason is first
// offered to content memory: the reasons that hold drafting on an AI budget
// (the workspace's credits or usage limit, the platform's AI service). Content
// memory spends none of it: a recycled block records no AI usage and is
// charged no credits.
func recyclesBeforeHold(reason convergence.StallReason) bool {
	switch reason {
	case StallNeedsCredits, StallQuotaExceeded, StallAIUnavailable:
		return true
	}
	return false
}

// recycleBeforeHold queues recycle-only jobs for the items a budget gate
// refused, waits for them, and returns what they produced and the items
// content memory did not finish. Recycling is exact and cosmetic matches only,
// as every job recycles; no provider is called. A run stopped while the jobs
// wait takes back the ones that never started.
func (o *convergenceOrchestrator) recycleBeforeHold(ctx context.Context, proj *platstore.Project, stream, locale string, items []string, pass int, emit *convergence.Emitter) (convergence.PassProduction, []string, error) {
	s := o.server
	pushID := id.New()
	providerConfigID, model := s.translationJobProvider(ctx, proj)
	ids, err := s.queueTranslationJobs(ctx, proj, runStream(stream), items, []string{locale}, pushID, o.workspaceSlug(ctx, proj), "", providerConfigID, model, true)
	if err != nil {
		return convergence.PassProduction{}, items, err
	}
	if len(ids) == 0 {
		return convergence.PassProduction{}, items, nil
	}
	defer func() {
		if ctx.Err() != nil {
			o.holdUnstartedJobs(context.WithoutCancel(ctx), pushID)
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return convergence.PassProduction{}, items, err
		}
		jobList, err := s.JobStore.ListJobsByPushID(ctx, pushID)
		if err != nil {
			return convergence.PassProduction{}, items, fmt.Errorf("poll recycling jobs: %w", err)
		}
		inProgress, viaMemory := 0, 0
		for _, j := range jobList {
			viaMemory += j.ViaMemory
			if j.Status != jobs.StatusCompleted && j.Status != jobs.StatusFailed {
				inProgress++
			}
		}
		split := passSplit(o.localeTranslatedBlocks(ctx, proj, stream, locale), viaMemory, 0)
		emit.Emit(convergence.Event{
			Type: convergence.EventUnitProgress, Stage: convergence.StageAITranslate,
			Pass: pass, Locale: locale, Done: split.Done,
			ViaMemory: split.ViaMemory, ViaAI: split.ViaAI, ViaDraft: split.ViaDraft,
		})
		if inProgress == 0 {
			return split, stillOwing(jobList, items), nil
		}
		select {
		case <-ctx.Done():
			return split, items, ctx.Err()
		case <-time.After(convergePollInterval):
		}
	}
}

// stillOwing returns the items of a pass that its jobs did not finish. An
// item is finished when its job completed, except a recycle-only job that
// left blocks content memory could not answer: its total_blocks, recorded
// before recycling, is more than its via_memory. An item whose job failed, is
// still running, or has no job still owes.
func stillOwing(jobList []*jobs.TranslationJob, items []string) []string {
	finished := map[string]bool{}
	for _, j := range jobList {
		if j.Status != jobs.StatusCompleted {
			continue
		}
		if !j.RecycleOnly || j.ViaMemory >= j.TotalBlocks {
			finished[j.ItemName] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(items), func(item string) bool { return finished[item] })
}

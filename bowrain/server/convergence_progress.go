package server

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/convergence"
)

// localeProgress reports how far a locale is while its jobs are polled. The
// polls are frequent and the jobs move on seldom, so the store counts the
// translated blocks again only after a job moved on. An event is stored in the
// run's log and sent to every open page, so one is emitted only when a number
// differs from the last.
type localeProgress struct {
	count  func(context.Context) (int, error)
	emit   *convergence.Emitter
	pass   int
	locale string

	jobs  []*jobs.TranslationJob // as they were at the last count
	split convergence.PassProduction
	sent  bool
}

// update returns what the pass produced, given its jobs as the poll read them.
// A count that fails leaves the numbers as they are, and the next poll counts
// again.
func (p *localeProgress) update(ctx context.Context, jobList []*jobs.TranslationJob) convergence.PassProduction {
	if p.sent && slices.EqualFunc(p.jobs, jobList, sameProgress) {
		return p.split
	}
	translated, err := p.count(ctx)
	if err != nil {
		return p.split
	}
	viaMemory, viaAI := 0, 0
	for _, j := range jobList {
		viaMemory += j.ViaMemory
		viaAI += j.ViaAI
	}
	split := passSplit(translated, viaMemory, viaAI)
	if !p.sent || split != p.split {
		p.emit.Emit(convergence.Event{
			Type: convergence.EventUnitProgress, Stage: convergence.StageAITranslate,
			Pass: p.pass, Locale: p.locale, Done: split.Done,
			ViaMemory: split.ViaMemory, ViaAI: split.ViaAI, ViaDraft: split.ViaDraft,
		})
	}
	p.jobs, p.split, p.sent = jobList, split, true
	return split
}

// sameProgress reports whether a job stands where it stood. A job stores its
// drafts before it writes one of these columns, so a count made after the
// change includes them.
func sameProgress(a, b *jobs.TranslationJob) bool {
	return a.ID == b.ID && a.Status == b.Status && a.DoneBlocks == b.DoneBlocks &&
		a.ViaMemory == b.ViaMemory && a.ViaAI == b.ViaAI
}

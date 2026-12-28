package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
)

// The server that drives a run can stop or crash, and the next one adopts the
// run (convergence_reconciler.go). The run's events stay one sequence, which a
// client folds into the standing it shows. So the next server starts from the
// events that are stored: it folds them into its own standing, waits for the
// jobs of the pass they leave open, ends that pass, and numbers its own passes
// after it. What the run drafted before counts as its work.

// runPass is a pass of a run, as the run's events contain it.
type runPass struct {
	number, max int
	ended       bool
	// locales are the languages of the pass, and counts the last event of each
	// that has one, with its units.
	locales []string
	counts  map[string]convergence.Event
}

// count keeps ev as the last event of its language.
func (p *runPass) count(ev convergence.Event) {
	ev.Units = cmp.Or(ev.Units, p.counts[ev.Locale].Units)
	p.counts[ev.Locale] = ev
}

// passJobs returns the id that the jobs of a pass share in one language, as
// their push id. The next server finds the jobs of the run by it. A pass of no
// run, as a test drives one, gets an id of its own.
func passJobs(runID string, pass int, locale string) string {
	if runID == "" {
		return id.New()
	}
	return fmt.Sprintf("%s.%d.%s", runID, pass, locale)
}

// foldEvents folds the stored events of a run into standing, and returns the
// passes of the run. A run that begins has no events.
func (o *convergenceOrchestrator) foldEvents(ctx context.Context, runID string, standing *convergence.Standing) []*runPass {
	_, payloads, err := o.server.ConvergenceRunStore.ListEvents(ctx, runID, 0)
	if err != nil {
		slog.WarnContext(ctx, "convergence: the events of a run could not be read; its counts start again", "run", runID, "error", err)
		return nil
	}
	var passes []*runPass
	for _, payload := range payloads {
		var ev convergence.Event
		if err := json.Unmarshal(payload, &ev); err != nil {
			continue
		}
		standing.Observe(ev)
		if ev.Type == convergence.EventPassStart {
			passes = append(passes, &runPass{number: ev.Pass, max: ev.MaxPasses, locales: ev.Pending, counts: map[string]convergence.Event{}})
			continue
		}
		last := openPass(passes)
		if last == nil {
			continue
		}
		switch ev.Type {
		case convergence.EventLocaleStart, convergence.EventUnitProgress, convergence.EventLocaleDone:
			last.count(ev)
		case convergence.EventPassDone:
			last.ended = true
		}
	}
	return passes
}

// openPass returns the pass that has no end, or nil.
func openPass(passes []*runPass) *runPass {
	if len(passes) == 0 || passes[len(passes)-1].ended {
		return nil
	}
	return passes[len(passes)-1]
}

// adoptJobs takes over the jobs of the passes a run had on another server. It
// waits for the ones of the open pass, so that pass ends with all they drafted
// and the next one queues jobs only for what is left. What all of them drafted
// is recorded as work of the run, which gets its review tasks and its delivery
// at the end.
func (o *convergenceOrchestrator) adoptJobs(ctx context.Context, run *bstore.ConvergenceRun, passes []*runPass, vw *viewWork, emit *convergence.Emitter) {
	s := o.server
	if len(passes) == 0 || s.JobStore == nil || s.ContentStore == nil {
		return
	}
	proj, err := s.ContentStore.GetProject(ctx, run.ProjectID)
	if err == nil {
		if open := openPass(passes); open != nil {
			err = o.awaitPass(ctx, proj, run, open, emit)
		}
	}
	if err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "convergence: waiting for the jobs of a run from another server failed", "run", run.ID, "error", err)
	}

	ctx = context.WithoutCancel(ctx)
	overlay, err := jobs.DraftsNothing(ctx, s.ContentStore, run.ProjectID, runStream(run.Stream))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the stream of a run failed", "run", run.ID, "error", err)
	}
	tokens := 0
	for _, pass := range passes {
		for _, locale := range pass.locales {
			list, err := s.JobStore.ListJobsByPushID(ctx, passJobs(run.ID, pass.number, locale))
			if err != nil {
				slog.WarnContext(ctx, "convergence: reading the jobs of a run from another server failed", "run", run.ID, "error", err)
				continue
			}
			var drafted []string
			for _, j := range list {
				tokens += j.TokensUsed
				if j.ViaMemory+j.ViaAI > 0 && !overlay && !j.RecycleOnly {
					drafted = append(drafted, j.ItemName)
				}
			}
			if len(drafted) > 0 {
				vw.recordDrafted(locale, drafted)
				vw.recordWrote()
			}
		}
	}
	o.addRunTokens(run.ID, tokens)
}

// awaitPass waits until no job of an open pass is left to run, and emits their
// progress. When ctx ends it takes back the ones that never started.
func (o *convergenceOrchestrator) awaitPass(ctx context.Context, proj *platstore.Project, run *bstore.ConvergenceRun, open *runPass, emit *convergence.Emitter) error {
	defer func() {
		if ctx.Err() != nil {
			for _, locale := range open.locales {
				o.holdUnstartedJobs(ctx, passJobs(run.ID, open.number, locale))
			}
		}
	}()
	progress := map[string]*localeProgress{}
	for _, locale := range open.locales {
		progress[locale] = &localeProgress{emit: emit, pass: open.number, locale: locale, count: func(ctx context.Context) (int, error) {
			return o.localeTranslatedBlocks(ctx, proj, run.Stream, locale)
		}}
	}
	for {
		running := false
		for _, locale := range open.locales {
			list, err := o.server.JobStore.ListJobsByPushID(ctx, passJobs(run.ID, open.number, locale))
			if err != nil {
				return fmt.Errorf("poll jobs: %w", err)
			}
			if len(list) == 0 {
				continue
			}
			split := progress[locale].update(ctx, list)
			open.count(convergence.Event{
				Locale: locale, Done: split.Done, ViaMemory: split.ViaMemory, ViaAI: split.ViaAI, ViaDraft: split.ViaDraft,
			})
			running = running || slices.ContainsFunc(list, func(j *jobs.TranslationJob) bool {
				return j.Status != jobs.StatusCompleted && j.Status != jobs.StatusFailed
			})
		}
		if !running {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(convergePollInterval):
		}
	}
}

// endPass ends the pass that another server left open, with what a derivation
// finds now. A translated text that no job of the pass counts is a stored one.
func (o *convergenceOrchestrator) endPass(ctx context.Context, run *bstore.ConvergenceRun, open *runPass, state convergence.PassState, emit *convergence.Emitter) {
	done := convergence.Event{
		Type: convergence.EventPassDone, Stage: convergence.StageChecks, Pass: open.number, MaxPasses: open.max,
		Produced: state.Produced, WaitingForReview: state.WaitingForReview,
		FailingChecks: state.FailingChecks, FailingByLocale: state.FailingByLocale, Pending: state.Pending,
	}
	for _, locale := range open.locales {
		last := open.counts[locale]
		units := cmp.Or(state.UnitTotals[locale], last.Units)
		if units == 0 {
			continue
		}
		translated := units
		if slices.Contains(state.Pending, locale) {
			translated = o.translatedNow(ctx, run, locale, last.Done)
		}
		split := passSplit(translated, last.ViaMemory, last.ViaAI)
		emit.Emit(convergence.Event{
			Type: convergence.EventLocaleDone, Pass: open.number, Locale: locale, Units: units,
			Done: split.Done, ViaMemory: split.ViaMemory, ViaAI: split.ViaAI, ViaDraft: split.ViaDraft,
		})
		done.ViaMemory += split.ViaMemory
		done.ViaAI += split.ViaAI
		done.ViaDraft += split.ViaDraft
	}
	emit.Emit(done)
	open.ended = true
}

// translatedNow returns how many texts of the run have a translation into
// locale, or counted when they cannot be read.
func (o *convergenceOrchestrator) translatedNow(ctx context.Context, run *bstore.ConvergenceRun, locale string, counted int) int {
	if o.server.ContentStore == nil {
		return counted
	}
	proj, err := o.server.ContentStore.GetProject(ctx, run.ProjectID)
	if err != nil {
		return counted
	}
	translated, err := o.localeTranslatedBlocks(ctx, proj, run.Stream, locale)
	if err != nil {
		return counted
	}
	return translated
}

package jobs

import (
	"context"
	"fmt"
	"log/slog"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// DraftWorkStore counts the drafts of an item and language that left it
// owing work, in the needs-work set of server convergence (#4398).
// *bstore.ConvergenceRunStore implements it.
type DraftWorkStore interface {
	ReadDraftScope(ctx context.Context, projectID, stream, item, locale string) (bstore.DraftScope, error)
	RecordDraftAttempt(ctx context.Context, projectID, stream, item, locale string, sourceGeneration int64, stillOwed bool) (string, error)
	LeaveForPerson(ctx context.Context, projectID, stream, item, locale string, sourceGeneration int64) (bool, error)
}

// draftAttempt is one draft job's attempt at its item and language. A draft
// job that has units to draft reads the scope's row first: an item and
// language that needs a person is not drafted, and the count of the drafts
// before this one belongs to the source generation read here. When the job
// ends it records whether the item still owes work (finish).
type draftAttempt struct {
	deps        *WorkerDeps
	job         *TranslationJob
	stream      string
	scope       bstore.DraftScope
	counted     bool
	needsPerson bool
}

// readDraftScope reads the row of a draft job's item and language before the
// job picks the units it owes: whether a recheck failed there, and the
// attempts so far. A re-draft is a person's request and reads none. A row
// that cannot be read reads as none, which counts nothing and stops nothing.
func readDraftScope(ctx context.Context, deps *WorkerDeps, job *TranslationJob, stream string) (bstore.DraftScope, bool) {
	if deps.DraftWork == nil || !isDraftJob(job) {
		return bstore.DraftScope{}, false
	}
	scope, err := deps.DraftWork.ReadDraftScope(ctx, job.ProjectID, stream, job.ItemName, job.TargetLocale)
	if err != nil {
		slog.WarnContext(ctx, "reading the item's draft attempts failed; drafting without counting",
			"job_id", job.ID, "error", err)
		return bstore.DraftScope{}, false
	}
	return scope, true
}

// beginDraftAttempt starts the job's attempt over the scope it read
// (readDraftScope). Only a draft job with units to draft is an attempt: a
// job with nothing owed drafts nothing.
func beginDraftAttempt(deps *WorkerDeps, job *TranslationJob, stream string, scope bstore.DraftScope, scoped bool, owed int) *draftAttempt {
	a := &draftAttempt{deps: deps, job: job, stream: stream}
	if !scoped || owed == 0 {
		return a
	}
	a.scope = scope
	a.counted = true
	a.needsPerson = scope.State == bstore.WorkNeedsPerson
	return a
}

// finish records the attempt: stillOwed says units the job drafted are owed
// a draft still, because the model's reply was refused or repeated wording a
// reviewer had rejected. recheck says what the job's redrafts of targets a
// recheck found failing did: one that fails the same checks again leaves the
// item for a person at once, since a model drafting it again against the
// same source and checks would repeat the attempt.
func (a *draftAttempt) finish(ctx context.Context, stillOwed bool, recheck *recheckDrafts) {
	if !a.counted || a.needsPerson {
		return
	}
	if a.scope.CheckFailed && recheck.failedAgain > 0 {
		moved, err := a.deps.DraftWork.LeaveForPerson(ctx, a.job.ProjectID, a.stream, a.job.ItemName,
			a.job.TargetLocale, a.scope.SourceGeneration)
		if err != nil {
			slog.WarnContext(ctx, "leaving the item for a person failed", "job_id", a.job.ID, "error", err)
			return
		}
		if moved {
			emitLog(a.deps, a.job.StepID, "warn",
				fmt.Sprintf("%d translations in this file were drafted again after a recheck and still fail %s, so the file is left for a person to translate in this language. A change to its source, or a translation written by a person, returns it to the loop.", recheck.failedAgain, recheck.failedCheck),
				map[string]string{"item": a.job.ItemName, "locale": a.job.TargetLocale, "check": recheck.failedCheck})
			return
		}
	}
	state, err := a.deps.DraftWork.RecordDraftAttempt(ctx, a.job.ProjectID, a.stream, a.job.ItemName,
		a.job.TargetLocale, a.scope.SourceGeneration, stillOwed)
	if err != nil {
		slog.WarnContext(ctx, "recording the item's draft attempt failed", "job_id", a.job.ID, "error", err)
		return
	}
	if state == bstore.WorkNeedsPerson {
		emitLog(a.deps, a.job.StepID, "warn",
			fmt.Sprintf("This file's drafts in this language left work owed %d times against the same source, so it is left for a person to translate. A change to its source, or a translation written by a person, returns it to the loop.", bstore.MaxDraftAttempts),
			map[string]string{"item": a.job.ItemName, "locale": a.job.TargetLocale})
	}
}

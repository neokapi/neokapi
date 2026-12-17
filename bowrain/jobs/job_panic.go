package jobs

import (
	"context"
	"errors"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/panics"
)

// jobPanicError is the failure of work that panicked, in words for the person
// who reads the job. The panic's value and stack are in the log and the error
// tracker, under the job's id.
type jobPanicError struct{ ref string }

func (e *jobPanicError) Error() string {
	msg := "The job stopped on an internal error. If starting it again does not help, contact support"
	if e.ref == "" {
		return msg + "."
	}
	return msg + " and quote " + e.ref + "."
}

// panicked reports whether err is the failure of work that panicked.
func panicked(err error) bool {
	_, ok := errors.AsType[*jobPanicError](err)
	return ok
}

// containWork runs one job's work. Work that panics fails with a
// jobPanicError, which the job's ordinary failure path records: it counts
// against the job's attempts like any failure worth another try
// (isTransientError). The context run gets ends with the work, so a
// transaction a panic left open under it is rolled back.
func containWork(ctx context.Context, work string, run func(context.Context) error) error {
	ref, _ := observe.RequestIDFromContext(ctx)
	err := observe.Contain(ctx, work, func() error {
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		return hidePanic(ctx, work, run(runCtx))
	})
	if _, ok := errors.AsType[*panics.Error](err); ok {
		return &jobPanicError{ref: ref}
	}
	return err
}

// hidePanic answers for an error that wraps a panic caught further down, as a
// format reader's does: it reports the panic and returns a jobPanicError in
// its place. Any other error is returned as it is.
func hidePanic(ctx context.Context, work string, err error) error {
	caught, ok := errors.AsType[*panics.Error](err)
	if !ok {
		return err
	}
	observe.ReportPanic(ctx, work, caught)
	ref, _ := observe.RequestIDFromContext(ctx)
	return &jobPanicError{ref: ref}
}

// containHandler runs the handler of a claimed job whose failure path does not
// retry, or that can panic outside it. A panic spends one of the job's
// attempts: the job is queued again while it has any left, and is failed after
// the last one.
func containHandler(ctx context.Context, deps *WorkerDeps, job *TranslationJob, epoch int64, run func(context.Context) error) error {
	err := containWork(ctx, job.Kind(), run)
	if !panicked(err) {
		return err
	}
	if _, ok := errors.AsType[*transientError](err); ok {
		return err // the handler has queued the job again
	}
	// A handler that has already failed the job leaves nothing in processing,
	// and this changes nothing.
	retry, rerr := deps.JobStore.RetryOrFail(ctx, job.ID, epoch, deps.maxJobAttempts(), err.Error())
	if rerr != nil {
		slog.WarnContext(ctx, "retry bookkeeping after a panic failed", "job_id", job.ID, "error", rerr)
	}
	if retry {
		return &transientError{err: err}
	}
	return err
}

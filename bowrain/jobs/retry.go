package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/resilience"
)

// QuotaSkipPrefix starts the error recorded on a job stopped because another
// job in its batch found the AI provider's quota exhausted. The original
// provider message follows, and the row carries the refused job's class and
// quota flag.
const QuotaSkipPrefix = "skipped: the AI provider's quota is exhausted"

// refusalSkipPrefix starts the error recorded on a job stopped because the
// platform's AI service, or the workspace's own provider, refused another job
// in its batch.
const refusalSkipPrefix = "skipped: the AI service rejected another job in this batch"

// skipPrefix starts the error of every job stopped for another job's refusal.
const skipPrefix = "skipped:"

// skippedInBatch is a job's stop before its AI step because another job of
// its push was refused for a reason every job of the push would meet: the
// platform's AI service, or a provider quota that is exhausted. The job has
// recycled what content memory holds; it ends failed with reason and class,
// as the refused job's batch is, and calls no provider.
type skippedInBatch struct {
	reason string
	class  resilience.FailureClass
	quota  bool
}

func (s *skippedInBatch) Error() string { return s.reason }

// errSkippedInBatch is what processJobWithDeps returns for a job it stopped
// for another job's refusal. The row is failed and its class written; the
// loop acknowledges the message and announces nothing.
var errSkippedInBatch = errors.New("stopped before drafting: another job of the batch was refused")

// refusedInBatch returns the stop for job when another job of its push has
// failed on an AI account: the platform's AI service, the workspace's own
// provider (whose run holds its work on the refusal), or an exhausted
// provider quota. It returns nil otherwise. A push is one request's batch, and a job that joins a newer
// request takes that request's push, so a refusal stops only the jobs queued
// with it. A list that fails stops nothing: the job's own call meets the
// refusal if it is still there.
func refusedInBatch(ctx context.Context, store JobStore, job *TranslationJob) *skippedInBatch {
	if job.PushID == "" {
		return nil
	}
	siblings, err := store.ListJobsByPushID(ctx, job.PushID)
	if err != nil {
		slog.WarnContext(ctx, "batch refusal check: list push jobs failed", "push_id", job.PushID, "error", err)
		return nil
	}
	var skipped *TranslationJob
	for _, sib := range siblings {
		if sib.ID == job.ID || sib.Status != StatusFailed {
			continue
		}
		// The recorded flag is the provider's typed quota. The text still
		// stops the batch for a quota only its message names, such as
		// Bedrock's tokens-per-day limit, which it sends as a throttle; it
		// decides no class and no flag.
		quota := sib.ErrorQuota || resilience.IsQuotaExhausted(errors.New(sib.Error))
		switch resilience.FailureClass(sib.ErrorClass) {
		case resilience.FailurePlatformAI, resilience.FailureWorkspaceAI:
		default:
			if !quota {
				continue
			}
		}
		if strings.HasPrefix(sib.Error, skipPrefix) {
			// Another stopped job: its reason names the refusal already.
			skipped = sib
			continue
		}
		prefix := refusalSkipPrefix
		if quota {
			prefix = QuotaSkipPrefix
		}
		return &skippedInBatch{reason: prefix + " (" + sib.Error + ")", class: resilience.FailureClass(sib.ErrorClass), quota: sib.ErrorQuota}
	}
	if skipped != nil {
		return &skippedInBatch{reason: skipped.Error, class: resilience.FailureClass(skipped.ErrorClass), quota: skipped.ErrorQuota}
	}
	return nil
}

// stopSkippedInBatch ends job, stopped for another job's refusal, as failed
// with the refusal's reason and class, under the job's lease. The class is
// written first, as for every failure, so whoever reads the failure reads its
// class too.
func stopSkippedInBatch(ctx context.Context, deps *WorkerDeps, job *TranslationJob, epoch int64, skip *skippedInBatch) error {
	if err := deps.JobStore.SetErrorClass(ctx, job.ID, string(skip.class), skip.quota); err != nil {
		slog.WarnContext(ctx, "recording the failure's class failed", "job_id", job.ID, "error", err)
	}
	owner, err := deps.JobStore.FailJob(ctx, job.ID, epoch, skip.reason)
	if err != nil {
		return fmt.Errorf("stop a skipped job: %w", err)
	}
	if !owner {
		slog.InfoContext(ctx, "job lease lost; leaving fresh owner's run untouched", "job_id", job.ID)
		return nil
	}
	emitLog(deps, job.StepID, "warn",
		"Stopped before drafting, because another file of this batch was rejected: "+skip.reason,
		map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
	return errSkippedInBatch
}

// defaultMaxJobAttempts bounds how many times a translation job is retried on
// transient failures before it is marked failed. It is aligned with the queue
// redelivery cap (the SQS redrive policy's sqsMaxReceiveCount) so the in-flight
// NAK retry and the DB attempt budget agree on the same ceiling.
const defaultMaxJobAttempts = sqsMaxReceiveCount

// defaultMaxJobDeferrals limits waiting for unavailable dependencies separately
// from retry attempts. At a 30-second breaker cooldown, the limit allows roughly
// an hour of deferrals before failing the job.
const defaultMaxJobDeferrals = 120

// transientError marks a job failure the worker should NAK so the message
// broker redelivers it. The job row has been reset to 'queued' (see
// JobStore.RetryOrFail) so the redelivery can re-claim it. ACKing a transient
// failure would strand a job that would have succeeded on retry.
type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// deferredError marks a job parked because a dependency's circuit was open —
// the call was never attempted. The worker re-enqueues it after retryAfter
// rather than immediately, so the redelivery lands when the breaker is ready to
// probe instead of hammering a queue with work that cannot run yet.
//
// It is distinct from transientError precisely because the two have different
// costs: a transient failure spends an attempt, a deferral does not.
type deferredError struct {
	err        error
	dependency string
	retryAfter time.Duration
}

func (e *deferredError) Error() string { return e.err.Error() }
func (e *deferredError) Unwrap() error { return e.err }

// isTransientError reports whether err is a retryable upstream failure — a
// provider 5xx / 429 / 529, a request timeout, or a transport-level network
// error — as opposed to a permanent error (4xx auth/validation, missing
// project, malformed config) that would fail identically on redelivery.
//
// It delegates to the platform's single classifier so the worker's retry
// verdict and the circuit breaker's failure count can never disagree about
// what "the upstream is in trouble" means.
//
// Work that panicked is tried again too, within the same attempt limit: a
// panic can depend on what else was running. So is a translation whose
// governing context could not be read (ContextUnreadError), and work whose
// workspace's own AI provider could not be read (ProviderUnreadError). A part that can
// never be read, such as a stored voice profile that does not decode, ends with
// the last attempt.
func isTransientError(err error) bool {
	if _, ok := errors.AsType[*ProviderUnreadError](err); ok {
		return true
	}
	return panicked(err) || ContextUnread(err) != nil || resilience.IsUpstreamFailure(err)
}

// contextReadRetryDelay is how long a job whose governing context, or whose
// workspace's own AI provider, could not be read waits before its next attempt.
// The usual cause is a database that does not answer for a moment, which attempts
// made one straight after the other all meet.
const contextReadRetryDelay = 20 * time.Second

// retryDelay is how long a job that failed with err waits before it is
// delivered again. An AI call has waited between its own tries already
// (resilience), so its job is delivered at once.
func retryDelay(err error) time.Duration {
	if _, ok := errors.AsType[*ProviderUnreadError](err); ok || ContextUnread(err) != nil {
		return contextReadRetryDelay
	}
	return 0
}

// deferralFor returns the deferral describing err when it is an open-circuit
// rejection, or nil when the job should be handled by the ordinary retry path.
func deferralFor(err error) *deferredError {
	u, ok := resilience.AsUnavailable(err)
	if !ok {
		return nil
	}
	return &deferredError{err: err, dependency: u.Dependency, retryAfter: u.RetryAfter}
}

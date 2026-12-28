package jobs

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/core/id"
)

// The publisher of flow.failed (AD-013). The notification dispatcher and the
// activity recorder both handle the event; without it a failed job is a row
// with status='failed' that only a reader of the row sees.
//
// It publishes once per terminal failure: the worker loop calls it after
// ruling out retry and deferral, so a job that will be tried again says
// nothing.
//
// The event carries workspace_slug as well as the workspace id. The activity
// recorder and the notification preferences key on the slug.

// jobFailureSummaryLimit bounds the error text that travels on the bus. Provider
// errors can carry an entire response body; the summons puts this line in a
// notification and an email subject line, and a paragraph of JSON there helps
// nobody. The full text stays on the job row.
const jobFailureSummaryLimit = 240

// failureSummary reduces an error to the single line a human reads first:
// collapsed whitespace, truncated at jobFailureSummaryLimit.
func failureSummary(msg string) string {
	s := strings.Join(strings.Fields(msg), " ")
	if len(s) <= jobFailureSummaryLimit {
		return s
	}
	// Cut on a rune boundary, so a truncated multi-byte error message does
	// not arrive as replacement characters.
	cut := jobFailureSummaryLimit
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// publishJobFailed announces one terminally failed translation-queue job.
//
// It is a no-op without a bus, which is the normal state of a worker deployed
// without Redis: the failure is still recorded on the row and logged, and
// nobody is summoned. Publishing is synchronous but cheap, and the caller is on its
// way to ACKing a dead message either way.
func publishJobFailed(bus platev.EventBus, job *TranslationJob, cause string) {
	if bus == nil || job == nil {
		return
	}
	data := map[string]string{
		"workspace_slug": job.WorkspaceSlug,
		"workspace_id":   job.WorkspaceID,
		"job_id":         job.ID,
		"job_kind":       job.Kind(),
		"error":          failureSummary(cause),
	}
	// The optional fields are omitted rather than sent empty, so a consumer can
	// test presence instead of testing for "".
	putIfSet(data, "item", job.ItemName)
	putIfSet(data, "target_locale", job.TargetLocale)
	putIfSet(data, "stream", job.Stream)
	putIfSet(data, "push_id", job.PushID)
	putIfSet(data, "step_id", job.StepID)
	putIfSet(data, "initiator", job.CreatedBy)
	// Always present, empty for the work's own failure: the class was
	// recorded, and a consumer must not re-derive it from the text.
	data["error_class"] = job.ErrorClass
	// Always present too: whether the refusal was a provider's used-up quota.
	data["error_quota"] = strconv.FormatBool(job.ErrorQuota)

	bus.Publish(platev.Event{
		ID:        id.New(),
		Type:      platev.EventFlowFailed,
		Source:    job.Kind() + "-worker",
		ProjectID: job.ProjectID,
		// A job is workspace-scoped as well as project-scoped: the summons
		// resolves recipients from the workspace, not the project.
		WorkspaceID: job.WorkspaceID,
		// The actor is the person whose request this work serves. It is empty
		// for platform-started jobs, which the summons reads as "tell the
		// workspace's owners".
		Actor:     job.CreatedBy,
		Timestamp: time.Now().UTC(),
		Data:      data,
	})
}

// publishExtractionJobFailed announces one terminally failed extraction job.
//
// Extraction runs on its own queue with its own row shape and no retry budget:
// the first failure is the only failure, so the emitter sits directly at the
// point that writes the status.
//
// The extraction row carries the workspace slug and no workspace id, so the
// event carries the slug alone and the summons resolves the id from it.
//
// For a failure of the workspace's own AI provider the event contains its class,
// as it does for a draft (publishJobFailed). The text alone reads as a failure
// of the platform's provider, which nobody in the workspace is told of.
func publishExtractionJobFailed(bus platev.EventBus, job *ExtractionJob, cause error) {
	if bus == nil || job == nil {
		return
	}
	data := map[string]string{
		"workspace_slug": job.WorkspaceSlug,
		"job_id":         job.ID,
		"job_kind":       "extraction",
		"error":          failureSummary(cause.Error()),
	}
	if class, own := ownProviderClass(cause); own {
		data["error_class"] = string(class)
		data["error_quota"] = strconv.FormatBool(resilience.IsProviderQuota(cause))
	}
	putIfSet(data, "item", job.ItemName)
	putIfSet(data, "target_locale", job.Locale)
	putIfSet(data, "push_id", job.PushID)
	putIfSet(data, "step_id", job.StepID)

	bus.Publish(platev.Event{
		ID:        id.New(),
		Type:      platev.EventFlowFailed,
		Source:    "extraction-worker",
		ProjectID: job.ProjectID,
		Timestamp: time.Now().UTC(),
		Data:      data,
	})
}

// announceJobFailure publishes flow.failed for a job the worker loop has just
// given up on, when the row agrees that it is failed.
//
// The loop's failure branch is reached by more than terminal failure: a claim
// that errored, a job row that would not load, a stale worker whose write was
// refused all arrive here with an error and a row that is still 'processing' or
// already owned by somebody else. Re-reading the row tells those apart, and it
// gives the event the job's fields: the loop holds only an id and an error.
func announceJobFailure(ctx context.Context, deps *WorkerDeps, jobID string, cause error) {
	if deps == nil || deps.EventBus == nil || deps.JobStore == nil {
		return
	}
	job, err := deps.JobStore.GetJob(ctx, jobID)
	if err != nil || job == nil {
		slog.WarnContext(ctx, "job failed but could not be re-read; nobody will be told",
			"job_id", jobID, "error", err)
		return
	}
	if job.Status != StatusFailed {
		// Not this worker's failure to announce: the row is still running, or a
		// fresh owner has it. Saying "failed" here would summon a reviewer to a
		// job that is about to succeed.
		return
	}
	if resilience.FailureClass(job.ErrorClass) == resilience.FailurePlatformAI {
		// The platform's AI service refused it, which is no failure of the
		// work and nothing the workspace can act on. A run that met it
		// pauses and resumes on its own; an operator is alerted once for the
		// outage. Announcing it would tell the customer about our account.
		slog.InfoContext(ctx, "job failed on the platform's AI outage; not announced",
			"job_id", jobID)
		return
	}
	if resilience.FailureClass(job.ErrorClass) == resilience.FailureNeedsCredits {
		// The workspace ran out of credits. Its run holds the rest of the
		// work and resumes when credits are added, and the workspace's owner
		// is told once that the credits are spent (billing's notifier).
		slog.InfoContext(ctx, "job stopped: the workspace is out of credits; not announced",
			"job_id", jobID)
		return
	}
	if resilience.FailureClass(job.ErrorClass) == resilience.FailureReadOnly {
		// The owner was told when the trial or the subscription ended.
		slog.InfoContext(ctx, "job stopped: the workspace is read-only; not announced",
			"job_id", jobID)
		return
	}
	if job.IsProjectCheck() && job.CreatedBy == "" {
		// Nobody asked for this check and nobody can act on it: the findings
		// stay the ones counted before, and a later change starts it again.
		slog.WarnContext(ctx, "the check of a project's source texts failed; not announced",
			"job_id", jobID, "project", job.ProjectID, "error", job.Error)
		return
	}
	msg := job.Error
	if msg == "" && cause != nil {
		msg = cause.Error()
	}
	publishJobFailed(deps.EventBus, job, msg)
}

func putIfSet(m map[string]string, key, value string) {
	if value != "" {
		m[key] = value
	}
}

package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Draft jobs and their scope.
//
// A draft job translates one item of a project's stream into one language
// (TranslationJob with no RedraftBlock and an item name that is a file's). It
// reads the item's blocks when it runs and drafts only what the language
// still owes, so one queued job covers every request made while it waits:
//
//   - A project, stream, item and language have at most one queued draft job.
//     A new request joins the queued job, and the newest request's push, run,
//     step, provider and model win (QueueDraftJob).
//   - Two draft jobs of one scope never translate at once. A claim waits while
//     another job of the scope is processing (ClaimJob), and the worker of that
//     job enqueues the waiting one when it ends. By then the work it would
//     have done is done, and it sends nothing to the AI service for it.
//   - A job sent back to the queue (a retry, a deferral, the stale sweep) while
//     a newer job of its scope is queued is closed as superseded instead.
//   - A job queued for a convergence run that has ended does not run
//     (RunEnded): the run's next pass, or the next run, queues its own.

// supersededDraft is the error a draft job is closed with when a queued job of
// the same scope covers it.
const supersededDraft = "superseded by a queued job for the same item and language"

// runEndedSkip is the error a job is closed with when its run ended before the
// job ran. The skipped: prefix marks it as never started
// (DeleteUnstartedPushJobs).
const runEndedSkip = "skipped: the convergence run that queued it has ended"

// draftJob is the SQL condition that a translation_jobs row is a draft job.
var draftJob = `(translation_jobs.redraft_block = '' AND translation_jobs.item_name NOT IN ('` +
	strings.Join([]string{SyncPushItemName, ForgeIngestItemName, ModelSweepItemName, ProjectCheckItemName}, "', '") + `'))`

// draftSiblingIn is the SQL condition that another draft job of the row's
// scope is in status.
func draftSiblingIn(status string) string {
	return `EXISTS (SELECT 1 FROM translation_jobs q
		WHERE q.project_id = translation_jobs.project_id
		  AND q.item_name = translation_jobs.item_name
		  AND q.target_locale = translation_jobs.target_locale
		  AND COALESCE(NULLIF(q.stream, ''), 'main') = COALESCE(NULLIF(translation_jobs.stream, ''), 'main')
		  AND q.redraft_block = ''
		  AND q.status = '` + status + `' AND q.id <> translation_jobs.id)`
}

// draftScopeLock is the advisory lock key of a draft job's scope, held while
// the job is queued, so two requests at once leave one queued job.
func draftScopeLock(job *TranslationJob) string {
	stream := job.Stream
	if stream == "" {
		stream = "main"
	}
	return "translation-draft\x1f" + job.ProjectID + "\x1f" + stream + "\x1f" + job.ItemName + "\x1f" + job.TargetLocale
}

func (s *jobStore) QueueDraftJob(ctx context.Context, job *TranslationJob) (bool, error) {
	if job.RedraftBlock != "" {
		return false, errors.New("queue draft job: a re-draft is not a draft job")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("queue draft job: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, draftScopeLock(job)); err != nil {
		return false, fmt.Errorf("queue draft job: lock its scope: %w", err)
	}
	var joinedID string
	err = tx.QueryRowContext(ctx,
		`UPDATE translation_jobs
		 SET push_id = $5, run_id = $6, step_id = $7, provider_config_id = $8, model = $9,
		     workspace_slug = $10, workspace_id = $11, created_by = $12, updated_at = NOW()
		 WHERE id = (SELECT id FROM translation_jobs
		             WHERE project_id = $1 AND item_name = $3 AND target_locale = $4
		               AND COALESCE(NULLIF(stream, ''), 'main') = $2
		               AND redraft_block = '' AND status = 'queued'
		             ORDER BY created_at DESC LIMIT 1)
		 RETURNING id`,
		job.ProjectID, streamOrMain(job.Stream), job.ItemName, job.TargetLocale,
		job.PushID, job.RunID, job.StepID, job.ProviderConfigID, job.Model,
		job.WorkspaceSlug, job.WorkspaceID, job.CreatedBy).Scan(&joinedID)
	switch {
	case err == nil:
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("queue draft job: %w", err)
		}
		job.ID = joinedID
		job.Status = StatusQueued
		return true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, fmt.Errorf("queue draft job: join the queued one: %w", err)
	}
	if err := insertJob(ctx, tx, job); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("queue draft job: %w", err)
	}
	return false, nil
}

func (s *jobStore) QueuedDraftSiblings(ctx context.Context, job *TranslationJob) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM translation_jobs
		 WHERE project_id = $1 AND item_name = $3 AND target_locale = $4
		   AND COALESCE(NULLIF(stream, ''), 'main') = $2
		   AND redraft_block = '' AND status = 'queued' AND id <> $5
		 ORDER BY created_at LIMIT 10`,
		job.ProjectID, streamOrMain(job.Stream), job.ItemName, job.TargetLocale, job.ID)
	if err != nil {
		return nil, fmt.Errorf("queued draft siblings: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RunEnded reads the run's state from convergence_runs, in the same database.
// A run deleted by retention has ended.
func (s *jobStore) RunEnded(ctx context.Context, runID string) (bool, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT state FROM convergence_runs WHERE id = $1`, runID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read run state: %w", err)
	}
	return state != "running", nil
}

func streamOrMain(stream string) string {
	if stream == "" {
		return "main"
	}
	return stream
}

// isDraftJob reports whether the job is a draft job, as draftJob says in SQL.
func isDraftJob(job *TranslationJob) bool {
	if job.RedraftBlock != "" {
		return false
	}
	switch job.ItemName {
	case SyncPushItemName, ForgeIngestItemName, ModelSweepItemName, ProjectCheckItemName:
		return false
	}
	return true
}

// enqueueQueuedDraftSiblings enqueues the draft jobs of the job's scope that
// waited while it ran: a claim refuses them while it is processing.
func enqueueQueuedDraftSiblings(ctx context.Context, deps *WorkerDeps, job *TranslationJob) {
	if deps.Queue == nil || !isDraftJob(job) {
		return
	}
	ids, err := deps.JobStore.QueuedDraftSiblings(ctx, job)
	if err != nil {
		slog.WarnContext(ctx, "reading the jobs waiting on this item failed", "job_id", job.ID, "error", err)
		return
	}
	for _, id := range ids {
		if err := deps.Queue.Enqueue(ctx, id); err != nil {
			slog.WarnContext(ctx, "enqueueing a job that waited on this item failed; the sweeper will", "job_id", id, "error", err)
		}
	}
}

// supersededMeanwhile reports whether a job sent back to the queue was closed
// as superseded instead (RetryOrFail, DeferJob).
func supersededMeanwhile(ctx context.Context, deps *WorkerDeps, jobID string) bool {
	j, err := deps.JobStore.GetJob(ctx, jobID)
	return err == nil && j.Status == StatusCompleted && j.Error == supersededDraft
}

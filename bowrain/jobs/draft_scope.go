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
// A draft job drafts what one language still owes for one item of a stream,
// read when it runs, so one queued job covers every request meanwhile:
//
//   - A scope (project, stream, item, language) has at most one queued draft
//     job. A new request joins it, and the newest request's push, step,
//     provider and model win (QueueDraftJob).
//   - Two jobs of one scope never translate at once: a claim waits while
//     another of the scope is processing (ClaimJob).
//   - A job sent back to the queue while a newer job of its scope is queued
//     is closed.

// supersededDraft is the error a draft job is closed with when a queued job of
// the same scope covers it.
const supersededDraft = "superseded by a queued job for the same item and language"

// draftJob is the SQL condition that a translation_jobs row is a draft job.
var draftJob = `(translation_jobs.redraft_block = '' AND translation_jobs.item_name NOT IN ('` +
	strings.Join([]string{SyncPushItemName, ForgeIngestItemName, ModelSweepItemName, ProjectCheckItemName}, "', '") + `'))`

// draftSiblingIn is the SQL condition that another draft job of the row's
// scope is in status.
func draftSiblingIn(status string) string {
	return `EXISTS (SELECT 1 FROM translation_jobs q WHERE ` + draftSiblingWhere(status) + `)`
}

// draftSiblingWhere is the SQL condition that the translation_jobs row q is
// another draft job of the row's scope, in status.
func draftSiblingWhere(status string) string {
	return `q.project_id = translation_jobs.project_id
		  AND q.item_name = translation_jobs.item_name
		  AND q.target_locale = translation_jobs.target_locale
		  AND COALESCE(NULLIF(q.stream, ''), 'main') = COALESCE(NULLIF(translation_jobs.stream, ''), 'main')
		  AND q.redraft_block = ''
		  AND q.status = '` + status + `' AND q.id <> translation_jobs.id`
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
		 SET push_id = $5, step_id = $6, provider_config_id = $7, model = $8,
		     workspace_slug = $9, workspace_id = $10, created_by = $11, updated_at = NOW()
		 WHERE id = (SELECT id FROM translation_jobs
		             WHERE project_id = $1 AND item_name = $3 AND target_locale = $4
		               AND COALESCE(NULLIF(stream, ''), 'main') = $2
		               AND redraft_block = '' AND status = 'queued'
		             ORDER BY created_at DESC LIMIT 1)
		 RETURNING id`,
		job.ProjectID, streamOrMain(job.Stream), job.ItemName, job.TargetLocale,
		job.PushID, job.StepID, job.ProviderConfigID, job.Model,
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

// QueuedDrafts counts the draft jobs waiting in the queue. The PostgreSQL job
// store implements it.
type QueuedDrafts interface {
	// QueuedDraftCount returns how many draft jobs of the project's stream
	// are queued and not yet started.
	QueuedDraftCount(ctx context.Context, projectID, stream string) (int, error)
}

// QueuedDraftCount implements QueuedDrafts.
func (s *jobStore) QueuedDraftCount(ctx context.Context, projectID, stream string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM translation_jobs
		 WHERE project_id = $1 AND COALESCE(NULLIF(stream, ''), 'main') = $2 AND status = $3 AND `+draftJob,
		projectID, streamOrMain(stream), string(StatusQueued)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count queued draft jobs: %w", err)
	}
	return n, nil
}

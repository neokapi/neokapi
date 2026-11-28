package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// ExtractionJobStore persists extraction job state.
//
// The retry and lease surface mirrors the translation JobStore, method for
// method, so one sweeper implementation recovers every leased job type and an
// extraction that hits a provider 503 is retried rather than stranded in
// 'processing' until the push-completion tracker gives up on it.
type ExtractionJobStore interface {
	CreateExtractionJob(ctx context.Context, job *ExtractionJob) error
	GetExtractionJob(ctx context.Context, id string) (*ExtractionJob, error)
	UpdateExtractionJobStatus(ctx context.Context, id string, status ExtractionJobStatus, errMsg string) error
	UpdateExtractionJobProgress(ctx context.Context, id string, doneBlocks, totalBlocks, itemsCreated int) error
	ListByPushID(ctx context.Context, pushID string) ([]*ExtractionJob, error)
	// ClaimExtractionJob atomically transitions queued → processing and bumps
	// the claim epoch. See JobStore.ClaimJob.
	ClaimExtractionJob(ctx context.Context, id string) (claimed bool, epoch int64, err error)
	// RenewLease refreshes the heartbeat while the caller holds the lease.
	// See JobStore.RenewLease.
	RenewLease(ctx context.Context, id string, epoch int64) (owner bool, err error)
	// RetryOrFail records a transient failure. See JobStore.RetryOrFail.
	RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (retry bool, err error)
	// FailExtractionJob marks the job failed while the caller still holds the
	// lease. See JobStore.FailJob.
	FailExtractionJob(ctx context.Context, id string, epoch int64, errMsg string) (owner bool, err error)
	// CompleteExtractionJob marks the job completed under the same lease guard
	// as FailExtractionJob. A worker whose lease was taken, by the sweeper's
	// re-claim or by a cancellation, must not report success for a run somebody
	// else owns or a person asked to stop. See JobStore.CompleteJob.
	CompleteExtractionJob(ctx context.Context, id string, epoch int64) (owner bool, err error)
	// CancelExtractionJob stops a job a person asked to stop. See
	// JobStore.CancelJob: it applies only to a job still queued or processing,
	// and it bumps claim_epoch, which is what makes the cancellation reach a
	// worker. The running worker's next RenewLease reports !owner and it
	// abandons at the chunk boundary without writing 'completed' back over the
	// cancellation. Returns false when the job was already terminal.
	//
	// The row is left in 'failed' carrying the reason, as a cancelled
	// translation job is: 'failed' is the terminal status the push aggregation
	// and the step-completion tracker already read, so a cancelled extraction
	// closes its step instead of leaving it to time out thirty minutes later.
	CancelExtractionJob(ctx context.Context, id, reason string) (cancelled bool, err error)
	// SweepStaleProcessing recovers jobs abandoned mid-processing. See
	// JobStore.SweepStaleProcessing.
	SweepStaleProcessing(ctx context.Context, olderThan time.Duration, maxAttempts int) (requeued []string, failed int, err error)
	// RevertSweepRequeue rolls back a sweep requeue whose re-enqueue failed.
	// See JobStore.RevertSweepRequeue.
	RevertSweepRequeue(ctx context.Context, id string, staleThreshold time.Duration) error
}

// ExtractionMigrations is the extraction-jobs schema as a single consolidated
// baseline.
//
// LEDGER: every version this subsystem has ever issued, now folded in.
//
//	1  create extraction_jobs table
//	2  extraction jobs baseline (folded 1)
//	3  extraction jobs baseline (folded 1-2) + attempts and lease
//
// The subsystem carries exactly one baseline (migrations/schema_test.go
// enforces it), so a schema change is made by editing the baseline in place and
// bumping its version. Version 4 adds workspace_id, which the credit deduction
// for an extraction's AI is written against; workspace_slug names the same
// workspace but is not the billing identity.
//
// Baseline is version 4, above every number issued, so an existing database
// applies it once and any drift between its schema and its bookkeeping is
// repaired. Retired numbers are never reused; the next migration is version 6.
var ExtractionMigrations = []storage.Migration{
	{
		Version:     4,
		Description: "extraction jobs baseline (folds 1-3) + workspace id",
		SQL: `
			CREATE TABLE IF NOT EXISTS extraction_jobs (
				id             TEXT PRIMARY KEY,
				workspace_slug TEXT NOT NULL,
				workspace_id   TEXT NOT NULL DEFAULT '',
				project_id     TEXT NOT NULL,
				item_name      TEXT NOT NULL,
				locale         TEXT NOT NULL DEFAULT '',
				push_id        TEXT NOT NULL DEFAULT '',
				step_id        TEXT NOT NULL DEFAULT '',
				model          TEXT NOT NULL DEFAULT '',
				status         TEXT NOT NULL DEFAULT 'queued',
				total_blocks   INTEGER NOT NULL DEFAULT 0,
				done_blocks    INTEGER NOT NULL DEFAULT 0,
				items_created  INTEGER NOT NULL DEFAULT 0,

				-- Retry budget, spent on transient upstream failures.
				attempts       INTEGER NOT NULL DEFAULT 0,

				-- The lease generation, bumped on every claim, so a worker that
				-- is swept and re-claimed can tell it no longer owns the job.
				claim_epoch    BIGINT NOT NULL DEFAULT 0,

				error          TEXT NOT NULL DEFAULT '',
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			-- Serves a database that already has extraction_jobs, where the
			-- CREATE above is a no-op.
			ALTER TABLE extraction_jobs ADD COLUMN IF NOT EXISTS attempts INTEGER NOT NULL DEFAULT 0;
			ALTER TABLE extraction_jobs ADD COLUMN IF NOT EXISTS claim_epoch BIGINT NOT NULL DEFAULT 0;
			ALTER TABLE extraction_jobs ADD COLUMN IF NOT EXISTS workspace_id TEXT NOT NULL DEFAULT '';
			CREATE INDEX IF NOT EXISTS idx_extraction_jobs_project ON extraction_jobs(project_id);
			CREATE INDEX IF NOT EXISTS idx_extraction_jobs_status ON extraction_jobs(status);
			CREATE INDEX IF NOT EXISTS idx_extraction_jobs_push_id ON extraction_jobs(push_id);
			-- Partial index over the columns the stale-job sweeper scans.
			CREATE INDEX IF NOT EXISTS idx_extraction_jobs_processing_updated
				ON extraction_jobs(updated_at) WHERE status = 'processing';
		`,
	},
	{
		Version:     5,
		Description: "one held extraction per project, file and locale",
		SQL: `
			-- A file's extraction is held once for each locale while its
			-- workspace is over its AI usage limit. Two triggers at once could
			-- each find none held and each hold one, so the rule is an index.
			-- Rows held twice before the index existed keep their oldest.
			DELETE FROM extraction_jobs a USING extraction_jobs b
			 WHERE a.status = 'held' AND b.status = 'held'
			   AND a.project_id = b.project_id AND a.item_name = b.item_name AND a.locale = b.locale
			   AND (a.created_at, a.id) > (b.created_at, b.id);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_extraction_jobs_held_once
				ON extraction_jobs(project_id, item_name, locale) WHERE status = 'held';
		`,
	},
}

// extractionJobStore implements ExtractionJobStore using PostgreSQL.
type extractionJobStore struct {
	db *storage.PgDB
}

// HeldExtractionStore is the optional capability of an ExtractionJobStore that
// keeps the extractions a workspace's AI usage limit refused, so the work is
// done once the limit allows it.
type HeldExtractionStore interface {
	// HoldExtractionJob records job as held, unless its project already holds
	// one for the same item and locale. It reports whether it recorded one.
	HoldExtractionJob(ctx context.Context, job *ExtractionJob) (held bool, err error)
	// ReleaseHeldExtractionJobs turns every held extraction of the project
	// into a queued job of the given push and step, and returns them. The
	// caller enqueues them.
	ReleaseHeldExtractionJobs(ctx context.Context, projectID, pushID, stepID string) ([]*ExtractionJob, error)
}

var _ HeldExtractionStore = (*extractionJobStore)(nil)

func (s *extractionJobStore) HoldExtractionJob(ctx context.Context, job *ExtractionJob) (bool, error) {
	now := time.Now().UTC()
	job.CreatedAt, job.UpdatedAt = now, now
	job.Status = ExtractionStatusHeld
	job.PushID, job.StepID = "", ""
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO extraction_jobs
			(id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
			 status, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,'','',$7,'held',$8,$8)
		 ON CONFLICT (project_id, item_name, locale) WHERE status = 'held' DO NOTHING`,
		job.ID, job.WorkspaceSlug, job.WorkspaceID, job.ProjectID, job.ItemName, job.Locale,
		job.Model, now)
	if err != nil {
		return false, fmt.Errorf("hold extraction job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *extractionJobStore) ReleaseHeldExtractionJobs(ctx context.Context, projectID, pushID, stepID string) ([]*ExtractionJob, error) {
	// Stamped by this process, as CreateExtractionJob stamps a new job.
	rows, err := s.db.QueryContext(ctx,
		`UPDATE extraction_jobs SET status = $1, push_id = $2, step_id = $3, updated_at = $6
		 WHERE project_id = $4 AND status = $5
		 RETURNING id, item_name`,
		string(ExtractionStatusQueued), pushID, stepID, projectID, string(ExtractionStatusHeld), time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("release held extraction jobs: %w", err)
	}
	defer rows.Close()
	var out []*ExtractionJob
	for rows.Next() {
		j := &ExtractionJob{ProjectID: projectID, PushID: pushID, StepID: stepID, Status: ExtractionStatusQueued}
		if err := rows.Scan(&j.ID, &j.ItemName); err != nil {
			return nil, fmt.Errorf("scan released extraction job: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

var _ HeldExtractionBacklog = (*extractionJobStore)(nil)

// heldWorkspacesLimit bounds one listing of the workspaces that hold
// extractions. A round that finds more reaches the rest on a later tick.
const heldWorkspacesLimit = 1000

func (s *extractionJobStore) HeldExtractionWorkspaces(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT workspace_slug FROM extraction_jobs WHERE status = $1 ORDER BY workspace_slug LIMIT $2`,
		string(ExtractionStatusHeld), heldWorkspacesLimit)
	if err != nil {
		return nil, fmt.Errorf("list workspaces holding extraction jobs: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, fmt.Errorf("scan workspace holding extraction jobs: %w", err)
		}
		out = append(out, slug)
	}
	return out, rows.Err()
}

func (s *extractionJobStore) ReleaseHeldExtractionJobsOfWorkspace(ctx context.Context, workspaceSlug string, limit int) ([]*ExtractionJob, error) {
	// Stamped by this process, as CreateExtractionJob stamps a new job.
	rows, err := s.db.QueryContext(ctx,
		`UPDATE extraction_jobs SET status = $1, updated_at = $5
		 WHERE id IN (
			SELECT id FROM extraction_jobs WHERE workspace_slug = $2 AND status = $3
			ORDER BY created_at, id LIMIT $4)
		   AND status = $3
		 RETURNING id, project_id, item_name`,
		string(ExtractionStatusQueued), workspaceSlug, string(ExtractionStatusHeld), limit, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("release held extraction jobs of workspace: %w", err)
	}
	defer rows.Close()
	var out []*ExtractionJob
	for rows.Next() {
		j := &ExtractionJob{WorkspaceSlug: workspaceSlug, Status: ExtractionStatusQueued}
		if err := rows.Scan(&j.ID, &j.ProjectID, &j.ItemName); err != nil {
			return nil, fmt.Errorf("scan released extraction job: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// NewExtractionJobStore creates a PostgreSQL-backed ExtractionJobStore.
func NewExtractionJobStore(db *storage.PgDB) (ExtractionJobStore, error) {
	if err := storage.MigratePostgresNS(db, "extraction_schema_migrations", ExtractionMigrations); err != nil {
		return nil, fmt.Errorf("migrate extraction schema: %w", err)
	}
	return &extractionJobStore{db: db}, nil
}

func (s *extractionJobStore) CreateExtractionJob(ctx context.Context, job *ExtractionJob) error {
	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = ExtractionStatusQueued
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO extraction_jobs
			(id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
			 status, total_blocks, done_blocks, items_created, error, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		job.ID, job.WorkspaceSlug, job.WorkspaceID, job.ProjectID, job.ItemName, job.Locale,
		job.PushID, job.StepID, job.Model, string(job.Status), job.TotalBlocks,
		job.DoneBlocks, job.ItemsCreated, job.Error, now, now)
	if err != nil {
		return fmt.Errorf("insert extraction job: %w", err)
	}
	return nil
}

func (s *extractionJobStore) GetExtractionJob(ctx context.Context, id string) (*ExtractionJob, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
				status, total_blocks, done_blocks, items_created, error, created_at, updated_at
		 FROM extraction_jobs WHERE id = $1`, id)

	var j ExtractionJob
	var status string
	err := row.Scan(
		&j.ID, &j.WorkspaceSlug, &j.WorkspaceID, &j.ProjectID, &j.ItemName, &j.Locale,
		&j.PushID, &j.StepID, &j.Model, &status, &j.TotalBlocks, &j.DoneBlocks,
		&j.ItemsCreated, &j.Error, &j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan extraction job: %w", err)
	}
	j.Status = ExtractionJobStatus(status)
	return &j, nil
}

func (s *extractionJobStore) UpdateExtractionJobStatus(ctx context.Context, id string, status ExtractionJobStatus, errMsg string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs SET status = $1, error = $2, updated_at = NOW() WHERE id = $3`,
		string(status), errMsg, id)
	if err != nil {
		return fmt.Errorf("update extraction job status: %w", err)
	}
	return nil
}

func (s *extractionJobStore) UpdateExtractionJobProgress(ctx context.Context, id string, doneBlocks, totalBlocks, itemsCreated int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs SET done_blocks = $1, total_blocks = $2, items_created = $3, updated_at = NOW() WHERE id = $4`,
		doneBlocks, totalBlocks, itemsCreated, id)
	if err != nil {
		return fmt.Errorf("update extraction job progress: %w", err)
	}
	return nil
}

func (s *extractionJobStore) ClaimExtractionJob(ctx context.Context, id string) (bool, int64, error) {
	var epoch int64
	err := s.db.QueryRowContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'processing', claim_epoch = claim_epoch + 1, updated_at = NOW()
		 WHERE id = $1 AND status = 'queued'
		 RETURNING claim_epoch`, id).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("claim extraction job: %w", err)
	}
	return true, epoch, nil
}

func (s *extractionJobStore) RenewLease(ctx context.Context, id string, epoch int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs SET updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $2`, id, epoch)
	if err != nil {
		return false, fmt.Errorf("renew extraction lease: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *extractionJobStore) RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (bool, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var requeued bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE extraction_jobs
		 SET attempts = attempts + 1,
		     status = CASE WHEN attempts + 1 < $2 THEN 'queued' ELSE 'failed' END,
		     error  = CASE WHEN attempts + 1 < $2 THEN error ELSE $3 END,
		     updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $4
		 RETURNING status = 'queued'`,
		id, maxAttempts, errMsg, epoch).Scan(&requeued)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("retry-or-fail extraction job: %w", err)
	}
	return requeued, nil
}

func (s *extractionJobStore) FailExtractionJob(ctx context.Context, id string, epoch int64, errMsg string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'failed', error = $1, updated_at = NOW()
		 WHERE id = $2 AND status = 'processing' AND claim_epoch = $3`,
		errMsg, id, epoch)
	if err != nil {
		return false, fmt.Errorf("fail extraction job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *extractionJobStore) CompleteExtractionJob(ctx context.Context, id string, epoch int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'completed', error = '', updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $2`, id, epoch)
	if err != nil {
		return false, fmt.Errorf("complete extraction job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *extractionJobStore) CancelExtractionJob(ctx context.Context, id, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'failed', error = $1, claim_epoch = claim_epoch + 1, updated_at = NOW()
		 WHERE id = $2 AND status IN ('queued', 'processing')`,
		reason, id)
	if err != nil {
		return false, fmt.Errorf("cancel extraction job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *extractionJobStore) SweepStaleProcessing(ctx context.Context, olderThan time.Duration, maxAttempts int) ([]string, int, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	cutoff := time.Now().UTC().Add(-olderThan)

	// A stranded 'queued' row is swept alongside a stalled 'processing' one.
	// Nothing else covers it: an enqueue that failed after the row was written
	// (the create handler's rollback, or the sweep's own re-enqueue) leaves a
	// job nobody will ever deliver. Re-enqueueing one that IS merely waiting is
	// harmless, because ClaimJob admits exactly one worker. Waiting is not an
	// attempt: a queued row is re-enqueued without spending its budget and is
	// never failed here, so a backlog longer than the threshold drains instead
	// of failing jobs that never ran.
	rows, err := s.db.QueryContext(ctx,
		`UPDATE extraction_jobs
		 SET attempts = attempts + CASE WHEN status = 'processing' THEN 1 ELSE 0 END,
		     status = 'queued', updated_at = NOW()
		 WHERE updated_at < $1
		   AND (status = 'queued' OR (status = 'processing' AND attempts + 1 < $2))
		 RETURNING id`,
		cutoff, maxAttempts)
	if err != nil {
		return nil, 0, fmt.Errorf("sweep requeue stale extraction jobs: %w", err)
	}
	var requeued []string
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("scan requeued extraction job id: %w", scanErr)
		}
		requeued = append(requeued, id)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return nil, 0, fmt.Errorf("iterate requeued extraction jobs: %w", rowsErr)
	}
	_ = rows.Close()

	res, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'failed', attempts = attempts + 1,
		     error = 'stalled before completion; exceeded max attempts', updated_at = NOW()
		 WHERE status = 'processing' AND updated_at < $1 AND attempts + 1 >= $2`,
		cutoff, maxAttempts)
	if err != nil {
		return requeued, 0, fmt.Errorf("sweep fail exhausted extraction jobs: %w", err)
	}
	failed, _ := res.RowsAffected()
	return requeued, int(failed), nil
}

func (s *extractionJobStore) RevertSweepRequeue(ctx context.Context, id string, staleThreshold time.Duration) error {
	stale := time.Now().UTC().Add(-staleThreshold - time.Minute)
	_, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'processing', attempts = GREATEST(attempts - 1, 0), updated_at = $2
		 WHERE id = $1 AND status = 'queued'`,
		id, stale)
	if err != nil {
		return fmt.Errorf("revert extraction sweep requeue: %w", err)
	}
	return nil
}

func (s *extractionJobStore) ListByPushID(ctx context.Context, pushID string) ([]*ExtractionJob, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
				status, total_blocks, done_blocks, items_created, error, created_at, updated_at
		 FROM extraction_jobs WHERE push_id = $1 ORDER BY created_at`, pushID)
	if err != nil {
		return nil, fmt.Errorf("list extraction jobs by push: %w", err)
	}
	defer rows.Close()

	var result []*ExtractionJob
	for rows.Next() {
		var j ExtractionJob
		var status string
		if err := rows.Scan(
			&j.ID, &j.WorkspaceSlug, &j.WorkspaceID, &j.ProjectID, &j.ItemName, &j.Locale,
			&j.PushID, &j.StepID, &j.Model, &status, &j.TotalBlocks, &j.DoneBlocks,
			&j.ItemsCreated, &j.Error, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan extraction job: %w", err)
		}
		j.Status = ExtractionJobStatus(status)
		result = append(result, &j)
	}
	return result, rows.Err()
}

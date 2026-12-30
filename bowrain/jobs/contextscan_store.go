package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// ContextScanJobStore persists brand-scan job state (epic 016). The CRUD
// surface mirrors ExtractionJobStore; the claim/lease/retry/sweep methods
// mirror the translation JobStore because brand scans are billed — the
// claim-epoch lease is what keeps a swept-and-retried job from double-billing
// (see JobStore.ClaimJob / RenewLease for the semantics).
type ContextScanJobStore interface {
	CreateContextScanJob(ctx context.Context, job *ContextScanJob) error
	GetContextScanJob(ctx context.Context, id string) (*ContextScanJob, error)
	// ListContextScanJobs returns the scans of the workspace with the id, newest
	// first, capped at limit. A scan carries no project, collection or
	// coordinate, so the workspace is the whole of its scope.
	ListContextScanJobs(ctx context.Context, workspaceID string, limit int) ([]*ContextScanJob, error)
	// UpdateContextScanJobProgress records a progress milestone (0-100) with a
	// short machine-readable message (e.g. "drafting-voice"). Guarded by the
	// claim epoch (status 'processing' AND claim_epoch == epoch) so a stale
	// worker can neither regress the fresh owner's progress nor falsely
	// refresh its heartbeat; a lost-lease write is a silent no-op.
	UpdateContextScanJobProgress(ctx context.Context, id string, epoch int64, progress int, message string) error
	UpdateContextScanJobStatus(ctx context.Context, id string, status ContextScanJobStatus, errMsg string) error
	// FailContextScanJob marks the job failed with errMsg — but only while the
	// caller still holds the lease (status 'processing' AND claim_epoch ==
	// epoch), so a stale worker's permanent error cannot overwrite a fresh
	// owner's completed (already billed) run. Returns owner=false when the
	// lease was lost, in which case nothing was written.
	FailContextScanJob(ctx context.Context, id string, epoch int64, errMsg string) (owner bool, err error)
	// SetContextScanErrorClass records the class of the failure that ends the
	// job, before the write that ends it, while the caller holds the lease.
	SetContextScanErrorClass(ctx context.Context, id string, epoch int64, class string) error
	// AddContextScanTokens records usage after each billed phase while the
	// caller holds the lease, including usage before a later phase fails.
	AddContextScanTokens(ctx context.Context, id string, epoch int64, tokens int) error
	// CompleteContextScanJob atomically persists the result and marks the job
	// completed — but only while the caller still holds the lease (status
	// 'processing' AND claim_epoch == epoch). Returns owner=false when the
	// lease was lost, in which case nothing was written. tokens_used keeps the
	// larger of the accumulated (AddContextScanTokens) and attempt-local totals,
	// so a retried run's earlier billed phases are never erased.
	CompleteContextScanJob(ctx context.Context, id string, epoch int64, result json.RawMessage, tokensUsed int) (owner bool, err error)
	DeleteContextScanJob(ctx context.Context, id string) error
	// ClaimContextScanJob atomically transitions queued → processing and bumps
	// claim_epoch (the lease generation). See JobStore.ClaimJob.
	ClaimContextScanJob(ctx context.Context, id string) (claimed bool, epoch int64, err error)
	// RenewLease refreshes the heartbeat while the caller holds the lease.
	// See JobStore.RenewLease. Shares its name with the translation store so
	// both satisfy the worker's lease-renewal interface.
	RenewLease(ctx context.Context, id string, epoch int64) (owner bool, err error)
	// RetryOrFail records a transient failure. See JobStore.RetryOrFail.
	// Epoch-guarded: a stale worker's transient error must not knock the fresh
	// owner's in-flight run back to 'queued' (spawning a duplicate) or eat its
	// retry budget.
	RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (retry bool, err error)
	// SweepStaleProcessing recovers jobs abandoned mid-processing. See
	// JobStore.SweepStaleProcessing. Shares its name with the translation
	// store so both satisfy the StaleJobSweeper's store interface.
	SweepStaleProcessing(ctx context.Context, olderThan time.Duration, maxAttempts int) (requeued []string, failed int, err error)
	// RevertSweepRequeue rolls back a sweep requeue whose re-enqueue failed.
	// See JobStore.RevertSweepRequeue.
	RevertSweepRequeue(ctx context.Context, id string, staleThreshold time.Duration) error
	// ExpiredContextScanUploads returns the IDs of terminal (completed|failed) jobs
	// older than olderThan whose stored request still carries upload_keys. The
	// grace window is what keeps Regenerate working: a re-run reuses the original
	// upload keys, so the envelopes must outlive the job by the window.
	ExpiredContextScanUploads(ctx context.Context, olderThan time.Duration, limit int) ([]string, error)
	// DeleteContextScanUploads removes upload_keys from the stored request of a job
	// and deletes the envelopes that nothing else uses from files. The rest of the
	// request is preserved. When a file can't be deleted, the job keeps its keys.
	DeleteContextScanUploads(ctx context.Context, id string, files corestorage.BlobStore) (deleted int, err error)
}

// ContextScanMigrations is the context-scan jobs schema as a single consolidated
// baseline.
//
// LEDGER — every version this subsystem has ever issued, now folded in:
//
//	1  create the scan jobs table
//	2  scan jobs baseline (folds 1)
//
// Baseline is version 3 — above every number issued, so an existing database
// applies it once and any drift between its schema and its bookkeeping is
// repaired. Retired numbers are never reused; the next migration is version 6.
var ContextScanMigrations = []storage.Migration{
	{
		Version:     3,
		Description: "context scan jobs baseline (folds 1) + the rename off the former name",
		SQL: `
			-- This subsystem's ledger table was renamed with it, so the baseline
			-- replays against an empty ledger on a database that already has the
			-- jobs table under its former name. The CREATE below would then make
			-- a second, empty table and strand every existing row beside it,
			-- which is exactly how a rename that reached only the CREATE took
			-- production down (auth v10). So the rename runs first, guarded,
			-- and the CREATE is the no-op it should be.
			DO $$
			BEGIN
				IF EXISTS (SELECT 1 FROM information_schema.tables
				           WHERE table_schema = current_schema() AND table_name = 'brand_scan_jobs')
				   AND NOT EXISTS (SELECT 1 FROM information_schema.tables
				                   WHERE table_schema = current_schema() AND table_name = 'context_scan_jobs') THEN
					ALTER TABLE brand_scan_jobs RENAME TO context_scan_jobs;
				END IF;
			END $$;
			-- RENAME TO carries the rows but not the index names, and the
			-- CREATE INDEX IF NOT EXISTS below would then build a second index
			-- over the same columns beside each original.
			ALTER INDEX IF EXISTS idx_brand_scan_jobs_workspace RENAME TO idx_context_scan_jobs_workspace;
			ALTER INDEX IF EXISTS idx_brand_scan_jobs_status RENAME TO idx_context_scan_jobs_status;
			ALTER INDEX IF EXISTS idx_brand_scan_jobs_processing_updated RENAME TO idx_context_scan_jobs_processing_updated;

			CREATE TABLE IF NOT EXISTS context_scan_jobs (
				id             TEXT PRIMARY KEY,
				workspace_id   TEXT NOT NULL DEFAULT '',
				workspace_slug TEXT NOT NULL DEFAULT '',
				status         TEXT NOT NULL DEFAULT 'queued',
				progress       INTEGER NOT NULL DEFAULT 0,
				message        TEXT NOT NULL DEFAULT '',
				request        JSONB NOT NULL DEFAULT '{}'::jsonb,
				result         JSONB,
				error          TEXT NOT NULL DEFAULT '',
				attempts       INTEGER NOT NULL DEFAULT 0,
				claim_epoch    BIGINT NOT NULL DEFAULT 0,
				tokens_used    INTEGER NOT NULL DEFAULT 0,
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_context_scan_jobs_workspace
				ON context_scan_jobs(workspace_slug, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_context_scan_jobs_status
				ON context_scan_jobs(status);
			-- Partial index over the columns the stale-job sweeper scans.
			CREATE INDEX IF NOT EXISTS idx_context_scan_jobs_processing_updated
				ON context_scan_jobs(updated_at) WHERE status = 'processing';
		`,
	},
	{
		Version:     4,
		Description: "list a workspace's scans by its id",
		SQL: `
			CREATE INDEX IF NOT EXISTS idx_context_scan_jobs_workspace_created
				ON context_scan_jobs(workspace_id, created_at DESC);
		`,
	},
	{
		Version:     5,
		Description: "the class of a scan job's failure",
		SQL: `
			ALTER TABLE context_scan_jobs
				ADD COLUMN IF NOT EXISTS error_class TEXT NOT NULL DEFAULT '';
		`,
	},
}

// contextScanJobStore implements ContextScanJobStore using PostgreSQL.
type contextScanJobStore struct {
	db *storage.PgDB
}

// NewContextScanJobStore creates a PostgreSQL-backed ContextScanJobStore, running
// its (namespaced, idempotent) migrations first.
func NewContextScanJobStore(db *storage.PgDB) (ContextScanJobStore, error) {
	if err := storage.MigratePostgresNS(db, "context_scan_schema_migrations", ContextScanMigrations); err != nil {
		return nil, fmt.Errorf("migrate brand-scan schema: %w", err)
	}
	return &contextScanJobStore{db: db}, nil
}

const contextScanJobColumns = `id, workspace_id, workspace_slug, status, progress, message,
	request, result, error, error_class, attempts, claim_epoch, tokens_used, created_at, updated_at`

func (s *contextScanJobStore) CreateContextScanJob(ctx context.Context, job *ContextScanJob) error {
	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = ContextScanStatusQueued
	}
	request := job.Request
	if len(request) == 0 {
		request = json.RawMessage(`{}`)
	}

	var uses struct {
		UploadKeys []string `json:"upload_keys"`
	}
	if err := json.Unmarshal(request, &uses); err != nil {
		return fmt.Errorf("read the request of a scan: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("insert brand-scan job: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := storage.UseFiles(ctx, tx, uses.UploadKeys...); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO context_scan_jobs
			(id, workspace_id, workspace_slug, status, progress, message,
			 request, result, error, attempts, claim_epoch, tokens_used, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		job.ID, job.WorkspaceID, job.WorkspaceSlug, string(job.Status), job.Progress, job.Message,
		[]byte(request), nullableJSON(job.Result), job.Error, job.Attempts, job.ClaimEpoch,
		job.TokensUsed, now, now)
	if err != nil {
		return fmt.Errorf("insert brand-scan job: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("insert brand-scan job: %w", err)
	}
	return nil
}

// nullableJSON maps an empty raw message to SQL NULL for the result column.
func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return []byte(raw)
}

func (s *contextScanJobStore) GetContextScanJob(ctx context.Context, id string) (*ContextScanJob, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+contextScanJobColumns+` FROM context_scan_jobs WHERE id = $1`, id)

	var j ContextScanJob
	var status string
	var request, result []byte
	err := row.Scan(
		&j.ID, &j.WorkspaceID, &j.WorkspaceSlug, &status, &j.Progress, &j.Message,
		&request, &result, &j.Error, &j.ErrorClass, &j.Attempts, &j.ClaimEpoch, &j.TokensUsed,
		&j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan brand-scan job: %w", err)
	}
	j.Status = ContextScanJobStatus(status)
	j.Request = json.RawMessage(request)
	if len(result) > 0 {
		j.Result = json.RawMessage(result)
	}
	return &j, nil
}

func (s *contextScanJobStore) ListContextScanJobs(ctx context.Context, workspaceID string, limit int) ([]*ContextScanJob, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+contextScanJobColumns+` FROM context_scan_jobs
		 WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT $2`, workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("list brand-scan jobs: %w", err)
	}
	defer rows.Close()

	var out []*ContextScanJob
	for rows.Next() {
		var j ContextScanJob
		var status string
		var request, result []byte
		if err := rows.Scan(
			&j.ID, &j.WorkspaceID, &j.WorkspaceSlug, &status, &j.Progress, &j.Message,
			&request, &result, &j.Error, &j.ErrorClass, &j.Attempts, &j.ClaimEpoch, &j.TokensUsed,
			&j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan brand-scan job: %w", err)
		}
		j.Status = ContextScanJobStatus(status)
		j.Request = json.RawMessage(request)
		if len(result) > 0 {
			j.Result = json.RawMessage(result)
		}
		out = append(out, &j)
	}
	return out, rows.Err()
}

func (s *contextScanJobStore) UpdateContextScanJobProgress(ctx context.Context, id string, epoch int64, progress int, message string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs SET progress = $1, message = $2, updated_at = NOW()
		 WHERE id = $3 AND status = 'processing' AND claim_epoch = $4`,
		progress, message, id, epoch)
	if err != nil {
		return fmt.Errorf("update brand-scan job progress: %w", err)
	}
	return nil
}

func (s *contextScanJobStore) UpdateContextScanJobStatus(ctx context.Context, id string, status ContextScanJobStatus, errMsg string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs SET status = $1, error = $2, updated_at = NOW() WHERE id = $3`,
		string(status), errMsg, id)
	if err != nil {
		return fmt.Errorf("update brand-scan job status: %w", err)
	}
	return nil
}

func (s *contextScanJobStore) FailContextScanJob(ctx context.Context, id string, epoch int64, errMsg string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs
		 SET status = 'failed', error = $1, updated_at = NOW()
		 WHERE id = $2 AND status = 'processing' AND claim_epoch = $3`,
		errMsg, id, epoch)
	if err != nil {
		return false, fmt.Errorf("fail brand-scan job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *contextScanJobStore) SetContextScanErrorClass(ctx context.Context, id string, epoch int64, class string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs SET error_class = $1
		 WHERE id = $2 AND status = 'processing' AND claim_epoch = $3`,
		class, id, epoch)
	if err != nil {
		return fmt.Errorf("set the failure class of a brand-scan job: %w", err)
	}
	return nil
}

func (s *contextScanJobStore) AddContextScanTokens(ctx context.Context, id string, epoch int64, tokens int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs
		 SET tokens_used = tokens_used + $1, updated_at = NOW()
		 WHERE id = $2 AND status = 'processing' AND claim_epoch = $3`,
		tokens, id, epoch)
	if err != nil {
		return fmt.Errorf("add brand-scan tokens: %w", err)
	}
	return nil
}

func (s *contextScanJobStore) CompleteContextScanJob(ctx context.Context, id string, epoch int64, result json.RawMessage, tokensUsed int) (bool, error) {
	// GREATEST keeps the AddContextScanTokens accumulation when it exceeds the
	// attempt-local total (earlier billed-then-retried phases), and repairs it
	// upward when an accumulation write was lost.
	res, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs
		 SET status = 'completed', progress = 100, message = 'done',
		     result = $1, tokens_used = GREATEST(tokens_used, $2), error = '', error_class = '', updated_at = NOW()
		 WHERE id = $3 AND status = 'processing' AND claim_epoch = $4`,
		nullableJSON(result), tokensUsed, id, epoch)
	if err != nil {
		return false, fmt.Errorf("complete brand-scan job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *contextScanJobStore) DeleteContextScanJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM context_scan_jobs WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete brand-scan job: %w", err)
	}
	return nil
}

func (s *contextScanJobStore) ClaimContextScanJob(ctx context.Context, id string) (bool, int64, error) {
	var epoch int64
	err := s.db.QueryRowContext(ctx,
		`UPDATE context_scan_jobs
		 SET status = 'processing', claim_epoch = claim_epoch + 1, error_class = '', updated_at = NOW()
		 WHERE id = $1 AND status = 'queued'
		 RETURNING claim_epoch`, id).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		// Not queued (already processing/terminal): another worker won.
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("claim brand-scan job: %w", err)
	}
	return true, epoch, nil
}

func (s *contextScanJobStore) RenewLease(ctx context.Context, id string, epoch int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs SET updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $2`, id, epoch)
	if err != nil {
		return false, fmt.Errorf("renew brand-scan lease: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *contextScanJobStore) RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (bool, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	// Same single-statement retry verdict as the translation store: with budget
	// left the row goes back to 'queued' for redelivery; otherwise it fails.
	// The claim_epoch guard makes a stale worker's transient error a no-op so
	// it cannot requeue (duplicate-run) the fresh owner's in-flight job or eat
	// its retry budget.
	var requeued bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE context_scan_jobs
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
		return false, fmt.Errorf("retry-or-fail brand-scan job: %w", err)
	}
	return requeued, nil
}

func (s *contextScanJobStore) SweepStaleProcessing(ctx context.Context, olderThan time.Duration, maxAttempts int) ([]string, int, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	cutoff := time.Now().UTC().Add(-olderThan)

	// Phase 1: requeue stalled jobs that still have retry budget.
	// A stranded 'queued' row is swept alongside a stalled 'processing' one.
	// Nothing else covers it: an enqueue that failed after the row was written
	// — the create handler's rollback, or the sweep's own re-enqueue — leaves a
	// job nobody will ever deliver. Re-enqueueing one that IS merely waiting is
	// harmless, because ClaimJob admits exactly one worker. Waiting is not an
	// attempt: a queued row is re-enqueued without spending its budget and is
	// never failed here, so a backlog longer than the threshold drains instead
	// of failing jobs that never ran.
	rows, err := s.db.QueryContext(ctx,
		`UPDATE context_scan_jobs
		 SET attempts = attempts + CASE WHEN status = 'processing' THEN 1 ELSE 0 END,
		     status = 'queued', updated_at = NOW()
		 WHERE updated_at < $1
		   AND (status = 'queued' OR (status = 'processing' AND attempts + 1 < $2))
		 RETURNING id`,
		cutoff, maxAttempts)
	if err != nil {
		return nil, 0, fmt.Errorf("sweep requeue stale brand-scan jobs: %w", err)
	}
	var requeued []string
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("scan requeued brand-scan job id: %w", scanErr)
		}
		requeued = append(requeued, id)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return nil, 0, fmt.Errorf("iterate requeued brand-scan jobs: %w", rowsErr)
	}
	_ = rows.Close()

	// Phase 2: fail stalled jobs out of retry budget (disjoint from phase 1).
	res, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs
		 SET status = 'failed', attempts = attempts + 1,
		     error = 'stalled before completion; exceeded max attempts', updated_at = NOW()
		 WHERE status = 'processing' AND updated_at < $1 AND attempts + 1 >= $2`,
		cutoff, maxAttempts)
	if err != nil {
		return requeued, 0, fmt.Errorf("sweep fail exhausted brand-scan jobs: %w", err)
	}
	failed, _ := res.RowsAffected()
	return requeued, int(failed), nil
}

func (s *contextScanJobStore) ExpiredContextScanUploads(ctx context.Context, olderThan time.Duration, limit int) ([]string, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM context_scan_jobs
		 WHERE status IN ('completed', 'failed')
		   AND updated_at < $1
		   AND jsonb_typeof(request->'upload_keys') = 'array'
		   AND jsonb_array_length(request->'upload_keys') > 0
		 ORDER BY updated_at
		 LIMIT $2`,
		cutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("list expired brand-scan uploads: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list expired brand-scan uploads: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list expired brand-scan uploads: %w", err)
	}
	return ids, nil
}

func (s *contextScanJobStore) DeleteContextScanUploads(ctx context.Context, id string, files corestorage.BlobStore) (deleted int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("delete brand-scan uploads: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The keys leave the row before the look for another use, in one transaction.
	// Of two jobs with the same upload that expire together, the second one to
	// lock the file therefore finds no use and deletes it.
	var raw []byte
	err = tx.QueryRowContext(ctx,
		`SELECT request->'upload_keys' FROM context_scan_jobs
		 WHERE id = $1 AND jsonb_typeof(request->'upload_keys') = 'array' FOR UPDATE`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read brand-scan upload keys: %w", err)
	}
	var keys []string
	if err := json.Unmarshal(raw, &keys); err != nil {
		return 0, fmt.Errorf("decode brand-scan upload keys: %w", err)
	}
	// updated_at is deliberately left untouched: the row is terminal, and its
	// timestamp should keep reflecting when the scan finished.
	if _, err := tx.ExecContext(ctx,
		`UPDATE context_scan_jobs SET request = request - 'upload_keys' WHERE id = $1`, id); err != nil {
		return 0, fmt.Errorf("clear brand-scan upload keys: %w", err)
	}
	slices.Sort(keys)
	for _, key := range slices.Compact(keys) {
		gone, err := fileuse.DeleteUnused(ctx, tx, files, key)
		if err != nil {
			return 0, fmt.Errorf("delete a brand-scan upload: %w", err)
		}
		if gone {
			deleted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("delete brand-scan uploads: %w", err)
	}
	return deleted, nil
}

func (s *contextScanJobStore) RevertSweepRequeue(ctx context.Context, id string, staleThreshold time.Duration) error {
	// Same rollback as the translation store: age updated_at past the sweep
	// cutoff so the next sweep re-selects the row, and undo the sweep's
	// attempts increment so a failed enqueue never eats retry budget.
	stale := time.Now().UTC().Add(-staleThreshold - time.Minute)
	_, err := s.db.ExecContext(ctx,
		`UPDATE context_scan_jobs
		 SET status = 'processing', attempts = GREATEST(attempts - 1, 0), updated_at = $2
		 WHERE id = $1 AND status = 'queued'`,
		id, stale)
	if err != nil {
		return fmt.Errorf("revert brand-scan sweep requeue: %w", err)
	}
	return nil
}

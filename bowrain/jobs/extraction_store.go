package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/id"
)

// ExtractionJobStore persists extraction job state.
//
// The retry and lease surface mirrors the translation JobStore, method for
// method, so one sweeper implementation recovers every leased job type and an
// extraction that hits a provider 503 is retried rather than stranded in
// 'processing' until the push-completion tracker gives up on it.
type ExtractionJobStore interface {
	// CreateExtractionJob records job. A file and locale have at most one
	// queued job: a new request for one that is queued joins it, and job.ID
	// is set to the queued job's id.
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
	//
	// stepID is the automation step whose run is canceled. When a newer push
	// joined the queued job (CreateExtractionJob), the job belongs to the step
	// of that push. A cancel for the older step then changes nothing, and the
	// file is read for the newer run.
	CancelExtractionJob(ctx context.Context, id, stepID, reason string) (cancelled bool, err error)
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
// repaired. Retired numbers are never reused; the next migration is version 10.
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
	{
		Version:     6,
		Description: "one queued extraction per file and locale, scanned blocks, skipped count",
		SQL: `
			-- A job reads the file's blocks when it runs, so one queued job
			-- covers every request made while it waits. Rows queued twice
			-- before the index existed keep their newest; the others are
			-- closed as superseded. The lock keeps a job from being queued
			-- between the update and the index.
			LOCK TABLE extraction_jobs IN SHARE ROW EXCLUSIVE MODE;
			UPDATE extraction_jobs a
			   SET status = 'completed', error = '` + supersededExtraction + `', updated_at = NOW()
			  FROM extraction_jobs b
			 WHERE a.status = 'queued' AND b.status = 'queued'
			   AND a.project_id = b.project_id AND a.item_name = b.item_name AND a.locale = b.locale
			   AND (a.created_at, a.id) < (b.created_at, b.id);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_extraction_jobs_queued_once
				ON extraction_jobs(project_id, item_name, locale) WHERE status = 'queued';
			CREATE INDEX IF NOT EXISTS idx_extraction_jobs_scope_processing
				ON extraction_jobs(project_id, item_name, locale) WHERE status = 'processing';

			ALTER TABLE extraction_jobs ADD COLUMN IF NOT EXISTS skipped_blocks INTEGER NOT NULL DEFAULT 0;

			-- The blocks an extraction has sent to the model, by the block's id
			-- and source text and the settings it was extracted under. A block
			-- listed here is not sent again until its text changes.
			CREATE TABLE IF NOT EXISTS extraction_scanned_blocks (
				project_id  TEXT NOT NULL,
				item_name   TEXT NOT NULL,
				settings    TEXT NOT NULL,
				block_key   TEXT NOT NULL,
				scanned_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, item_name, settings, block_key)
			);
		`,
	},
	{
		Version:     7,
		Description: "item names sort as blocks does",
		SQL: `
			-- A block id or item name compares with blocks.id and
			-- blocks.item_name, which sort in "C". A comparison across two
			-- collations can use no index, so a join of this column with
			-- blocks scanned the table once per row. Changing only the
			-- collation rewrites no table; the indexes that hold the column
			-- are rebuilt. lock_timeout lets the migration fail, and the
			-- next start retry it, rather than queue every query behind
			-- the lock while a long one runs.
			SET LOCAL lock_timeout = '10s';
			ALTER TABLE IF EXISTS extraction_jobs ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS extraction_scanned_blocks ALTER COLUMN item_name TYPE TEXT COLLATE "C";
		`,
	},
	{
		Version:     8,
		Description: "files a sync left out, and the file a text was read in",
		SQL: `
			-- The connector whose sync left a file out ('left_out'), and one
			-- such row for a file and locale.
			ALTER TABLE extraction_jobs ADD COLUMN IF NOT EXISTS connector_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX IF NOT EXISTS idx_extraction_jobs_left_out_once
				ON extraction_jobs(project_id, item_name, locale) WHERE status = 'left_out';
			-- A block key ends with the hash of the block's text
			-- (scannedBlockKey). This finds the file a text was read in, for a
			-- file that was moved (FileWithTexts).
			CREATE INDEX IF NOT EXISTS idx_extraction_scanned_blocks_text
				ON extraction_scanned_blocks(project_id, settings, right(block_key, 64));
		`,
	},
	{
		Version:     9,
		Description: "what a held extraction waits for",
		SQL:         `ALTER TABLE extraction_jobs ADD COLUMN IF NOT EXISTS waits_for TEXT NOT NULL DEFAULT '';`,
	},
}

// supersededExtraction is the error a job is closed with when a queued job of
// the same file and locale covers it. The queued job reads the file's current
// blocks when it runs, so nothing this one would have extracted is lost.
const supersededExtraction = "superseded by a queued extraction of the same file"

// extractionJobStore implements ExtractionJobStore using PostgreSQL.
type extractionJobStore struct {
	db *storage.PgDB
}

// HeldExtractionStore is the optional capability of an ExtractionJobStore that
// keeps the extractions a workspace's AI usage limit refused, so the work is
// done once the limit allows it.
type HeldExtractionStore interface {
	// HoldExtractionJob records job as held, with what it waits for. A project
	// holds one for an item and locale, which then takes the new WaitsFor. It
	// reports whether it recorded a further one.
	HoldExtractionJob(ctx context.Context, job *ExtractionJob) (held bool, err error)
	// FilesWaitingForCredits returns how many files of each project wait for
	// AI credits. A project without one is not in the map.
	FilesWaitingForCredits(ctx context.Context, projectIDs []string) (map[string]int, error)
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
	var added bool
	err := s.db.QueryRowContext(ctx,
		takeLeftOut+`INSERT INTO extraction_jobs AS e
			(id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
			 status, waits_for, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,'','',$7,'held',$8,$9,$9)
		 ON CONFLICT (project_id, item_name, locale) WHERE status = 'held'
			DO UPDATE SET waits_for = EXCLUDED.waits_for, updated_at = EXCLUDED.updated_at
		 RETURNING e.id = $1`,
		job.ID, job.WorkspaceSlug, job.WorkspaceID, job.ProjectID, job.ItemName, job.Locale,
		job.Model, job.WaitsFor, now).Scan(&added)
	if err != nil {
		return false, fmt.Errorf("hold extraction job: %w", err)
	}
	return added, nil
}

func (s *extractionJobStore) FilesWaitingForCredits(ctx context.Context, projectIDs []string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, COUNT(*) FROM extraction_jobs
		 WHERE status = 'held' AND waits_for = $1 AND project_id = ANY($2) GROUP BY project_id`,
		WaitsForCredits, projectIDs)
	if err != nil {
		return nil, fmt.Errorf("count files that wait for credits: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var project string
		var n int
		if err := rows.Scan(&project, &n); err != nil {
			return nil, fmt.Errorf("scan files that wait for credits: %w", err)
		}
		out[project] = n
	}
	return out, rows.Err()
}

// dropCoveredHeld deletes the held extractions, of the project or the
// workspace the condition names, whose file already has a job queued. The
// queued job reads the file as it is when it runs, so it covers them.
func (s *extractionJobStore) dropCoveredHeld(ctx context.Context, scope string, arg string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM extraction_jobs WHERE status = 'held' AND `+scope+` = $1 AND `+queuedSibling, arg); err != nil {
		return fmt.Errorf("drop held extraction jobs a queued job covers: %w", err)
	}
	return nil
}

func (s *extractionJobStore) ReleaseHeldExtractionJobs(ctx context.Context, projectID, pushID, stepID string) ([]*ExtractionJob, error) {
	if err := s.dropCoveredHeld(ctx, "project_id", projectID); err != nil {
		return nil, err
	}
	// Stamped by this process, as CreateExtractionJob stamps a new job.
	rows, err := s.db.QueryContext(ctx,
		`UPDATE extraction_jobs SET status = $1, push_id = $2, step_id = $3, updated_at = $6
		 WHERE project_id = $4 AND status = $5 AND NOT `+queuedSibling+`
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

// LeftOutExtractionStore is the optional capability of an ExtractionJobStore
// that keeps the files a sync left out of the reading for names and terms
// (LeavesOut), so a person can start it.
type LeftOutExtractionStore interface {
	// LeaveOut records the files of job's project, connector and locale as left
	// out. A file with a job that has not started is not recorded, because that
	// job reads it. It returns how many it recorded.
	LeaveOut(ctx context.Context, job *ExtractionJob, files []string) (int, error)
	// CountLeftOut returns how many files with content the connector's syncs
	// left out of a project.
	CountLeftOut(ctx context.Context, projectID, connectorID string) (int, error)
	// QueueLeftOut turns at most limit of those files into queued jobs with the
	// push id, the locale and the model of job, the oldest first, and returns
	// them. The caller enqueues them.
	QueueLeftOut(ctx context.Context, job *ExtractionJob, limit int) ([]*ExtractionJob, error)
}

var _ LeftOutExtractionStore = (*extractionJobStore)(nil)

// hasContent is the SQL condition that the file of a row of extraction_jobs has
// content on the stream an extraction reads.
const hasContent = `EXISTS (SELECT 1 FROM blocks b
	WHERE b.project_id = extraction_jobs.project_id
	  AND b.stream = 'main'
	  AND b.item_name = extraction_jobs.item_name)`

func (s *extractionJobStore) LeaveOut(ctx context.Context, job *ExtractionJob, files []string) (int, error) {
	ids := make([]string, len(files))
	for i := range ids {
		ids[i] = id.New()
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO extraction_jobs
			(id, workspace_slug, workspace_id, project_id, item_name, locale, model, connector_id, status, created_at, updated_at)
		 SELECT f.id, $3, $4, $5, f.name, $6, $7, $8, 'left_out', $9, $9
		 FROM unnest($1::text[], $2::text[]) AS f(id, name)
		 WHERE NOT EXISTS (SELECT 1 FROM extraction_jobs q
			WHERE q.project_id = $5 AND q.item_name = f.name AND q.locale = $6 AND q.status IN ('queued', 'held'))
		 ON CONFLICT (project_id, item_name, locale) WHERE status = 'left_out' DO UPDATE SET connector_id = EXCLUDED.connector_id`,
		ids, files, job.WorkspaceSlug, job.WorkspaceID, job.ProjectID, job.Locale, job.Model, job.ConnectorID, time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("record files left out: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *extractionJobStore) CountLeftOut(ctx context.Context, projectID, connectorID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM extraction_jobs
		 WHERE project_id = $1 AND connector_id = $2 AND status = 'left_out' AND `+hasContent,
		projectID, connectorID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count files left out: %w", err)
	}
	return n, nil
}

func (s *extractionJobStore) QueueLeftOut(ctx context.Context, job *ExtractionJob, limit int) ([]*ExtractionJob, error) {
	rows, err := s.db.QueryContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'queued', push_id = $1, locale = $2, model = $3, workspace_slug = $4, updated_at = $5
		 WHERE id IN (
			SELECT id FROM extraction_jobs
			WHERE project_id = $6 AND connector_id = $7 AND status = 'left_out' AND `+hasContent+` AND NOT `+queuedSibling+`
			ORDER BY created_at, item_name LIMIT $8 FOR UPDATE SKIP LOCKED)
		 RETURNING id, item_name`,
		job.PushID, job.Locale, job.Model, job.WorkspaceSlug, time.Now().UTC(),
		job.ProjectID, job.ConnectorID, limit)
	if err != nil {
		return nil, fmt.Errorf("queue files left out: %w", err)
	}
	defer rows.Close()
	var out []*ExtractionJob
	for rows.Next() {
		j := *job
		j.Status = ExtractionStatusQueued
		if err := rows.Scan(&j.ID, &j.ItemName); err != nil {
			return nil, fmt.Errorf("scan queued file: %w", err)
		}
		out = append(out, &j)
	}
	return out, rows.Err()
}

// takeLeftOut starts the statement that records a job for a file, whatever asked
// for it. It deletes the left-out row of the file, because the job reads it. As
// part of one statement, no query returns a file with both. The project, the
// item and the locale are the parameters 4 to 6 of the statement.
const takeLeftOut = `WITH taken AS (
	DELETE FROM extraction_jobs
	WHERE project_id = $4 AND item_name = $5 AND locale = $6 AND status = 'left_out')
`

var _ HeldExtractionBacklog = (*extractionJobStore)(nil)

// heldWorkspacesLimit bounds one listing of the workspaces that hold
// extractions. A round that finds more reaches the rest on a later tick.
const heldWorkspacesLimit = 1000

func (s *extractionJobStore) HeldExtractionWorkspaces(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT workspace_id FROM extraction_jobs WHERE status = $1 ORDER BY workspace_id LIMIT $2`,
		string(ExtractionStatusHeld), heldWorkspacesLimit)
	if err != nil {
		return nil, fmt.Errorf("list workspaces holding extraction jobs: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var workspaceID string
		if err := rows.Scan(&workspaceID); err != nil {
			return nil, fmt.Errorf("scan workspace holding extraction jobs: %w", err)
		}
		out = append(out, workspaceID)
	}
	return out, rows.Err()
}

func (s *extractionJobStore) ReleaseHeldExtractionJobsOfWorkspace(ctx context.Context, workspaceID string, limit int, credits bool) ([]*ExtractionJob, error) {
	if err := s.dropCoveredHeld(ctx, "workspace_id", workspaceID); err != nil {
		return nil, err
	}
	// Stamped by this process, as CreateExtractionJob stamps a new job.
	rows, err := s.db.QueryContext(ctx,
		`UPDATE extraction_jobs SET status = $1, updated_at = $5
		 WHERE id IN (
			SELECT id FROM extraction_jobs WHERE workspace_id = $2 AND status = $3
			   AND ($6 OR waits_for <> $7)
			ORDER BY created_at, id LIMIT $4)
		   AND status = $3 AND NOT `+queuedSibling+`
		 RETURNING id, project_id, item_name`,
		string(ExtractionStatusQueued), workspaceID, string(ExtractionStatusHeld), limit, time.Now().UTC(),
		credits, WaitsForCredits)
	if err != nil {
		return nil, fmt.Errorf("release held extraction jobs of workspace: %w", err)
	}
	defer rows.Close()
	var out []*ExtractionJob
	for rows.Next() {
		j := &ExtractionJob{WorkspaceID: workspaceID, Status: ExtractionStatusQueued}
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

// CreateExtractionJob records job. A queued job is its file's one pending
// extraction: when the project already has one queued for the same file and
// locale, that job takes the new request's push, step and model, and job.ID
// is set to its id. The queued job reads the file's blocks when it runs, so
// it covers both requests.
func (s *extractionJobStore) CreateExtractionJob(ctx context.Context, job *ExtractionJob) error {
	now := time.Now().UTC()
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = ExtractionStatusQueued
	}

	err := s.db.QueryRowContext(ctx,
		takeLeftOut+`INSERT INTO extraction_jobs
			(id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
			 status, total_blocks, done_blocks, items_created, error, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15)
		 ON CONFLICT (project_id, item_name, locale) WHERE status = 'queued' DO UPDATE
		 SET push_id = EXCLUDED.push_id, step_id = EXCLUDED.step_id, model = EXCLUDED.model,
		     workspace_slug = EXCLUDED.workspace_slug, workspace_id = EXCLUDED.workspace_id,
		     updated_at = EXCLUDED.updated_at
		 RETURNING id, created_at`,
		job.ID, job.WorkspaceSlug, job.WorkspaceID, job.ProjectID, job.ItemName, job.Locale,
		job.PushID, job.StepID, job.Model, string(job.Status), job.TotalBlocks,
		job.DoneBlocks, job.ItemsCreated, job.Error, now).Scan(&job.ID, &job.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert extraction job: %w", err)
	}
	return nil
}

func (s *extractionJobStore) GetExtractionJob(ctx context.Context, id string) (*ExtractionJob, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_slug, workspace_id, project_id, item_name, locale, push_id, step_id, model,
				status, total_blocks, done_blocks, items_created, skipped_blocks, error, created_at, updated_at
		 FROM extraction_jobs WHERE id = $1`, id)

	var j ExtractionJob
	var status string
	err := row.Scan(
		&j.ID, &j.WorkspaceSlug, &j.WorkspaceID, &j.ProjectID, &j.ItemName, &j.Locale,
		&j.PushID, &j.StepID, &j.Model, &status, &j.TotalBlocks, &j.DoneBlocks,
		&j.ItemsCreated, &j.SkippedBlocks, &j.Error, &j.CreatedAt, &j.UpdatedAt)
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
		   AND NOT EXISTS (SELECT 1 FROM extraction_jobs r
		                   WHERE r.project_id = extraction_jobs.project_id
		                     AND r.item_name = extraction_jobs.item_name
		                     AND r.locale = extraction_jobs.locale
		                     AND r.status = 'processing')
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

// queuedSibling is the SQL condition that another job of the same project,
// file and locale is queued, for a statement over extraction_jobs.
const queuedSibling = `EXISTS (SELECT 1 FROM extraction_jobs q
	WHERE q.project_id = extraction_jobs.project_id
	  AND q.item_name = extraction_jobs.item_name
	  AND q.locale = extraction_jobs.locale
	  AND q.status = 'queued' AND q.id <> extraction_jobs.id)`

// RetryOrFail puts a job back in the queue for another attempt. A job whose
// file already has another job queued is closed as superseded instead, and
// reports no retry.
func (s *extractionJobStore) RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (bool, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var requeued bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE extraction_jobs
		 SET attempts = attempts + 1,
		     status = CASE WHEN attempts + 1 >= $2 THEN 'failed'
		                   WHEN `+queuedSibling+` THEN 'completed'
		                   ELSE 'queued' END,
		     error  = CASE WHEN attempts + 1 >= $2 THEN $3
		                   WHEN `+queuedSibling+` THEN '`+supersededExtraction+`'
		                   ELSE error END,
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

func (s *extractionJobStore) CancelExtractionJob(ctx context.Context, id, stepID, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'failed', error = $1, claim_epoch = claim_epoch + 1, updated_at = NOW()
		 WHERE id = $2 AND step_id = $3 AND status IN ('queued', 'processing')`,
		reason, id, stepID)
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
	// A stalled job whose file already has another job queued is closed
	// rather than queued beside it: the queued one reads the file as it is.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs
		 SET status = 'completed', error = '`+supersededExtraction+`', updated_at = NOW()
		 WHERE status = 'processing' AND updated_at < $1 AND `+queuedSibling,
		cutoff); err != nil {
		return nil, 0, fmt.Errorf("sweep superseded extraction jobs: %w", err)
	}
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
				status, total_blocks, done_blocks, items_created, skipped_blocks, error, created_at, updated_at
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
			&j.ItemsCreated, &j.SkippedBlocks, &j.Error, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan extraction job: %w", err)
		}
		j.Status = ExtractionJobStatus(status)
		result = append(result, &j)
	}
	return result, rows.Err()
}

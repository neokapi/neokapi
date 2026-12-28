package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// JobStore persists translation jobs.
type JobStore interface {
	CreateJob(ctx context.Context, job *TranslationJob) error
	GetJob(ctx context.Context, id string) (*TranslationJob, error)
	// ListJobs lists the jobs of the workspace with the id, newest first. A
	// non-nil projectIDs lists only the jobs of these projects.
	ListJobs(ctx context.Context, workspaceID string, projectIDs []string, limit int) ([]*TranslationJob, error)
	// UpdateJobProgress records translation progress. Guarded by the claim
	// epoch (status 'processing' AND claim_epoch == epoch) so a stale worker
	// can neither regress the fresh owner's progress nor falsely refresh its
	// heartbeat; a lost-lease write is a silent no-op.
	UpdateJobProgress(ctx context.Context, id string, epoch int64, doneBlocks, totalBlocks int) error
	// UpdateJobMemorySplit records blocks filled from content memory and blocks
	// sent to AI. Convergence aggregates these counts per locale. Epoch guards
	// prevent stale workers from overwriting the current owner's counts.
	UpdateJobMemorySplit(ctx context.Context, id string, epoch int64, viaMemory, viaAI int) error
	// AddJobTokens adds the AI tokens of one chunk to the job's tokens_used,
	// which counts every attempt. The claim epoch does not guard it, because
	// the tokens are spent even if somebody cancels the job meanwhile.
	AddJobTokens(ctx context.Context, id string, tokens int) error
	// UpdateJobLeftOut records what the job's drafts are written without
	// (TranslationJob.LeftOut). Guarded by the claim epoch as the counts are.
	UpdateJobLeftOut(ctx context.Context, id string, epoch int64, leftOut []string) error
	UpdateJobStatus(ctx context.Context, id string, status JobStatus, errMsg string) error
	// CancelJob stops a job a person asked to stop. It applies only to a job
	// still queued or processing, because a completed job reported as failed
	// would be repeated by the push aggregation. It bumps claim_epoch, so the
	// running worker's next RenewLease reports !owner and the worker abandons
	// at the chunk boundary without writing 'completed' over the
	// cancellation. Returns false when the job was already terminal.
	CancelJob(ctx context.Context, id, reason string) (cancelled bool, err error)
	// FailJob marks the job failed with errMsg, but only while the caller
	// still holds the lease (status 'processing' AND claim_epoch == epoch), so
	// a stale worker's permanent error cannot overwrite a fresh owner's
	// completed run. Returns owner=false when the lease was lost, in which
	// case nothing was written.
	FailJob(ctx context.Context, id string, epoch int64, errMsg string) (owner bool, err error)
	// CompleteJob marks the job completed under the same lease guard as
	// FailJob. A worker whose lease was taken, by the sweeper's re-claim or by
	// a cancellation, must not report success for a run somebody else now owns
	// or a person asked to stop.
	CompleteJob(ctx context.Context, id string, epoch int64) (owner bool, err error)
	DeleteJob(ctx context.Context, id string) error
	// MarkResent records that the message of a queued job is sent again.
	// Returns false when no queued job has the id.
	MarkResent(ctx context.Context, id string) (queued bool, err error)
	// DeleteUnsentJob removes a job whose first message was not sent. It
	// keeps a job that a worker claimed, and one whose message was sent
	// again, and then returns false.
	DeleteUnsentJob(ctx context.Context, id string) (deleted bool, err error)
	// SetErrorClass records whose a job's failure is (resilience.FailureClass)
	// beside its error, and whether it was a provider's used-up quota. The
	// worker writes it before the write that makes the job failed, so a
	// reader that sees the failure sees its class too.
	SetErrorClass(ctx context.Context, id, class string, quota bool) error
	// DeleteUnstartedPushJobs removes the push's jobs that never started: the
	// queued ones, and the ones a stopped batch skipped before they ran
	// (error 'skipped: …' with no block done). A run whose work is held calls it, so
	// the work it had not started is neither run later nor counted as failed.
	// Returns how many it removed.
	DeleteUnstartedPushJobs(ctx context.Context, pushID string) (int, error)
	// QueueDraftJob records a draft job (draft_scope.go). When a job for the
	// same project, stream, item and language is already queued, that job
	// takes the new request's push, step, provider and model, job.ID is
	// set to its id, and joined is true: the caller enqueues nothing.
	QueueDraftJob(ctx context.Context, job *TranslationJob) (joined bool, err error)
	// QueuedDraftSiblings returns the ids of the queued draft jobs for the
	// job's project, stream, item and language, other than the job itself.
	QueuedDraftSiblings(ctx context.Context, job *TranslationJob) ([]string, error)
	ListJobsByPushID(ctx context.Context, pushID string) ([]*TranslationJob, error)
	// CountActivePushApplies counts the sync pushes for a project's stream that
	// are queued or being applied. An empty stream is main.
	CountActivePushApplies(ctx context.Context, projectID, stream string) (int, error)
	// SetPushGovernance records what a push's review gate did not accept, on
	// the job row the producer polls. A push is answered with 202 and applied
	// by this worker afterwards, so the refusal is discovered long after the
	// request that carried it has been answered, and the row is the only place
	// the producer can still be told.
	SetPushGovernance(ctx context.Context, jobID, report string) error
	// PushGovernance reads that record back for a push. Empty when the push
	// carried no verdict, when every verdict was accepted, or when the push is
	// not yet applied.
	PushGovernance(ctx context.Context, pushID string) (string, error)
	// SetPushParts records what a push's terminology and context ledger parts
	// did (venue.PushParts, as JSON), on the job row the producer polls.
	SetPushParts(ctx context.Context, jobID, report string) error
	// PushParts reads that record back for a push. Empty when the push carried
	// neither part, or is not yet applied.
	PushParts(ctx context.Context, pushID string) (string, error)
	// ClaimJob atomically transitions a job from queued to processing and bumps
	// its claim_epoch (the lease generation). Returns claimed=true with the new
	// epoch if this caller won the claim, or (false, 0, nil) if another worker
	// already claimed it. The caller holds the returned epoch as its lease token
	// and passes it to RenewLease so a job resurrected by the sweeper (which
	// bumps the epoch on re-claim) invalidates the abandoned worker's writes.
	ClaimJob(ctx context.Context, id string) (claimed bool, epoch int64, err error)
	// ClaimJobWithinShare is ClaimJob under a workspace's fair share of the
	// workers (fair_share.go). When the claim would take the job's workspace
	// above share of the AI jobs running while another workspace has one
	// waiting, it returns Held and leaves the row queued, its attempts and
	// deferrals unspent; it records only that the job's message is sent
	// again. A share of 1 or more holds nothing.
	ClaimJobWithinShare(ctx context.Context, id string, share float64) (ShareClaim, error)
	// RenewLease refreshes the job's updated_at heartbeat while the caller still
	// holds the lease (status still 'processing' AND claim_epoch == epoch). It
	// returns owner=false once the job has been swept back to 'queued' or
	// re-claimed by another worker (claim_epoch advanced), signalling the caller
	// to abandon its in-flight work so a fresh owner is not double-billed. It
	// never resurrects a terminal (completed/failed) job.
	RenewLease(ctx context.Context, id string, epoch int64) (owner bool, err error)
	// RetryOrFail records a transient failure for a job currently in
	// 'processing'. If it still has retry budget (attempts < maxAttempts) the
	// job is reset to 'queued' (attempts incremented) and (true, nil) is
	// returned so the caller re-delivers it; once the budget is exhausted the
	// job is marked 'failed' with errMsg and (false, nil) is returned. A job
	// that is no longer 'processing' (raced to a terminal state) yields
	// (false, nil). Epoch-guarded: a stale worker's transient error must not
	// knock the fresh owner's in-flight run back to 'queued' (spawning a
	// duplicate) or eat its retry budget.
	RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (retry bool, err error)
	// DeferJob parks a job whose dependency is known to be down: the circuit
	// breaker rejected the call, so nothing was attempted upstream. The job goes
	// back to 'queued' WITHOUT consuming a retry attempt, because the attempt
	// budget exists to stop a job that keeps failing, not to punish a job that
	// was never tried. An outage therefore costs waiting, not dead jobs.
	//
	// Deferrals are counted separately and capped by maxDeferrals: an upstream
	// that never comes back must still terminate the job rather than cycle it
	// through the queue forever. Exceeding the cap marks the job 'failed' with
	// errMsg and returns (false, nil).
	//
	// Epoch-guarded exactly like RetryOrFail: a stale worker must not requeue
	// the fresh owner's in-flight job. A job no longer in 'processing' yields
	// (false, nil).
	DeferJob(ctx context.Context, id string, epoch int64, maxDeferrals int, errMsg string) (deferred bool, err error)
	// SweepStaleProcessing recovers jobs that have gone quiet for longer than
	// olderThan: stuck in 'processing' because a worker crashed after ClaimJob,
	// or stranded in 'queued' because the enqueue that should have followed the
	// row failed. Jobs with retry budget left are reset to 'queued', and their
	// IDs are returned so the caller can re-enqueue them. Jobs out of budget
	// are marked 'failed'. Returns the requeued IDs and the count of failed jobs.
	SweepStaleProcessing(ctx context.Context, olderThan time.Duration, maxAttempts int) (requeued []string, failed int, err error)
	// RevertSweepRequeue rolls a job that SweepStaleProcessing flipped to
	// 'queued' back to 'processing' when the caller's follow-up Enqueue failed,
	// leaving the row with no live broker message. Reverting it to 'processing'
	// with a STALE updated_at (older than staleThreshold), and undoing the
	// sweep's attempts increment, lets the NEXT sweep re-select and re-enqueue
	// it without spending budget on a delivery that never happened. Guarded by
	// status='queued' so it never disturbs a job a worker has since claimed.
	RevertSweepRequeue(ctx context.Context, id string, staleThreshold time.Duration) error
}

// JobMigrations is the translation-jobs schema as a single consolidated
// baseline.
//
// LEDGER: every version this subsystem has issued, folded in:
//
//	1  translation jobs schema
//	2  add workspace_id (billing workspace) to translation_jobs
//	3  translation job retry attempt tracking
//	4  translation job claim lease (epoch) for double-run protection
//	5  content memory-first convergence: record the content memory-vs-AI block split per job
//	6  deferral count for jobs parked on an unavailable dependency
//	7  the first consolidated baseline (folded 1-6)
//	8  stream scope for translation jobs (targets are per-stream overlays)
//	9  the second consolidated baseline (folded 1-8), then created_by beside it
//
// The subsystem carries one baseline (migrations/schema_test.go enforces it).
// Version 10 adds created_by, the person who asked for the job.
//
// A column added after databases already held translation_jobs is declared
// twice: in the CREATE, for an empty database, and as an ALTER ... ADD COLUMN
// IF NOT EXISTS, for a database where the CREATE is a no-op. Both are
// idempotent.
//
// The baseline is version 10, above every number issued, so an existing
// database applies it once and its bookkeeping is repaired. Retired numbers
// are never reused; versions 11 to 26 follow it, and the next is 27.
var JobMigrations = []storage.Migration{
	{
		Version:     10,
		Description: "translation jobs baseline (folds 1-9)",
		SQL: `
			CREATE TABLE IF NOT EXISTS translation_jobs (
				id                 TEXT PRIMARY KEY,
				workspace_slug     TEXT NOT NULL,

				-- The billing workspace id drives per-chunk credit deduction and
				-- Stripe metering in the worker (Epic 004). It is set from the auth
				-- context at enqueue, but the worker reconstitutes the job via
				-- GetJob before translating, so without persisting it,
				-- job.WorkspaceID is always "" at the worker and platform runs are
				-- never metered.
				workspace_id       TEXT NOT NULL DEFAULT '',

				project_id         TEXT NOT NULL,

				-- The stream the job's targets belong to; targets are per-stream
				-- overlays, so a job that does not name one writes where the
				-- pusher did not look. '' means "main", so pre-stream rows and
				-- stream-naive enqueues keep their behavior.
				stream             TEXT NOT NULL DEFAULT '',

				item_name          TEXT NOT NULL,
				target_locale      TEXT NOT NULL,
				provider_config_id TEXT NOT NULL DEFAULT '',
				model              TEXT NOT NULL DEFAULT '',
				push_id            TEXT NOT NULL DEFAULT '',
				step_id            TEXT NOT NULL DEFAULT '',
				status             TEXT NOT NULL DEFAULT 'queued',
				progress           INTEGER NOT NULL DEFAULT 0,
				total_blocks       INTEGER NOT NULL DEFAULT 0,
				done_blocks        INTEGER NOT NULL DEFAULT 0,
				tokens_used        INTEGER NOT NULL DEFAULT 0,
				attempts           INTEGER NOT NULL DEFAULT 0,

				-- A deferral is not a retry: the job was never attempted because
				-- the dependency's circuit was open, so it must not spend attempts.
				-- Counting deferrals separately keeps the two budgets independent:
				-- a job can wait out a long outage and still arrive at the upstream
				-- with its full retry budget intact, while the cap stops an
				-- upstream that never returns from cycling jobs indefinitely.
				deferrals          INTEGER NOT NULL DEFAULT 0,

				-- claim_epoch is the lease generation: ClaimJob bumps it on every
				-- claim so a worker that gets swept-and-reclaimed can detect (via
				-- RenewLease) that it no longer owns the job and must stop before
				-- double-billing the fresh owner's work.
				claim_epoch        BIGINT NOT NULL DEFAULT 0,

				-- A content memory-first convergence run recycles exact/near-exact
				-- matches before paying for AI. via_tm/via_ai carry that split so
				-- the convergence produce emitter can report a truthful
				-- "content memory N · AI M".
				via_tm             INTEGER NOT NULL DEFAULT 0,
				via_ai             INTEGER NOT NULL DEFAULT 0,

				-- The authenticated caller at enqueue, empty for platform-initiated
				-- jobs; failure summons routes on it.
				created_by         TEXT NOT NULL DEFAULT '',

				error              TEXT NOT NULL DEFAULT '',
				created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			ALTER TABLE translation_jobs ADD COLUMN IF NOT EXISTS stream TEXT NOT NULL DEFAULT '';
			ALTER TABLE translation_jobs ADD COLUMN IF NOT EXISTS created_by TEXT NOT NULL DEFAULT '';
			CREATE INDEX IF NOT EXISTS idx_jobs_workspace ON translation_jobs(workspace_slug, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_jobs_status ON translation_jobs(status);
			CREATE INDEX IF NOT EXISTS idx_jobs_push_id ON translation_jobs(push_id) WHERE push_id != '';
			CREATE INDEX IF NOT EXISTS idx_jobs_workspace_id ON translation_jobs(workspace_id) WHERE workspace_id != '';
			-- Partial index over the (status, updated_at) columns the stale-job
			-- sweeper scans so recovery stays cheap as the jobs table grows.
			CREATE INDEX IF NOT EXISTS idx_jobs_processing_updated
				ON translation_jobs(updated_at) WHERE status = 'processing';
		`,
	},
	{
		Version:     11,
		Description: "record what a push's review governance refused",
		SQL: `
			-- What a push carried and the platform did not accept: the
			-- approvals the pusher was not entitled to make. The
			-- commit is answered with 202 and applied by a worker, so the
			-- refusal happens after the producer's request is over, and the job
			-- row is where the producer reads it back from.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS governance_report TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     12,
		Description: "rename translation_jobs.via_tm to via_memory",
		SQL: `
			-- The baseline creates via_tm; this renames it. The guard keeps the
			-- migration replayable over a schema that already carries
			-- via_memory, which is what a cleared ledger replays against.
			DO $$
			BEGIN
				IF EXISTS (
					SELECT 1 FROM information_schema.columns
					WHERE table_schema = current_schema()
					  AND table_name = 'translation_jobs'
					  AND column_name = 'via_tm'
				) THEN
					ALTER TABLE translation_jobs RENAME COLUMN via_tm TO via_memory;
				END IF;
			END $$;
		`,
	},
	{
		Version:     13,
		Description: "record what a push's terms and context ledger parts did",
		SQL: `
			-- A push applies its content, its terminology edits and its
			-- context ledger objects in one transaction on the worker, after
			-- the commit was answered with 202. What the terms and ledger
			-- parts amounted to (concepts applied, the change-set proposed,
			-- the operations stored) is written here for the producer to read
			-- back, as governance_report is.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS parts_report TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     14,
		Description: "the one block a re-draft job drafts",
		SQL: `
			-- A re-draft asks for one block of an item to be drafted again
			-- into one language (TranslationJob.RedraftBlock). Empty for
			-- every other job, which is every row written before this.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS redraft_block TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     15,
		Description: "whose a job's failure is",
		SQL: `
			-- The class of the failure in error (resilience.FailureClass):
			-- '' for the platform's own, platform_ai, ai_rejected or
			-- workspace_ai. Decided from the error's types where the job
			-- failed, so nothing downstream parses a provider's text.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS error_class TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     16,
		Description: "the platform's AI outage state",
		SQL: `
			-- One row: whether the platform's AI service is refusing work for
			-- a reason that is the platform's (resilience.FailurePlatformAI).
			-- Every server and worker reads and claims it, so an outage is
			-- alerted once, probed by one process at a time, and its paused
			-- runs resumed at a pace the whole platform shares (AIOutageStore).
			-- Times are the database's clock, the one every process compares.
			CREATE TABLE IF NOT EXISTS ai_outage (
				id             SMALLINT PRIMARY KEY CHECK (id = 1),
				-- NULL while the service works.
				started_at     TIMESTAMPTZ,
				-- Set when a job met an account-level refusal and the outage
				-- is not yet confirmed; a probe confirms or clears it.
				suspected_at   TIMESTAMPTZ,
				last_error     TEXT NOT NULL DEFAULT '',
				paused_runs    INT NOT NULL DEFAULT 0,
				alerted_at     TIMESTAMPTZ,
				probes         INT NOT NULL DEFAULT 0,
				next_probe_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				next_resume_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			INSERT INTO ai_outage (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
		`,
	},
	{
		Version:     17,
		Description: "the convergence run a translation job was queued for",
		SQL: `
			-- The run a convergence pass queued the job for; empty for every
			-- other job, which is every row written before this. A job of a
			-- run that has ended does not run (draft_scope.go).
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS run_id TEXT NOT NULL DEFAULT '';
			-- A draft job is looked up by its item and language among the
			-- jobs waiting or running, to join a queued one and to keep two
			-- from translating the same item at once.
			CREATE INDEX IF NOT EXISTS idx_translation_jobs_scope_active
				ON translation_jobs(project_id, item_name, target_locale)
				WHERE status IN ('queued', 'processing');
		`,
	},
	{
		Version:     18,
		Description: "drop the convergence run of a translation job",
		SQL: `
			-- Jobs are keyed by their draft scope (project, stream, item and
			-- language); no worker reads the run a job was queued for.
			ALTER TABLE translation_jobs DROP COLUMN IF EXISTS run_id;
		`,
	},
	{
		Version:     19,
		Description: "count a workspace's queued and running translation jobs",
		SQL: `
			-- A claim compares the jobs its workspace runs with the jobs other
			-- workspaces run and have waiting (fair_share.go), on every claim.
			CREATE INDEX IF NOT EXISTS idx_translation_jobs_workspace_active
				ON translation_jobs(status, workspace_slug)
				WHERE status IN ('queued', 'processing');
		`,
	},
	{
		Version:     20,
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
			ALTER TABLE IF EXISTS translation_jobs ALTER COLUMN item_name TYPE TEXT COLLATE "C";
		`,
	},
	{
		Version:     21,
		Description: "the edition a re-draft may replace",
		SQL: `
			-- The edition a re-draft names (TranslationJob.RedraftEdition)
			-- and whether the requester held review permission for its
			-- language when they asked (RedraftCleared). Only a cleared
			-- re-draft may replace an approved translation, and only in that
			-- edition. Every row written before this reads as not cleared.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS redraft_edition TEXT NOT NULL DEFAULT '',
				ADD COLUMN IF NOT EXISTS redraft_cleared BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     22,
		Description: "when a queued job's message was last sent again",
		SQL: `
			-- When a worker last sent a queued job's message again without
			-- claiming it: a claim held at its workspace's share, or a job
			-- whose wait held such a claim (fair_share.go). With updated_at
			-- it tells a queued job whose message is moving from one that
			-- may have none. NULL: never sent again.
			ALTER TABLE translation_jobs ADD COLUMN IF NOT EXISTS resent_at TIMESTAMPTZ;
		`,
	},
	{
		Version:     23,
		Description: "whether a job's failure was a provider's used-up quota",
		SQL: `
			-- Beside error_class, which says whose account refused: TRUE when
			-- the AI provider refused for a used-up quota, read from its typed
			-- error (resilience.IsProviderQuota). Every row written before
			-- this reads as no quota.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS error_quota BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     24,
		Description: "whether a job only recycles from content memory",
		SQL: `
			-- TRUE for a job queued while an AI budget gate refused drafting:
			-- it recycles what content memory holds and calls no provider.
			-- Every row written before this drafts as before.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS recycle_only BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     25,
		Description: "the access state a re-draft was permitted at",
		SQL: `
			-- The access state the block of a re-draft had when somebody asked
			-- for it (TranslationJob.RedraftAccess). The worker writes the
			-- draft only while the block still has that state. A row written
			-- before this was not judged by the state and reads as open, so it
			-- writes to no restricted or published block.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS redraft_access TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     26,
		Description: "list a workspace's jobs by its id",
		SQL: `
			-- Some jobs name their workspace by its address alone. They get its
			-- id, so that a list by id finds them after the address changes. A
			-- database that holds jobs and no accounts has no workspaces table.
			DO $$
			BEGIN
				IF to_regclass('workspaces') IS NOT NULL THEN
					UPDATE translation_jobs j SET workspace_id = w.id
					FROM workspaces w
					WHERE j.workspace_id = '' AND j.workspace_slug = w.slug;
				END IF;
			END $$;
			CREATE INDEX IF NOT EXISTS idx_translation_jobs_workspace_created
				ON translation_jobs(workspace_id, created_at DESC);
		`,
	},
	{
		Version:     27,
		Description: "what a job's drafts are written without",
		SQL: `
			-- One line for each thing that is bound at the item and does not
			-- govern the job's drafts (TranslationJob.LeftOut). Empty when the
			-- drafts had their whole context, and in every row written before
			-- this.
			ALTER TABLE translation_jobs
				ADD COLUMN IF NOT EXISTS left_out TEXT NOT NULL DEFAULT '';
		`,
	},
}

// jobStore implements JobStore using PostgreSQL.
type jobStore struct {
	db *storage.PgDB
}

// NewJobStore creates a PostgreSQL-backed JobStore.
// It runs migrations to ensure the translation_jobs table exists.
func NewJobStore(db *storage.PgDB) (JobStore, error) {
	if err := storage.MigratePostgresNS(db, "jobs_schema_migrations", JobMigrations); err != nil {
		return nil, fmt.Errorf("migrate job schema: %w", err)
	}
	return &jobStore{db: db}, nil
}

func (s *jobStore) CreateJob(ctx context.Context, job *TranslationJob) error {
	return insertJob(ctx, s.db, job)
}

// execer is what insertJob writes through: the pool or a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertJob(ctx context.Context, db execer, job *TranslationJob) error {
	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = StatusQueued
	}

	_, err := db.ExecContext(ctx,
		`INSERT INTO translation_jobs
			(id, workspace_slug, project_id, item_name, target_locale, provider_config_id,
			 model, push_id, step_id, status, progress, total_blocks, done_blocks, tokens_used, error, created_at, updated_at, workspace_id, via_memory, via_ai, stream, created_by, redraft_block, redraft_edition, redraft_cleared, recycle_only, redraft_access)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)`,
		job.ID, job.WorkspaceSlug, job.ProjectID, job.ItemName, job.TargetLocale,
		job.ProviderConfigID, job.Model, job.PushID, job.StepID, string(job.Status), job.Progress, job.TotalBlocks,
		job.DoneBlocks, job.TokensUsed, job.Error, now, now, job.WorkspaceID, job.ViaMemory, job.ViaAI, job.Stream, job.CreatedBy, job.RedraftBlock, job.RedraftEdition, job.RedraftCleared, job.RecycleOnly, job.RedraftAccess)
	if err != nil {
		return fmt.Errorf("insert job: %w", err)
	}
	return nil
}

func (s *jobStore) GetJob(ctx context.Context, id string) (*TranslationJob, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_slug, project_id, item_name, target_locale,
				provider_config_id, model, push_id, step_id, status, progress, total_blocks, done_blocks,
				tokens_used, error, created_at, updated_at, workspace_id, via_memory, via_ai, stream, created_by, redraft_block, redraft_edition, redraft_cleared, error_class, error_quota, recycle_only, redraft_access, left_out
		 FROM translation_jobs WHERE id = $1`, id)
	return scanJob(row)
}

func (s *jobStore) ListJobs(ctx context.Context, workspaceID string, projectIDs []string, limit int) ([]*TranslationJob, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_slug, project_id, item_name, target_locale,
				provider_config_id, model, push_id, step_id, status, progress, total_blocks, done_blocks,
				tokens_used, error, created_at, updated_at, workspace_id, via_memory, via_ai, stream, created_by, redraft_block, redraft_edition, redraft_cleared, error_class, error_quota, recycle_only, redraft_access, left_out
		 FROM translation_jobs
		 WHERE workspace_id = $1 AND ($2::text[] IS NULL OR project_id = ANY($2))
		 ORDER BY created_at DESC
		 LIMIT $3`, workspaceID, projectIDs, limit)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (s *jobStore) UpdateJobProgress(ctx context.Context, id string, epoch int64, doneBlocks, totalBlocks int) error {
	progress := 0
	if totalBlocks > 0 {
		progress = doneBlocks * 100 / totalBlocks
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET done_blocks = $1, total_blocks = $2, progress = $3, updated_at = NOW()
		 WHERE id = $4 AND status = 'processing' AND claim_epoch = $5`,
		doneBlocks, totalBlocks, progress, id, epoch)
	if err != nil {
		return fmt.Errorf("update job progress: %w", err)
	}
	return nil
}

func (s *jobStore) UpdateJobMemorySplit(ctx context.Context, id string, epoch int64, viaMemory, viaAI int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET via_memory = $1, via_ai = $2, updated_at = NOW()
		 WHERE id = $3 AND status = 'processing' AND claim_epoch = $4`,
		viaMemory, viaAI, id, epoch)
	if err != nil {
		return fmt.Errorf("update job tm split: %w", err)
	}
	return nil
}

func (s *jobStore) AddJobTokens(ctx context.Context, id string, tokens int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs SET tokens_used = tokens_used + $1 WHERE id = $2`, tokens, id)
	if err != nil {
		return fmt.Errorf("add the tokens of a job: %w", err)
	}
	return nil
}

func (s *jobStore) UpdateJobLeftOut(ctx context.Context, id string, epoch int64, leftOut []string) error {
	// The column holds a reason on each line, and the text of an error in one can
	// hold line breaks.
	lines := make([]string, len(leftOut))
	for i, why := range leftOut {
		lines[i] = strings.Join(strings.Fields(why), " ")
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET left_out = $1, updated_at = NOW()
		 WHERE id = $2 AND status = 'processing' AND claim_epoch = $3`,
		strings.Join(lines, "\n"), id, epoch)
	if err != nil {
		return fmt.Errorf("update what a job leaves out: %w", err)
	}
	return nil
}

func (s *jobStore) ClaimJob(ctx context.Context, id string) (bool, int64, error) {
	return claimJob(ctx, s.db, id)
}

func claimJob(ctx context.Context, r storage.Runner, id string) (bool, int64, error) {
	var epoch int64
	err := r.QueryRowContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'processing', claim_epoch = claim_epoch + 1, updated_at = NOW()
		 WHERE id = $1 AND status = 'queued'
		   AND NOT (`+draftJob+` AND `+draftSiblingIn("processing")+`)
		 RETURNING claim_epoch`, id).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		// Not queued (already processing/terminal): another worker won. Or
		// a draft job of the same item and language is being translated:
		// its worker enqueues this one when it ends (draft_scope.go).
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("claim job: %w", err)
	}
	return true, epoch, nil
}

func (s *jobStore) RenewLease(ctx context.Context, id string, epoch int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs SET updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $2`, id, epoch)
	if err != nil {
		return false, fmt.Errorf("renew lease: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *jobStore) RetryOrFail(ctx context.Context, id string, epoch int64, maxAttempts int, errMsg string) (bool, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	// A single statement increments attempts and, in the same row, decides
	// whether there is budget left: with budget it goes back to 'queued' (so a
	// redelivery can re-claim it), otherwise it is marked 'failed'. RETURNING
	// reflects the post-update row, so `status = 'queued'` is the retry verdict.
	// The `status = 'processing'` guard makes a race with a completing worker a
	// no-op (ErrNoRows → no retry), and the claim_epoch guard makes a STALE
	// worker's transient error a no-op so it cannot requeue (duplicate-run) the
	// fresh owner's in-flight job or eat its retry budget.
	var requeued bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE translation_jobs
		 SET attempts = attempts + 1,
		     status = CASE WHEN attempts + 1 >= $2 THEN 'failed'
		                   WHEN `+draftJob+` AND `+draftSiblingIn("queued")+` THEN 'completed'
		                   ELSE 'queued' END,
		     error  = CASE WHEN attempts + 1 >= $2 THEN $3
		                   WHEN `+draftJob+` AND `+draftSiblingIn("queued")+` THEN '`+supersededDraft+`'
		                   ELSE error END,
		     updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $4
		 RETURNING status = 'queued'`,
		id, maxAttempts, errMsg, epoch).Scan(&requeued)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("retry-or-fail job: %w", err)
	}
	return requeued, nil
}

func (s *jobStore) DeferJob(ctx context.Context, id string, epoch int64, maxDeferrals int, errMsg string) (bool, error) {
	if maxDeferrals < 1 {
		maxDeferrals = 1
	}
	// Increment deferrals without consuming attempts. Status and epoch guards
	// prevent a stale worker from deferring another worker's job.
	var requeued bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE translation_jobs
		 SET deferrals = deferrals + 1,
		     status = CASE WHEN deferrals + 1 >= $2 THEN 'failed'
		                   WHEN `+draftJob+` AND `+draftSiblingIn("queued")+` THEN 'completed'
		                   ELSE 'queued' END,
		     error  = CASE WHEN deferrals + 1 >= $2 THEN $3
		                   WHEN `+draftJob+` AND `+draftSiblingIn("queued")+` THEN '`+supersededDraft+`'
		                   ELSE error END,
		     updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $4
		 RETURNING status = 'queued'`,
		id, maxDeferrals, errMsg, epoch).Scan(&requeued)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("defer job: %w", err)
	}
	return requeued, nil
}

func (s *jobStore) SweepStaleProcessing(ctx context.Context, olderThan time.Duration, maxAttempts int) ([]string, int, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	cutoff := time.Now().UTC().Add(-olderThan)

	// Phase 1: requeue stalled jobs that still have retry budget.
	// A stranded 'queued' row is swept too: an enqueue that failed after the
	// row was written leaves a job nobody will deliver. Re-enqueueing one that
	// is merely waiting is harmless, because ClaimJob admits one worker, and it
	// spends no budget, so a long backlog drains instead of failing.

	// A queued row whose message a worker sent again within olderThan
	// (resent_at, a hold) is not stranded and is left alone, so a held
	// backlog collects no extra messages. resent_at is written by the
	// database clock, so it is compared with that clock.

	// A stalled draft job whose item and language have another job queued is
	// closed: the queued one reads the item's blocks when it runs.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'completed', error = '`+supersededDraft+`', updated_at = NOW()
		 WHERE status = 'processing' AND updated_at < $1
		   AND `+draftJob+` AND `+draftSiblingIn("queued"),
		cutoff); err != nil {
		return nil, 0, fmt.Errorf("sweep superseded draft jobs: %w", err)
	}
	rows, err := s.db.QueryContext(ctx,
		`UPDATE translation_jobs
		 SET attempts = attempts + CASE WHEN status = 'processing' THEN 1 ELSE 0 END,
		     status = 'queued', updated_at = NOW()
		 WHERE updated_at < $1
		   AND ((status = 'queued' AND (resent_at IS NULL OR resent_at < NOW() - make_interval(secs => $3)))
		        OR (status = 'processing' AND attempts + 1 < $2))
		 RETURNING id`,
		cutoff, maxAttempts, olderThan.Seconds())
	if err != nil {
		return nil, 0, fmt.Errorf("sweep requeue stale jobs: %w", err)
	}
	var requeued []string
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("scan requeued job id: %w", scanErr)
		}
		requeued = append(requeued, id)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return nil, 0, fmt.Errorf("iterate requeued jobs: %w", rowsErr)
	}
	_ = rows.Close()

	// Phase 2: fail stalled jobs that have exhausted their retry budget. The
	// attempts predicate is disjoint from phase 1, so the two never overlap.
	res, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'failed', attempts = attempts + 1,
		     error = 'stalled before completion; exceeded max attempts', updated_at = NOW()
		 WHERE status = 'processing' AND updated_at < $1 AND attempts + 1 >= $2`,
		cutoff, maxAttempts)
	if err != nil {
		return requeued, 0, fmt.Errorf("sweep fail exhausted jobs: %w", err)
	}
	failed, _ := res.RowsAffected()
	return requeued, int(failed), nil
}

func (s *jobStore) RevertSweepRequeue(ctx context.Context, id string, staleThreshold time.Duration) error {
	// Age updated_at comfortably past the sweep cutoff (NOW() - staleThreshold) so
	// the next sweep's `updated_at < cutoff` predicate re-selects this row. Undo
	// the sweep's attempts+1 (GREATEST guards against underflow) so a failed
	// enqueue never eats retry budget. status='queued' guard: a no-op if a worker
	// already re-claimed the row (it then owns a lease and must not be disturbed).
	stale := time.Now().UTC().Add(-staleThreshold - time.Minute)
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'processing', attempts = GREATEST(attempts - 1, 0), updated_at = $2
		 WHERE id = $1 AND status = 'queued'`,
		id, stale)
	if err != nil {
		return fmt.Errorf("revert sweep requeue: %w", err)
	}
	return nil
}

func (s *jobStore) UpdateJobStatus(ctx context.Context, id string, status JobStatus, errMsg string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = $1, error = $2, updated_at = NOW()
		 WHERE id = $3`,
		string(status), errMsg, id)
	if err != nil {
		return fmt.Errorf("update job status: %w", err)
	}
	return nil
}

// SetPushGovernance records the push gate's refusals on the job row.
func (s *jobStore) SetPushGovernance(ctx context.Context, jobID, report string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs SET governance_report = $1, updated_at = NOW() WHERE id = $2`,
		report, jobID)
	if err != nil {
		return fmt.Errorf("record push governance: %w", err)
	}
	return nil
}

// pushJobsFilter selects the jobs of one push. The index on a job's push,
// idx_jobs_push_id, covers only jobs with one, so the filter states that the
// push id is not empty; without that a generic plan cannot take the index.
const pushJobsFilter = `push_id = $1 AND push_id <> ''`

// PushGovernance reads back what a push's review gate refused. The report is
// written by the ingest job, the first job a push creates, so the read names
// that row rather than whichever of the push's jobs sorts first.
func (s *jobStore) PushGovernance(ctx context.Context, pushID string) (string, error) {
	var report string
	err := s.db.QueryRowContext(ctx,
		`SELECT governance_report FROM translation_jobs
		 WHERE `+pushJobsFilter+` AND item_name = $2 AND governance_report <> ''
		 LIMIT 1`, pushID, SyncPushItemName).Scan(&report)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read push governance: %w", err)
	}
	return report, nil
}

// SetPushParts records what a push's terms and ledger parts did on the job row.
func (s *jobStore) SetPushParts(ctx context.Context, jobID, report string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs SET parts_report = $1, updated_at = NOW() WHERE id = $2`,
		report, jobID)
	if err != nil {
		return fmt.Errorf("record push parts: %w", err)
	}
	return nil
}

// PushParts reads back what a push's terms and ledger parts did, from the
// ingest job's row.
func (s *jobStore) PushParts(ctx context.Context, pushID string) (string, error) {
	var report string
	err := s.db.QueryRowContext(ctx,
		`SELECT parts_report FROM translation_jobs
		 WHERE `+pushJobsFilter+` AND item_name = $2 AND parts_report <> ''
		 LIMIT 1`, pushID, SyncPushItemName).Scan(&report)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read push parts: %w", err)
	}
	return report, nil
}

func (s *jobStore) CompleteJob(ctx context.Context, id string, epoch int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'completed', error = '', error_class = '', error_quota = FALSE, updated_at = NOW()
		 WHERE id = $1 AND status = 'processing' AND claim_epoch = $2`, id, epoch)
	if err != nil {
		return false, fmt.Errorf("complete job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *jobStore) CancelJob(ctx context.Context, id, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'failed', error = $1, claim_epoch = claim_epoch + 1, updated_at = NOW()
		 WHERE id = $2 AND status IN ('queued', 'processing')`,
		reason, id)
	if err != nil {
		return false, fmt.Errorf("cancel job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *jobStore) FailJob(ctx context.Context, id string, epoch int64, errMsg string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs
		 SET status = 'failed', error = $1, updated_at = NOW()
		 WHERE id = $2 AND status = 'processing' AND claim_epoch = $3`,
		errMsg, id, epoch)
	if err != nil {
		return false, fmt.Errorf("fail job: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *jobStore) DeleteJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM translation_jobs WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete job: %w", err)
	}
	return nil
}

func (s *jobStore) MarkResent(ctx context.Context, id string) (bool, error) {
	return s.changedJob(ctx, "mark job sent again", markResentSQL, id)
}

func (s *jobStore) DeleteUnsentJob(ctx context.Context, id string) (bool, error) {
	return s.changedJob(ctx, "delete unsent job",
		`DELETE FROM translation_jobs WHERE id = $1 AND status = 'queued' AND resent_at IS NULL`, id)
}

// changedJob runs a statement on job id, and reports whether it applied.
func (s *jobStore) changedJob(ctx context.Context, what, statement, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, statement, id)
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n > 0, nil
}

func (s *jobStore) SetErrorClass(ctx context.Context, id, class string, quota bool) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE translation_jobs SET error_class = $1, error_quota = $2 WHERE id = $3`, class, quota, id); err != nil {
		return fmt.Errorf("set error class: %w", err)
	}
	return nil
}

func (s *jobStore) DeleteUnstartedPushJobs(ctx context.Context, pushID string) (int, error) {
	if pushID == "" {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM translation_jobs
		 WHERE `+pushJobsFilter+`
		   AND (status = 'queued'
		        OR (status = 'failed' AND error LIKE 'skipped:%' AND done_blocks = 0))`, pushID)
	if err != nil {
		return 0, fmt.Errorf("delete unstarted push jobs: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *jobStore) ListJobsByPushID(ctx context.Context, pushID string) ([]*TranslationJob, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_slug, project_id, item_name, target_locale,
				provider_config_id, model, push_id, step_id, status, progress, total_blocks, done_blocks,
				tokens_used, error, created_at, updated_at, workspace_id, via_memory, via_ai, stream, created_by, redraft_block, redraft_edition, redraft_cleared, error_class, error_quota, recycle_only, redraft_access, left_out
		 FROM translation_jobs
		 WHERE `+pushJobsFilter+`
		 ORDER BY created_at ASC`, pushID)
	if err != nil {
		return nil, fmt.Errorf("list jobs by push_id: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (s *jobStore) CountActivePushApplies(ctx context.Context, projectID, stream string) (int, error) {
	if stream == "" {
		stream = "main"
	}
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM translation_jobs
		 WHERE project_id = $1 AND item_name = $2 AND status IN ($3, $4)
		   AND COALESCE(NULLIF(stream, ''), 'main') = $5`,
		projectID, SyncPushItemName, string(StatusQueued), string(StatusProcessing), stream).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count active push applies: %w", err)
	}
	return n, nil
}

// ProjectChecks starts and finds the project-wide checks of a stream. The
// PostgreSQL job store implements it.
type ProjectChecks interface {
	// ActiveProjectCheck returns the id of the oldest project-wide check of
	// the project's stream that is queued or running, or "" when none is.
	ActiveProjectCheck(ctx context.Context, projectID, stream string) (string, error)
	// CreateProjectCheck stores a check of a stream (NewProjectCheckJob) and
	// returns its id. While another check of the stream is queued or running it
	// stores nothing and returns that one's id and false.
	CreateProjectCheck(ctx context.Context, job *TranslationJob) (id string, created bool, err error)
	// ProjectCheckFailedSince reports whether the newest check of the stream
	// started since then failed.
	ProjectCheckFailedSince(ctx context.Context, workspaceID, projectID, stream string, since time.Time) (bool, error)
}

var _ ProjectChecks = (*jobStore)(nil)

// ActiveProjectCheck implements ProjectChecks.
func (s *jobStore) ActiveProjectCheck(ctx context.Context, projectID, stream string) (string, error) {
	return activeProjectCheck(ctx, s.db, projectID, stream)
}

// rowQuerier is what one row is read through: the pool or a transaction.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func activeProjectCheck(ctx context.Context, db rowQuerier, projectID, stream string) (string, error) {
	if stream == "" {
		stream = "main"
	}
	var id string
	err := db.QueryRowContext(ctx,
		`SELECT id FROM translation_jobs
		 WHERE project_id = $1 AND item_name = $2 AND status IN ($3, $4)
		   AND COALESCE(NULLIF(stream, ''), 'main') = $5
		 ORDER BY created_at, id LIMIT 1`,
		projectID, ProjectCheckItemName, string(StatusQueued), string(StatusProcessing), stream).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find an active project check: %w", err)
	}
	return id, nil
}

// CreateProjectCheck implements ProjectChecks. A lock on the stream's checks
// lets one caller look and store at a time.
func (s *jobStore) CreateProjectCheck(ctx context.Context, job *TranslationJob) (string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, fmt.Errorf("create a project check: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		ProjectCheckItemName+"/"+job.ProjectID+"/"+job.Stream); err != nil {
		return "", false, fmt.Errorf("create a project check: %w", err)
	}
	active, err := activeProjectCheck(ctx, tx, job.ProjectID, job.Stream)
	if err != nil || active != "" {
		return active, false, err
	}
	if err := insertJob(ctx, tx, job); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("create a project check: %w", err)
	}
	return job.ID, true, nil
}

// ProjectCheckFailedSince implements ProjectChecks.
func (s *jobStore) ProjectCheckFailedSince(ctx context.Context, workspaceID, projectID, stream string, since time.Time) (bool, error) {
	if stream == "" {
		stream = "main"
	}
	var status string
	err := s.db.QueryRowContext(ctx,
		`SELECT status FROM translation_jobs
		 WHERE workspace_id = $1 AND created_at >= $2
		   AND project_id = $3 AND item_name = $4 AND COALESCE(NULLIF(stream, ''), 'main') = $5
		 ORDER BY created_at DESC, id DESC LIMIT 1`,
		workspaceID, since.UTC(), projectID, ProjectCheckItemName, stream).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find the last project check: %w", err)
	}
	return status == string(StatusFailed), nil
}

// lines are the lines of a text column, none for an empty one.
func lines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// scanJob scans a single TranslationJob from a sql.Row.
func scanJob(row *sql.Row) (*TranslationJob, error) {
	var j TranslationJob
	var status, leftOut string
	err := row.Scan(
		&j.ID, &j.WorkspaceSlug, &j.ProjectID, &j.ItemName, &j.TargetLocale,
		&j.ProviderConfigID, &j.Model, &j.PushID, &j.StepID, &status, &j.Progress, &j.TotalBlocks, &j.DoneBlocks,
		&j.TokensUsed, &j.Error, &j.CreatedAt, &j.UpdatedAt, &j.WorkspaceID, &j.ViaMemory, &j.ViaAI, &j.Stream, &j.CreatedBy, &j.RedraftBlock, &j.RedraftEdition, &j.RedraftCleared, &j.ErrorClass, &j.ErrorQuota, &j.RecycleOnly, &j.RedraftAccess, &leftOut)
	if err != nil {
		return nil, fmt.Errorf("scan job: %w", err)
	}
	j.Status = JobStatus(status)
	j.LeftOut = lines(leftOut)
	return &j, nil
}

// scanJobs scans multiple TranslationJob rows.
func scanJobs(rows *sql.Rows) ([]*TranslationJob, error) {
	var result []*TranslationJob
	for rows.Next() {
		var j TranslationJob
		var status, leftOut string
		err := rows.Scan(
			&j.ID, &j.WorkspaceSlug, &j.ProjectID, &j.ItemName, &j.TargetLocale,
			&j.ProviderConfigID, &j.Model, &j.PushID, &j.StepID, &status, &j.Progress, &j.TotalBlocks, &j.DoneBlocks,
			&j.TokensUsed, &j.Error, &j.CreatedAt, &j.UpdatedAt, &j.WorkspaceID, &j.ViaMemory, &j.ViaAI, &j.Stream, &j.CreatedBy, &j.RedraftBlock, &j.RedraftEdition, &j.RedraftCleared, &j.ErrorClass, &j.ErrorQuota, &j.RecycleOnly, &j.RedraftAccess, &leftOut)
		if err != nil {
			return nil, fmt.Errorf("scan job row: %w", err)
		}
		j.Status = JobStatus(status)
		j.LeftOut = lines(leftOut)
		result = append(result, &j)
	}
	return result, rows.Err()
}

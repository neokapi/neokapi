package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey"
)

// QuotaStore tracks AI token usage per workspace and project.
//
// Accounting model (Epic 004, hybrid AI providers and credits):
//
//   - Credits (bowrain/billing) are the single user-facing ledger. The monthly
//     plan allowance + purchased top-up packs are what a workspace spends, sees,
//     and is billed on. Deduction happens via billing.UsageHooks.DeductTokens.
//   - This QuotaStore (the ai_usage / ai_quotas tables) is an INTERNAL ABUSE
//     CAP, not a product meter. RecordUsage keeps a full record of every AI call
//     (including bring-your-own-key calls, which burn no credits) and CheckQuota
//     enforces a hard monthly token ceiling (DefaultMonthlyQuota) to bound
//     runaway or abusive usage. It is never surfaced as the spendable balance.
//
// Every call is recorded, on the platform's key and on a key of the workspace.
// The default ceiling leaves out the calls that credits pay for, in a workspace
// whose credits limit them (CreditLimits). A limit in ai_quotas counts every
// call, and so does the default in a workspace without such credits.
type QuotaStore interface {
	// CheckQuota returns the remaining tokens for the workspace with the id
	// (across all models). A negative remaining means over quota. Projects
	// nobody has claimed have no workspace: their id is empty, and they share
	// one limit.
	CheckQuota(ctx context.Context, workspaceID string) (int64, error)

	// RecordUsage records token usage for a translation job.
	RecordUsage(ctx context.Context, usage AIUsageRecord) error

	// GetUsageSummary returns usage summary for the workspace with the id in
	// the current billing period. It leaves the address to the caller.
	GetUsageSummary(ctx context.Context, workspaceID string) (*UsageSummary, error)
}

// AIUsageRecord represents a single AI API call's token usage.
type AIUsageRecord struct {
	WorkspaceID  string // empty for a project nobody has claimed
	ProjectID    string
	JobID        string
	Model        string
	Operation    string // e.g., "translate", "qa_check", "review", "entity_extract"
	PromptTokens int
	OutputTokens int
	TotalTokens  int
	// ReasoningTokens is the part of OutputTokens that the model used to
	// reason. It is logged and has no column.
	ReasoningTokens int
	// NoCredits is set for a call that credits do not pay for: one on the
	// workspace's own AI key, and one of the platform's own measurements. Such a
	// call counts for the workspace's monthly ceiling, and not for the limit of a
	// trial (CreditTokens).
	NoCredits bool
}

// UsageSummary has the tokens of a workspace that count for its monthly limit.
type UsageSummary struct {
	WorkspaceSlug   string    `json:"workspace_slug"`
	MonthlyLimit    int64     `json:"monthly_limit"`
	UsedTokens      int64     `json:"used_tokens"`
	RemainingTokens int64     `json:"remaining_tokens"`
	PeriodStart     time.Time `json:"period_start"`
}

// DefaultMonthlyQuota is the default monthly token ceiling per workspace. This
// is an INTERNAL ABUSE CAP, not the product ledger, credits (bowrain/billing)
// are the user-facing spend unit (Epic 004). It bounds the usage that credits do
// not: the calls on a key of the workspace, and every call of a workspace that
// has no limited credits.
const DefaultMonthlyQuota int64 = 10_000_000 // 10M tokens/month (abuse ceiling)

// QuotaMigrations is the AI-usage tracking schema as a single consolidated
// baseline.
//
// LEDGER, every version this subsystem has ever issued, now folded in:
//
//	1  create ai_usage table
//	2  add operation column to ai_usage
//	3  add workspace_id column to ai_usage for billing alignment
//
// CREATE includes the operation and workspace_id columns from versions 2 and 3.
//
// Baseline is version 4, above every number issued, so an existing database
// applies it once and any drift between its schema and its bookkeeping is
// repaired. Retired numbers are never reused.
//
// Version 5 indexes created_at alone, for the reads across every workspace
// in a time range (UsageReport).
//
// Version 6 adds the state the worker tasks share to stay under a provider's
// rate limits (AIRateLimiter) and the token reservations that keep jobs
// running at once from spending past a workspace's ceiling (ReserveQuota).
//
// Version 7 marks the usage that credits pay for (CreditTokens). A row from
// before it is not marked.
var QuotaMigrations = []storage.Migration{
	{
		Version:     4,
		Description: "ai usage baseline (folds 1-3)",
		SQL: `
			CREATE TABLE IF NOT EXISTS ai_usage (
				id              BIGSERIAL PRIMARY KEY,
				workspace_slug  TEXT NOT NULL,
				workspace_id    TEXT NOT NULL DEFAULT '',
				project_id      TEXT NOT NULL,
				job_id          TEXT NOT NULL DEFAULT '',
				model           TEXT NOT NULL,
				operation       TEXT NOT NULL DEFAULT '',
				prompt_tokens   INTEGER NOT NULL DEFAULT 0,
				output_tokens   INTEGER NOT NULL DEFAULT 0,
				total_tokens    INTEGER NOT NULL DEFAULT 0,
				created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_ai_usage_workspace_period
				ON ai_usage(workspace_slug, created_at);
			CREATE INDEX IF NOT EXISTS idx_ai_usage_operation
				ON ai_usage(workspace_slug, operation, created_at);
			CREATE INDEX IF NOT EXISTS idx_ai_usage_workspace_id
				ON ai_usage(workspace_id, created_at);

			CREATE TABLE IF NOT EXISTS ai_quotas (
				workspace_slug  TEXT PRIMARY KEY,
				workspace_id    TEXT NOT NULL DEFAULT '',
				monthly_limit   BIGINT NOT NULL DEFAULT 10000000,
				updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
		`,
	},
	{
		Version:     5,
		Description: "index ai usage by time",
		SQL:         `CREATE INDEX IF NOT EXISTS idx_ai_usage_created_at ON ai_usage(created_at);`,
	},
	{
		Version:     6,
		Description: "shared AI rate limits and quota reservations",
		SQL: `
			-- One row per provider key. The *_tat columns are the times the
			-- key's next request and next token may go; backoff_until is the
			-- pause a rate-limit refusal opened. rpm, tpm and concurrency
			-- override the key's default limits when set.
			CREATE TABLE IF NOT EXISTS ai_rate_limits (
				key             TEXT PRIMARY KEY,
				request_tat     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				token_tat       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				backoff_until   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				throttle_streak INT NOT NULL DEFAULT 0,
				rpm             INT,
				tpm             INT,
				concurrency     INT
			);
			-- A model call in flight; it expires if its task dies.
			CREATE TABLE IF NOT EXISTS ai_rate_leases (
				id         BIGSERIAL PRIMARY KEY,
				key        TEXT NOT NULL,
				expires_at TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_ai_rate_leases_key
				ON ai_rate_leases(key, expires_at);
			-- Tokens a running job has set aside against its workspace's
			-- ceiling before it spends them.
			CREATE TABLE IF NOT EXISTS ai_quota_reservations (
				id             BIGSERIAL PRIMARY KEY,
				workspace_slug TEXT NOT NULL,
				job_id         TEXT NOT NULL DEFAULT '',
				tokens         BIGINT NOT NULL,
				expires_at     TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_ai_quota_reservations_workspace
				ON ai_quota_reservations(workspace_slug, expires_at);
		`,
	},
	{
		Version:     7,
		Description: "ai usage that credits pay for",
		SQL:         `ALTER TABLE ai_usage ADD COLUMN IF NOT EXISTS spends_credits BOOLEAN NOT NULL DEFAULT FALSE;`,
	},
}

// CreditLimits is what the monthly ceiling reads of a workspace's credits.
// *billing.PgBillingStore implements it.
type CreditLimits interface {
	// LimitedByCredits reports whether the platform's AI stops for the workspace
	// when its credits are used.
	LimitedByCredits(ctx context.Context, workspaceID string) (bool, error)
}

// QuotaStoreDB implements QuotaStore using PostgreSQL.
// Exported because callers use the concrete type for additional methods
// beyond the QuotaStore interface (e.g., GetUsageByModel, RecordRunnerUsage).
type QuotaStoreDB struct {
	db      *storage.PgDB
	credits CreditLimits
}

// LeaveOutPaidCalls takes the calls that credits pay for out of the default
// monthly ceiling. Without it, the ceiling counts every call.
func (s *QuotaStoreDB) LeaveOutPaidCalls(credits CreditLimits) {
	s.credits = credits
}

// ceiling is the monthly token limit of a workspace.
type ceiling struct {
	key   string // the name of the workspace's rows
	limit int64
	// paidCalls is whether the calls that credits pay for count.
	paidCalls bool
}

// ceilingOf reads the limit of a workspace: its row in ai_quotas, or the default.
func (s *QuotaStoreDB) ceilingOf(ctx context.Context, workspaceID string) (ceiling, error) {
	key, err := s.key(ctx, workspaceID)
	if err != nil {
		return ceiling{}, err
	}
	c := ceiling{key: key, paidCalls: true}
	err = s.db.QueryRowContext(ctx,
		`SELECT monthly_limit FROM ai_quotas WHERE workspace_slug = $1`, key).Scan(&c.limit)
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ceiling{}, fmt.Errorf("get quota: %w", err)
	}
	c.limit = DefaultMonthlyQuota
	if s.credits != nil && workspaceID != "" {
		limited, err := s.credits.LimitedByCredits(ctx, workspaceID)
		if err != nil {
			return ceiling{}, fmt.Errorf("get quota: %w", err)
		}
		c.paidCalls = !limited
	}
	return c, nil
}

// used returns the tokens of this month that count for the limit.
func (s *QuotaStoreDB) used(ctx context.Context, c ceiling, periodStart time.Time) (int64, error) {
	var used int64
	if err := s.db.QueryRowContext(ctx, usedTokensSQL, c.key, periodStart, c.paidCalls).Scan(&used); err != nil {
		return 0, fmt.Errorf("sum usage: %w", err)
	}
	return used, nil
}

// usedTokensSQL sums the tokens since $2 that count for the limit of the rows $1.
// $3 is ceiling.paidCalls.
const usedTokensSQL = `SELECT COALESCE(SUM(total_tokens), 0) FROM ai_usage
	WHERE workspace_slug = $1 AND created_at >= $2 AND ($3 OR NOT spends_credits)`

// NewQuotaStore creates a PostgreSQL-backed QuotaStore.
func NewQuotaStore(db *storage.PgDB) (*QuotaStoreDB, error) {
	if err := storage.MigratePostgresNS(db, "quota_schema_migrations", QuotaMigrations); err != nil {
		return nil, fmt.Errorf("migrate quota schema: %w", err)
	}
	s := &QuotaStoreDB{db: db}
	if err := s.initRunnerSchema(); err != nil {
		return nil, fmt.Errorf("migrate runner schema: %w", err)
	}
	return s, nil
}

// key is the name of the workspace's rows in the workspace_slug columns.
func (s *QuotaStoreDB) key(ctx context.Context, workspaceID string) (string, error) {
	k, err := storekey.Of(ctx, storekey.In(s.db), workspaceID)
	return k.String(), err
}

func (s *QuotaStoreDB) CheckQuota(ctx context.Context, workspaceID string) (int64, error) {
	c, err := s.ceilingOf(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	used, err := s.used(ctx, c, currentPeriodStart())
	if err != nil {
		return 0, err
	}
	return c.limit - used, nil
}

// CreditTokens returns the tokens of this month's calls that credits pay for, and
// whether the workspace has a monthly limit of its own in ai_quotas. It implements
// billing.CreditUsage.
func (s *QuotaStoreDB) CreditTokens(ctx context.Context, workspaceID string) (tokens int64, ownLimit bool, err error) {
	key, err := s.key(ctx, workspaceID)
	if err != nil {
		return 0, false, err
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM ai_quotas WHERE workspace_slug = $1),
		        COALESCE(SUM(total_tokens), 0)
		   FROM ai_usage WHERE workspace_slug = $1 AND created_at >= $2 AND spends_credits`,
		key, currentPeriodStart()).Scan(&ownLimit, &tokens); err != nil {
		return 0, false, fmt.Errorf("sum the usage that credits pay for: %w", err)
	}
	return tokens, ownLimit, nil
}

// QuotaReserver sets tokens aside against a workspace's ceiling before a job
// spends them. CheckQuota alone lets jobs running at once each see the same
// remaining tokens and together spend past it; a reservation is counted as
// spent for every other job until it is released. *QuotaStoreDB implements it.
type QuotaReserver interface {
	// ReserveQuota sets tokens aside for jobID and returns QuotaReserved.
	// Nothing is set aside when the workspace has spent too much to cover
	// tokens (QuotaExhausted), or when it has not but other jobs hold the
	// rest (QuotaHeld), which they give back within a chunk.
	ReserveQuota(ctx context.Context, workspaceID, jobID string, tokens int64) (id int64, outcome QuotaOutcome, err error)
	// ReleaseQuota gives back a reservation. Its tokens are counted again
	// only as the usage the job recorded for them.
	ReleaseQuota(ctx context.Context, id int64) error
}

// QuotaOutcome is what a reservation came to.
type QuotaOutcome int

const (
	// QuotaReserved: the tokens are set aside.
	QuotaReserved QuotaOutcome = iota
	// QuotaHeld: the remainder would cover the tokens, but other jobs hold
	// it for chunks they are running.
	QuotaHeld
	// QuotaExhausted: the tokens spent this month leave less than asked.
	QuotaExhausted
)

// quotaReservationTTL bounds how long a reservation counts when the job that
// took it died before giving it back: longer than any chunk takes.
const quotaReservationTTL = 30 * time.Minute

// ReserveQuota implements QuotaReserver. The decision runs under a
// transaction-scoped advisory lock of the workspace, so two reservations of
// one workspace are decided one after the other, and every expiry is read
// against the database's clock.
func (s *QuotaStoreDB) ReserveQuota(ctx context.Context, workspaceID, jobID string, tokens int64) (int64, QuotaOutcome, error) {
	// Read before the transaction, which has a connection of its own.
	c, err := s.ceilingOf(ctx, workspaceID)
	if err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: %w", err)
	}
	key, limit := c.key, c.limit
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('ai_quota:' || $1, 0))`, key); err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM ai_quota_reservations WHERE workspace_slug = $1 AND expires_at <= NOW()`, key); err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: expire: %w", err)
	}
	var used, held int64
	if err := tx.QueryRowContext(ctx,
		`SELECT (`+usedTokensSQL+`),
		   (SELECT COALESCE(SUM(tokens), 0) FROM ai_quota_reservations
		     WHERE workspace_slug = $1)`,
		key, currentPeriodStart(), c.paidCalls).Scan(&used, &held); err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: sum: %w", err)
	}
	if limit-used < tokens {
		return 0, QuotaExhausted, nil
	}
	if limit-used-held < tokens {
		return 0, QuotaHeld, nil
	}
	var id int64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO ai_quota_reservations (workspace_slug, job_id, tokens, expires_at)
		 VALUES ($1, $2, $3, NOW() + make_interval(secs => $4)) RETURNING id`,
		key, jobID, tokens, quotaReservationTTL.Seconds()).Scan(&id); err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: insert: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, QuotaExhausted, fmt.Errorf("reserve quota: commit: %w", err)
	}
	return id, QuotaReserved, nil
}

// ReleaseQuota implements QuotaReserver.
func (s *QuotaStoreDB) ReleaseQuota(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ai_quota_reservations WHERE id = $1`, id); err != nil {
		return fmt.Errorf("release quota: %w", err)
	}
	return nil
}

func (s *QuotaStoreDB) RecordUsage(ctx context.Context, usage AIUsageRecord) error {
	if usage.ReasoningTokens > 0 {
		slog.InfoContext(ctx, "AI reasoning tokens", "operation", usage.Operation, "model", usage.Model,
			"job_id", usage.JobID, "output_tokens", usage.OutputTokens, "reasoning_tokens", usage.ReasoningTokens)
	}
	key, err := s.key(ctx, usage.WorkspaceID)
	if err != nil {
		return fmt.Errorf("record usage: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO ai_usage
			(workspace_slug, workspace_id, project_id, job_id, model, operation, prompt_tokens, output_tokens, total_tokens, spends_credits)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		key, usage.WorkspaceID, usage.ProjectID, usage.JobID, usage.Model, usage.Operation,
		usage.PromptTokens, usage.OutputTokens, usage.TotalTokens, !usage.NoCredits)
	if err != nil {
		return fmt.Errorf("record usage: %w", err)
	}
	return nil
}

func (s *QuotaStoreDB) GetUsageSummary(ctx context.Context, workspaceID string) (*UsageSummary, error) {
	c, err := s.ceilingOf(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	periodStart := currentPeriodStart()
	used, err := s.used(ctx, c, periodStart)
	if err != nil {
		return nil, err
	}
	return &UsageSummary{
		MonthlyLimit:    c.limit,
		UsedTokens:      used,
		RemainingTokens: c.limit - used,
		PeriodStart:     periodStart,
	}, nil
}

// ModelUsage summarizes token usage for a specific model and operation.
type ModelUsage struct {
	Model        string `json:"model"`
	Operation    string `json:"operation"`
	PromptTokens int64  `json:"prompt_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	TotalTokens  int64  `json:"total_tokens"`
	CallCount    int64  `json:"call_count"`
}

// GetUsageByModel returns token usage grouped by model and operation for the
// workspace with id workspaceID. A row is matched by its workspace id, and a
// legacy row recorded with no workspace id by the workspace's key.
func (s *QuotaStoreDB) GetUsageByModel(ctx context.Context, workspaceID string, from, to time.Time) ([]ModelUsage, error) {
	key, err := s.key(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT model, operation,
			COALESCE(SUM(prompt_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(total_tokens), 0),
			COUNT(*)
		 FROM ai_usage
		 WHERE (workspace_id = $1 OR (workspace_id = '' AND workspace_slug = $4))
		   AND created_at >= $2 AND created_at < $3
		 GROUP BY model, operation
		 ORDER BY SUM(total_tokens) DESC`,
		workspaceID, from, to, key)
	if err != nil {
		return nil, fmt.Errorf("query model usage: %w", err)
	}
	defer rows.Close()

	var result []ModelUsage
	for rows.Next() {
		var mu ModelUsage
		if err := rows.Scan(&mu.Model, &mu.Operation, &mu.PromptTokens, &mu.OutputTokens, &mu.TotalTokens, &mu.CallCount); err != nil {
			return nil, fmt.Errorf("scan model usage: %w", err)
		}
		result = append(result, mu)
	}
	return result, rows.Err()
}

// RunnerUsageRecord is the run time of one automation step.
type RunnerUsageRecord struct {
	WorkspaceID string
	ProjectID   string
	Operation   string  // "auto_extract", "automation"
	DurationSec float64 // wall-clock seconds
	ReferenceID string  // the step
}

// RunnerMigrations is the runner-usage schema as a single consolidated
// baseline. It carries its own ledger, separate from QuotaMigrations, so
// runner accounting could be added without renumbering the quota history.
//
// LEDGER, every version this subsystem has ever issued, now folded in:
//
//	1  create runner_usage table
//
// Baseline is version 2, above every number issued, so an existing database
// applies it once and any drift between its schema and its bookkeeping is
// repaired. Retired numbers are never reused; the next migration is version 3.
var RunnerMigrations = []storage.Migration{
	{
		Version:     2,
		Description: "runner usage baseline (folds 1)",
		SQL: `
			CREATE TABLE IF NOT EXISTS runner_usage (
				id              BIGSERIAL PRIMARY KEY,
				workspace_id    TEXT NOT NULL,
				project_id      TEXT NOT NULL DEFAULT '',
				operation       TEXT NOT NULL,
				duration_sec    REAL NOT NULL DEFAULT 0,
				reference_id    TEXT NOT NULL DEFAULT '',
				created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_runner_usage_workspace
				ON runner_usage(workspace_id, created_at);
		`,
	},
}

// initRunnerSchema runs runner_usage migrations (separate namespace from ai_usage).
func (s *QuotaStoreDB) initRunnerSchema() error {
	return storage.MigratePostgresNS(s.db, "runner_schema_migrations", RunnerMigrations)
}

// RecordRunnerUsage records an automation step's run time.
func (s *QuotaStoreDB) RecordRunnerUsage(ctx context.Context, usage RunnerUsageRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO runner_usage
			(workspace_id, project_id, operation, duration_sec, reference_id)
		 VALUES ($1, $2, $3, $4, $5)`,
		usage.WorkspaceID, usage.ProjectID, usage.Operation, usage.DurationSec, usage.ReferenceID)
	if err != nil {
		return fmt.Errorf("record runner usage: %w", err)
	}
	return nil
}

// RunnerUsageSummary summarizes runner time for a specific operation.
type RunnerUsageSummary struct {
	Operation    string  `json:"operation"`
	TotalSeconds float64 `json:"total_seconds"`
	Count        int64   `json:"count"`
}

// GetRunnerUsage returns runner time grouped by operation for a workspace.
func (s *QuotaStoreDB) GetRunnerUsage(ctx context.Context, workspaceID string, from, to time.Time) ([]RunnerUsageSummary, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT operation,
			COALESCE(SUM(duration_sec), 0),
			COUNT(*)
		 FROM runner_usage
		 WHERE workspace_id = $1 AND created_at >= $2 AND created_at < $3
		 GROUP BY operation
		 ORDER BY SUM(duration_sec) DESC`,
		workspaceID, from, to)
	if err != nil {
		return nil, fmt.Errorf("query runner usage: %w", err)
	}
	defer rows.Close()

	var result []RunnerUsageSummary
	for rows.Next() {
		var ru RunnerUsageSummary
		if err := rows.Scan(&ru.Operation, &ru.TotalSeconds, &ru.Count); err != nil {
			return nil, fmt.Errorf("scan runner usage: %w", err)
		}
		result = append(result, ru)
	}
	return result, rows.Err()
}

// currentPeriodStart returns the start of the current billing month (1st of month, UTC).
func currentPeriodStart() time.Time {
	return periodStart(time.Now())
}

// periodStart is the start of the quota month holding t: the 1st, UTC.
func periodStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// QuotaResetsAt is when the monthly quota in force at now starts over: the
// 1st of the next month, UTC. A workspace over its limit can run AI work
// again from then.
func QuotaResetsAt(now time.Time) time.Time {
	return periodStart(now).AddDate(0, 1, 0)
}

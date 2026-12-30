package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/id"
)

// Every version of the billing schema that was folded into the baseline:
//
//	1  create billing tables
//	2  allow empty stripe_customer_id for non-Stripe subscriptions (trials, admin overrides)
//	3  track processed Stripe webhook events for idempotent delivery
//	4  give local trials an end date so they can expire
//	5  idempotency guard for one-time credit-pack grants
//	6  document the monthly-credits period model on the allocation columns
//	7  billing baseline (folded 1-6)

// Two parts of these are not in the baseline as they were written. Version 2 replaced the
// inline UNIQUE on subscriptions.stripe_customer_id with a partial unique index of the
// same name, and the baseline creates that index directly. The backfill of version 4 only
// dated trials from before trial_ends_at existed.

// Migrations is the billing schema: one baseline, version 8, and the versions after it.
// migrations/schema_test.go checks that there is one baseline. Version 8 is above every
// folded number, so an existing database applies it once. It also makes a referenced
// deduction idempotent: it repairs the ledger rows that a retry duplicated, refunds them,
// and adds the unique index that prevents the next one.
//
// A change of the schema is a new version. Never use a number again, also not one of a
// migration that was not needed: a database records the versions it has applied, and skips
// a number it has.
var Migrations = []storage.Migration{
	{
		Version:     8,
		Description: "billing baseline (folds 1-7) + idempotent referenced deductions",
		SQL: `
			CREATE TABLE IF NOT EXISTS subscriptions (
				id                     TEXT PRIMARY KEY,
				workspace_id           TEXT NOT NULL UNIQUE,
				-- Nullable with an empty default, and deliberately NOT UNIQUE
				-- here: a subscription that never went through Stripe (a local
				-- trial, an admin override) has no customer id, and many of them
				-- would collide on ''. Uniqueness is enforced by the partial
				-- index below, over real customer ids only.
				stripe_customer_id     TEXT DEFAULT '',
				stripe_subscription_id TEXT,
				plan                   TEXT NOT NULL DEFAULT 'free',
				status                 TEXT NOT NULL DEFAULT 'active',
				seat_count             INTEGER NOT NULL DEFAULT 1,
				current_period_start   TIMESTAMPTZ,
				current_period_end     TIMESTAMPTZ,
				cancel_at              TIMESTAMPTZ,
				trial_ends_at          TIMESTAMPTZ,
				created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE UNIQUE INDEX IF NOT EXISTS subscriptions_stripe_customer_id_key
				ON subscriptions (stripe_customer_id)
				WHERE stripe_customer_id IS NOT NULL AND stripe_customer_id != '';
			CREATE INDEX IF NOT EXISTS idx_subscriptions_trialing
				ON subscriptions (trial_ends_at)
				WHERE status = 'trialing';

			CREATE TABLE IF NOT EXISTS credit_allocations (
				id             TEXT PRIMARY KEY,
				workspace_id   TEXT NOT NULL,
				credits_total  BIGINT NOT NULL,
				credits_used   BIGINT NOT NULL DEFAULT 0,
				week_start     TIMESTAMPTZ NOT NULL,
				week_end       TIMESTAMPTZ NOT NULL,
				source         TEXT NOT NULL DEFAULT 'plan',
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				UNIQUE(workspace_id, week_start, source)
			);

			CREATE TABLE IF NOT EXISTS credit_ledger (
				id             BIGSERIAL PRIMARY KEY,
				workspace_id   TEXT NOT NULL,
				allocation_id  TEXT,
				amount         BIGINT NOT NULL,
				balance_after  BIGINT NOT NULL,
				operation      TEXT NOT NULL,
				reference_id   TEXT,
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_credit_ledger_workspace ON credit_ledger(workspace_id, created_at);

			-- A purchased credit-pack grant must happen exactly once per Stripe
			-- checkout, even though the webhook can be delivered more than once
			-- and rolls its event marker back on a partial failure. The Stripe
			-- session id lands in reference_id; this makes a second grant for the
			-- same session collide rather than double-credit the workspace.
			CREATE UNIQUE INDEX IF NOT EXISTS credit_ledger_purchase_ref
				ON credit_ledger (workspace_id, reference_id)
				WHERE operation = 'purchase' AND reference_id <> '';

			-- Metered work is charged against a reference the caller can
			-- reproduce (a job id and its chunk offset, a message id), so a
			-- redelivered job must not pay twice for a chunk it already paid
			-- for. Surplus rows are the charges a retry already made: everything
			-- past the first entry for one (workspace, operation, reference,
			-- allocation). Deleting them and giving the credits back is both the
			-- repair and what lets the index below be created on a database that
			-- already double-charged. Only debits qualify: a positive amount is
			-- a grant, and grants carry no reference.
			WITH surplus AS (
				SELECT id, allocation_id, amount FROM (
					SELECT id, allocation_id, amount,
					       row_number() OVER (
					           PARTITION BY workspace_id, operation, reference_id, allocation_id
					           ORDER BY id
					       ) AS seq
					FROM credit_ledger
					WHERE COALESCE(reference_id, '') <> '' AND amount < 0
				) ranked WHERE seq > 1
			), refund AS (
				SELECT allocation_id, SUM(amount) AS delta FROM surplus
				WHERE allocation_id IS NOT NULL GROUP BY allocation_id
			), restored AS (
				UPDATE credit_allocations a
				SET credits_used = GREATEST(a.credits_used + r.delta, 0)
				FROM refund r WHERE a.id = r.allocation_id
				RETURNING a.id
			)
			DELETE FROM credit_ledger WHERE id IN (SELECT id FROM surplus);

			CREATE UNIQUE INDEX IF NOT EXISTS credit_ledger_usage_ref
				ON credit_ledger (workspace_id, operation, reference_id, allocation_id)
				WHERE reference_id <> '';

			CREATE TABLE IF NOT EXISTS feature_overrides (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				feature      TEXT NOT NULL,
				enabled      BOOLEAN NOT NULL,
				reason       TEXT,
				created_by   TEXT NOT NULL,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				expires_at   TIMESTAMPTZ,
				UNIQUE(workspace_id, feature)
			);

			CREATE TABLE IF NOT EXISTS workspace_notes (
				id           BIGSERIAL PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				author_email TEXT NOT NULL,
				content      TEXT NOT NULL,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);

			CREATE TABLE IF NOT EXISTS billing_events (
				id           BIGSERIAL PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				event_type   TEXT NOT NULL,
				detail       TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_billing_events_type ON billing_events(event_type, created_at);

			CREATE TABLE IF NOT EXISTS processed_stripe_events (
				event_id     TEXT PRIMARY KEY,
				event_type   TEXT NOT NULL,
				processed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);

			-- Monthly credits: plan allocations are keyed on the CALENDAR MONTH
			-- (UTC) rather than the calendar week, the Free plan has no recurring
			-- allowance (replaced by a one-time source='trial' grant in the
			-- non-expiring sentinel period, like purchased packs), and spend
			-- cascades plan -> trial -> purchased. The week_* column names are
			-- historical; renaming them is not a zero-downtime change and buys
			-- nothing, so the meaning is documented on the columns instead.
			COMMENT ON COLUMN credit_allocations.week_start IS
				'Allocation period start (UTC). plan: calendar-month start (calendar-week Monday before the monthly-credits change); trial/purchased: non-expiring sentinel 1970-01-01. Column name is historical.';
			COMMENT ON COLUMN credit_allocations.week_end IS
				'Allocation period end, exclusive (UTC). plan: next month start; trial/purchased: non-expiring sentinel 9999-01-01. Column name is historical.';
		`,
	},
	{
		Version:     9,
		Description: "the credits of added seats once for each invoice",
		SQL: `
			-- An invoice for added seats grants credits once, also when the second
			-- delivery of its event comes in another month, and so finds another
			-- allocation. The invoice id is in reference_id.
			CREATE UNIQUE INDEX IF NOT EXISTS credit_ledger_seats_ref
				ON credit_ledger (workspace_id, reference_id)
				WHERE operation = 'seats' AND reference_id <> '';
		`,
	},
	{
		Version:     10,
		Description: "a workspace on the Pro plan is on Team",
		SQL: `
			UPDATE subscriptions SET plan = 'team' WHERE plan = 'pro';
			-- The plan of a workspace is also in a table of auth, and the plan of a
			-- new workspace in one of platform_config. All of them change together.
			-- On a new database the two tables do not exist yet.
			DO $$
			BEGIN
				IF to_regclass('workspaces') IS NOT NULL THEN
					UPDATE workspaces SET plan = 'team' WHERE plan = 'pro';
				END IF;
				IF to_regclass('platform_config') IS NOT NULL THEN
					UPDATE platform_config SET value = '"team"'
						WHERE key = 'workspace.default_plan' AND value = '"pro"';
				END IF;
			END $$;
		`,
	},
	{
		Version:     11,
		Description: "one trial for an account",
		SQL: `
			-- An account is here when it has created a workspace. Its row stays when
			-- that workspace is deleted.
			CREATE TABLE IF NOT EXISTS account_trials (
				user_id    TEXT PRIMARY KEY,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			-- An account with a workspace already gets no other trial. The sign-up
			-- creates a workspace, and marks the account as onboarded.
			DO $$
			BEGIN
				IF to_regclass('users') IS NOT NULL AND to_regclass('workspace_members') IS NOT NULL THEN
					INSERT INTO account_trials (user_id)
						SELECT id FROM users WHERE onboarded_at IS NOT NULL
						UNION
						SELECT user_id FROM workspace_members WHERE role = 'owner'
						ON CONFLICT DO NOTHING;
				END IF;
			END $$;
		`,
	},
	{
		Version:     12,
		Description: "the seats from the next period on",
		SQL: `
			-- Fewer seats start at the end of the paid period. The number is here from
			-- the moment the owner chooses it, and 0 without a planned change.
			ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS planned_seats INTEGER NOT NULL DEFAULT 0;
		`,
	},
	{
		Version:     13,
		Description: "the one-time credits once for an account",
		SQL: `
			-- An account gets the one-time credits with its trial, in the first
			-- workspace that it creates. A workspace that exists keeps its credits. One
			-- from before the one-time credits, which would have got them with its next
			-- request, gets them here.
			DO $$
			BEGIN
				IF to_regclass('workspaces') IS NOT NULL THEN
					WITH granted AS (
						INSERT INTO credit_allocations
							(id, workspace_id, credits_total, credits_used, week_start, week_end, source)
						SELECT gen_random_uuid()::text, id, 200000, 0,
						       '1970-01-01 00:00:00+00', '9999-01-01 00:00:00+00', 'trial'
						  FROM workspaces
						ON CONFLICT (workspace_id, week_start, source) DO NOTHING
						RETURNING id, workspace_id, credits_total
					), entered AS (
						INSERT INTO credit_ledger
							(workspace_id, allocation_id, amount, balance_after, operation, reference_id)
						SELECT workspace_id, id, credits_total, credits_total, 'trial_grant', '' FROM granted
					)
					INSERT INTO billing_events (workspace_id, event_type, detail)
						SELECT workspace_id, 'trial_credits_granted',
						       'One-time trial grant, +' || credits_total || ' credits' FROM granted;
				END IF;
				-- An account with a workspace had its credits. Version 11 entered the
				-- accounts of its day, and a server with BOWRAIN_WORKSPACE_PLAN enters none.
				IF to_regclass('users') IS NOT NULL AND to_regclass('workspace_members') IS NOT NULL THEN
					INSERT INTO account_trials (user_id)
						SELECT id FROM users WHERE onboarded_at IS NOT NULL
						UNION
						SELECT user_id FROM workspace_members WHERE role = 'owner'
						ON CONFLICT DO NOTHING;
				END IF;
			END $$;
		`,
	},
	{
		Version:     14,
		Description: "each email about billing once for an occasion",
		SQL: `
			-- The emails that a workspace got, such as the one before the end of its
			-- trial. The occasion is what the email is about, here the end itself.
			CREATE TABLE IF NOT EXISTS billing_notices (
				workspace_id TEXT NOT NULL,
				notice       TEXT NOT NULL,
				occasion     TEXT NOT NULL,
				claimed_at   TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (workspace_id, notice, occasion)
			);
		`,
	},
	{
		Version:     15,
		Description: "credits that running work has reserved",
		SQL: `
			-- The credits of AI work that runs and is not charged yet. A row ends with
			-- the charge, or by itself when its worker dies (ReserveCredits).
			CREATE TABLE IF NOT EXISTS credit_reservations (
				id           BIGSERIAL PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				holder       TEXT NOT NULL,
				credits      BIGINT NOT NULL,
				expires_at   TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_credit_reservations_workspace
				ON credit_reservations(workspace_id);
		`,
	},
	{
		Version:     16,
		Description: "the credits of a plan come with each payment",
		SQL: `
			-- An allocation with source='payment' has the credits of one paid period of a
			-- subscription in Stripe. It is found by the end of the period, which every
			-- invoice of the period has. An invoice for added seats starts in the middle.
			ALTER TABLE credit_allocations ADD COLUMN IF NOT EXISTS stripe_subscription_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX IF NOT EXISTS credit_allocations_paid_period
				ON credit_allocations (workspace_id, stripe_subscription_id, week_end)
				WHERE source = 'payment';
			CREATE UNIQUE INDEX IF NOT EXISTS credit_ledger_payment_ref
				ON credit_ledger (workspace_id, reference_id)
				WHERE operation = 'payment' AND reference_id <> '';

			-- A workspace that pays has the credits of this calendar month from its last
			-- payment. They become the credits of that paid period, with what is used, and
			-- the invoice of the period adds nothing again (periodGrantedQuery). While a
			-- payment is due, Stripe has the unpaid period already, and the credits are of
			-- the one before it. A plan that was given has no subscription in Stripe, and
			-- its credits stay as they are.
			UPDATE credit_allocations a
			   SET source = 'payment',
			       stripe_subscription_id = s.stripe_subscription_id,
			       week_start = CASE WHEN s.status = 'past_due'
			                         THEN s.current_period_start - INTERVAL '1 month' ELSE s.current_period_start END,
			       week_end = CASE WHEN s.status = 'past_due'
			                       THEN s.current_period_start ELSE s.current_period_end END
			  FROM subscriptions s
			 WHERE s.workspace_id = a.workspace_id
			   AND a.source = 'plan'
			   AND a.week_start = date_trunc('month', NOW() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
			   AND s.plan = 'team'
			   AND s.status IN ('active', 'past_due')
			   AND COALESCE(s.stripe_subscription_id, '') <> ''
			   AND s.current_period_end > s.current_period_start
			   AND s.current_period_start > '2000-01-01 00:00:00+00';

			COMMENT ON COLUMN credit_allocations.week_start IS
				'Allocation period start (UTC). plan: calendar-month start; payment: start of the paid period; trial/purchased: non-expiring sentinel 1970-01-01. Column name is historical.';
			COMMENT ON COLUMN credit_allocations.week_end IS
				'Allocation period end, exclusive (UTC). plan: next month start; payment: end of the paid period, and the credits last until the next payment; trial/purchased: non-expiring sentinel 9999-01-01. Column name is historical.';
		`,
	},
	{
		Version:     17,
		Description: "a workspace can pay in the Stripe sandbox",
		SQL:         `ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS stripe_sandbox BOOLEAN NOT NULL DEFAULT FALSE;`,
	},
	{
		Version:     18,
		Description: "the workspace that can start the trial of an account",
		SQL: `
			-- A trial with a card starts later than its workspace. The column is empty
			-- for an account that had its trial.
			ALTER TABLE account_trials ADD COLUMN IF NOT EXISTS offered_workspace_id TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     19,
		Description: "a workspace can have more editors than paid seats",
		SQL:         `ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS editors_over_seats BOOLEAN NOT NULL DEFAULT FALSE;`,
	},
	{
		Version:     20,
		Description: "purchases, from which a customer can withdraw",
		SQL: `
			-- The id is from Stripe: the subscription of a trial, the invoice of a plan or of
			-- added seats, and the Checkout session of a credit pack.
			CREATE TABLE IF NOT EXISTS billing_purchases (
				workspace_id           TEXT NOT NULL,
				id                     TEXT NOT NULL,
				kind                   TEXT NOT NULL,
				stripe_subscription_id TEXT NOT NULL DEFAULT '',
				stripe_sandbox         BOOLEAN NOT NULL DEFAULT FALSE,
				bought_at              TIMESTAMPTZ NOT NULL,
				withdrawn_at           TIMESTAMPTZ,
				withdrawn_by           TEXT NOT NULL DEFAULT '',
				settled_at             TIMESTAMPTZ,
				refunded               BIGINT NOT NULL DEFAULT 0,
				currency               TEXT NOT NULL DEFAULT '',
				-- The request for a start before the days for a withdrawal are over.
				start_requested_at     TIMESTAMPTZ,
				start_requested_by     TEXT NOT NULL DEFAULT '',
				-- The use of the credits for each payment, when they were taken back.
				credit_use             JSONB NOT NULL DEFAULT '{}',
				PRIMARY KEY (workspace_id, id)
			);
			-- The latest request for an immediate start of each kind. The purchase copies it.
			CREATE TABLE IF NOT EXISTS billing_start_requests (
				workspace_id TEXT NOT NULL,
				kind         TEXT NOT NULL,
				requested_at TIMESTAMPTZ NOT NULL,
				requested_by TEXT NOT NULL,
				PRIMARY KEY (workspace_id, kind)
			);
			CREATE INDEX IF NOT EXISTS billing_purchases_unsettled
				ON billing_purchases (withdrawn_at) WHERE withdrawn_at IS NOT NULL AND settled_at IS NULL;
			CREATE INDEX IF NOT EXISTS billing_purchases_bought ON billing_purchases (bought_at);
		`,
	},
	{
		Version:     21,
		Description: "money that customers got back outside Bowrain",
		SQL: `
			-- The id is the refund or the dispute in Stripe. The payment is the invoice or the
			-- Checkout session, and credits is how many of its credits were taken back.
			CREATE TABLE IF NOT EXISTS billing_refunds (
				workspace_id TEXT NOT NULL,
				id           TEXT NOT NULL,
				payment      TEXT NOT NULL,
				amount       BIGINT NOT NULL,
				paid         BIGINT NOT NULL,
				currency     TEXT NOT NULL,
				credits      BIGINT NOT NULL DEFAULT 0,
				-- False until the payment has its credits. A refund can arrive before them.
				applied      BOOLEAN NOT NULL DEFAULT FALSE,
				created_at   TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (workspace_id, id)
			);
		`,
	},
	{
		Version:     22,
		Description: "one grant of trial credits for a card",
		SQL: `
			-- The card is a hash (StripeClient.TrialCard). Its row stays when the workspace
			-- is deleted, and ForgetTrialCards removes it after a year.
			CREATE TABLE IF NOT EXISTS trial_cards (
				card         TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				created_at   TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS trial_cards_created ON trial_cards (created_at);
		`,
	},
}

// PgBillingStore implements BillingStore using PostgreSQL.
type PgBillingStore struct {
	db    *storage.PgDB
	locks storage.KeyLocks
	// usage is set by LimitTrials.
	usage CreditUsage
}

// billingLock is the lock on a workspace's subscription. A request to Stripe
// runs under it, so the wait is longer than one such request takes.
var billingLock = storage.KeyLockOptions{
	Prefix: "bowrain_billing:",
	Conns:  3,
	Wait:   20 * time.Second,
}

// LockBilling implements BillingStore.
func (s *PgBillingStore) LockBilling(ctx context.Context, workspaceID string) (unlock func(), err error) {
	return s.locks.Lock(ctx, s.db.DB, workspaceID, billingLock)
}

// NewPgBillingStore creates a PostgreSQL-backed BillingStore and runs migrations.
func NewPgBillingStore(db *storage.PgDB) (*PgBillingStore, error) {
	if err := storage.MigratePostgresNS(db, "billing_schema_migrations", Migrations); err != nil {
		return nil, fmt.Errorf("migrate billing schema: %w", err)
	}
	return &PgBillingStore{db: db}, nil
}

// ---------------------------------------------------------------------------
// Subscriptions
// ---------------------------------------------------------------------------

func (s *PgBillingStore) GetSubscription(ctx context.Context, workspaceID string) (*Subscription, error) {
	var sub Subscription
	var plan, status string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, stripe_customer_id, stripe_subscription_id,
		        plan, status, seat_count, planned_seats, current_period_start, current_period_end,
		        cancel_at, trial_ends_at, stripe_sandbox, editors_over_seats, created_at, updated_at
		 FROM subscriptions WHERE workspace_id = $1`, workspaceID).
		Scan(&sub.ID, &sub.WorkspaceID, &sub.StripeCustomerID, &sub.StripeSubscriptionID,
			&plan, &status, &sub.SeatCount, &sub.PlannedSeats, &sub.CurrentPeriodStart, &sub.CurrentPeriodEnd,
			&sub.CancelAt, &sub.TrialEndsAt, &sub.Sandbox, &sub.EditorsOverSeats, &sub.CreatedAt, &sub.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("get subscription: %w", err)
	}
	sub.Plan = Plan(plan)
	sub.Status = status
	return &sub, nil
}

// UpsertSubscription implements BillingStore. It leaves the account of Stripe that
// the workspace pays in as it is, which only SetSandbox changes, and the answer of the
// last count of its editors (SetEditorsOverSeats).
func (s *PgBillingStore) UpsertSubscription(ctx context.Context, sub *Subscription) error {
	if sub.ID == "" {
		sub.ID = id.New()
	}
	now := time.Now().UTC()
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO subscriptions
			(id, workspace_id, stripe_customer_id, stripe_subscription_id,
			 plan, status, seat_count, current_period_start, current_period_end,
			 cancel_at, trial_ends_at, created_at, updated_at, planned_seats)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		 ON CONFLICT (workspace_id) DO UPDATE SET
			stripe_customer_id = EXCLUDED.stripe_customer_id,
			stripe_subscription_id = EXCLUDED.stripe_subscription_id,
			plan = EXCLUDED.plan,
			status = EXCLUDED.status,
			seat_count = EXCLUDED.seat_count,
			planned_seats = EXCLUDED.planned_seats,
			current_period_start = EXCLUDED.current_period_start,
			current_period_end = EXCLUDED.current_period_end,
			cancel_at = EXCLUDED.cancel_at,
			trial_ends_at = EXCLUDED.trial_ends_at,
			updated_at = EXCLUDED.updated_at`,
		sub.ID, sub.WorkspaceID, sub.StripeCustomerID, sub.StripeSubscriptionID,
		string(sub.Plan), sub.Status, sub.SeatCount,
		sub.CurrentPeriodStart, sub.CurrentPeriodEnd,
		sub.CancelAt, sub.TrialEndsAt, sub.CreatedAt, sub.UpdatedAt, sub.PlannedSeats)
	if err != nil {
		return fmt.Errorf("upsert subscription: %w", err)
	}
	return nil
}

// SetStripeCustomer implements BillingStore. A workspace without a billing record
// gets one without a plan.
func (s *PgBillingStore) SetStripeCustomer(ctx context.Context, workspaceID, customerID string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO subscriptions
			(id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, seat_count,
			 current_period_start, current_period_end, created_at, updated_at)
		 VALUES ($1, $2, $3, '', $4, 'active', 1, $5, $5, $6, $6)
		 ON CONFLICT (workspace_id) DO UPDATE SET
			stripe_customer_id = EXCLUDED.stripe_customer_id,
			updated_at = EXCLUDED.updated_at`,
		id.New(), workspaceID, customerID, string(PlanNone), time.Time{}, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("set stripe customer: %w", err)
	}
	return nil
}

// SetPlannedSeats implements BillingStore.
func (s *PgBillingStore) SetPlannedSeats(ctx context.Context, workspaceID string, seats int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE subscriptions SET planned_seats = $2, updated_at = $3 WHERE workspace_id = $1`,
		workspaceID, seats, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("set planned seats: %w", err)
	}
	return nil
}

// SetEditorsOverSeats stores whether a workspace has more editors than paid seats, and
// reports whether that is a change. A workspace without a billing record pays for no
// seats and stays without one.
func (s *PgBillingStore) SetEditorsOverSeats(ctx context.Context, workspaceID string, over bool) (changed bool, err error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE subscriptions SET editors_over_seats = $2, updated_at = $3
		  WHERE workspace_id = $1 AND editors_over_seats <> $2`,
		workspaceID, over, time.Now().UTC())
	if err != nil {
		return false, fmt.Errorf("set editors over seats: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ExpiredTrial identifies a workspace whose local trial the sweeper just ended.
type ExpiredTrial struct {
	WorkspaceID      string
	StripeCustomerID string
}

// ExpireTrials takes the plan from the trials that are over and from the cached
// workspaces.plan values, and returns the affected workspaces. The write check and
// the credit grants read that cache, so both writes must succeed or roll back
// together. While payment is closed no trial is over, whatever its date, except that of
// a workspace in the Stripe sandbox.
//
// The record keeps trial_ends_at. It is what tells a trial that has ended from a
// workspace that never had one (ReadOnlyReason).
//
// This operation writes the auth-owned workspace table directly to preserve that
// transaction boundary. FOR UPDATE SKIP LOCKED prevents concurrent sweepers from
// claiming the same row. Rechecking status = 'trialing' under the lock prevents a
// concurrent paid conversion from being downgraded.
//
// The one-time trial credit grant is retained regardless of plan.
func (s *PgBillingStore) ExpireTrials(ctx context.Context, now time.Time, limit int) ([]ExpiredTrial, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`WITH due AS (
			SELECT id FROM subscriptions
			 WHERE status = 'trialing'
			   AND trial_ends_at IS NOT NULL
			   AND trial_ends_at <= $1
			   AND COALESCE(stripe_subscription_id, '') = ''
			   AND (stripe_sandbox OR EXISTS (SELECT 1 FROM platform_config WHERE key = $4 AND value = 'true'::jsonb))
			 ORDER BY trial_ends_at
			 LIMIT $2
			 FOR UPDATE SKIP LOCKED
		 ),
		 downgraded AS (
			UPDATE subscriptions s
			   SET plan = $3, status = 'active', updated_at = NOW()
			   FROM due
			  WHERE s.id = due.id AND s.status = 'trialing'
			 RETURNING s.workspace_id, s.stripe_customer_id
		 ),
		 synced AS (
			-- Data-modifying CTEs always run to completion even when the final
			-- query does not read them, so this keeps the plan cache in step
			-- within the same transaction as the downgrade.
			UPDATE workspaces w
			   SET plan = $3
			   FROM downgraded
			  WHERE w.id = downgraded.workspace_id AND w.plan IS DISTINCT FROM $3
		 )
		 SELECT workspace_id, stripe_customer_id FROM downgraded`,
		now.UTC(), limit, string(PlanNone), platformconfig.KeyPaymentOpen)
	if err != nil {
		return nil, fmt.Errorf("expire trials: %w", err)
	}
	defer rows.Close()

	var expired []ExpiredTrial
	for rows.Next() {
		var e ExpiredTrial
		var customerID sql.NullString
		if err := rows.Scan(&e.WorkspaceID, &customerID); err != nil {
			return nil, fmt.Errorf("scan expired trial: %w", err)
		}
		e.StripeCustomerID = customerID.String
		expired = append(expired, e)
	}
	return expired, rows.Err()
}

func (s *PgBillingStore) ListSubscriptions(ctx context.Context, limit, offset int) ([]*Subscription, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, stripe_customer_id, stripe_subscription_id,
		        plan, status, seat_count, planned_seats, current_period_start, current_period_end,
		        cancel_at, trial_ends_at, stripe_sandbox, editors_over_seats, created_at, updated_at
		 FROM subscriptions ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	defer rows.Close()

	var result []*Subscription
	for rows.Next() {
		var sub Subscription
		var plan, status string
		if err := rows.Scan(&sub.ID, &sub.WorkspaceID, &sub.StripeCustomerID, &sub.StripeSubscriptionID,
			&plan, &status, &sub.SeatCount, &sub.PlannedSeats, &sub.CurrentPeriodStart, &sub.CurrentPeriodEnd,
			&sub.CancelAt, &sub.TrialEndsAt, &sub.Sandbox, &sub.EditorsOverSeats, &sub.CreatedAt, &sub.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan subscription: %w", err)
		}
		sub.Plan = Plan(plan)
		sub.Status = status
		result = append(result, &sub)
	}
	return result, rows.Err()
}

// ---------------------------------------------------------------------------
// Credits
// ---------------------------------------------------------------------------

// currentPlanCredits is the query for the credits of each workspace's plan that apply
// now, in the month from $1 to $2: those of the latest payment of the present
// subscription, or those of the month for a plan that was given without a payment
// (Subscription.paysByInvoice).
//
// The credits of a payment have no condition on the time. They apply until the
// allocation of the next payment is there, which is about an hour after the end of the
// period, and later when the payment fails. They end with their subscription, because
// they are for it and for no other one.
const currentPlanCredits = `SELECT DISTINCT ON (a.workspace_id)
		a.id, a.workspace_id, a.credits_total, a.credits_used, a.week_start, a.week_end, a.source, a.created_at
	 FROM credit_allocations a
	 LEFT JOIN subscriptions s ON s.workspace_id = a.workspace_id
	 WHERE CASE WHEN s.plan = 'team' AND COALESCE(s.stripe_subscription_id, '') <> ''
	            THEN a.source = 'payment' AND a.stripe_subscription_id = s.stripe_subscription_id
	            ELSE a.source = 'plan' AND a.week_start = $1 AND a.week_end = $2 END`

// GetCurrentAllocation implements BillingStore. It excludes the credits that do not
// expire: the balance of all of them (plan, trial and purchased) is CheckCredits, and
// DeductCredits spends all three (Epic 004).
func (s *PgBillingStore) GetCurrentAllocation(ctx context.Context, workspaceID string) (*CreditAllocation, error) {
	now := time.Now().UTC()
	var alloc CreditAllocation
	err := s.db.QueryRowContext(ctx,
		currentPlanCredits+` AND a.workspace_id = $3 ORDER BY a.workspace_id, a.week_end DESC`,
		MonthStart(now), MonthEnd(now), workspaceID).
		Scan(&alloc.ID, &alloc.WorkspaceID, &alloc.CreditsTotal, &alloc.CreditsUsed,
			&alloc.PeriodStart, &alloc.PeriodEnd, &alloc.Source, &alloc.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("get current allocation: %w", err)
	}
	return &alloc, nil
}

// planCredits returns the credits of the workspace's plan that apply now, and creates
// those of a new month first for a plan that was given (EnsureMonthlyAllocation). It
// returns nil for a workspace that has none.
//
// CheckCredits and DeductCredits call it, so the first use of a new month creates its
// credits, in the server or in the worker.
func (s *PgBillingStore) planCredits(ctx context.Context, workspaceID string) (*CreditAllocation, error) {
	alloc, err := s.GetCurrentAllocation(ctx, workspaceID)
	if !errors.Is(err, sql.ErrNoRows) {
		return alloc, err
	}
	sub, err := s.GetSubscription(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return EnsureMonthlyAllocation(ctx, s, workspaceID, sub.Plan)
}

// rowID is the id of an allocation, and empty without one.
func (a *CreditAllocation) rowID() string {
	if a == nil {
		return ""
	}
	return a.ID
}

// allocationRow is a locked credit_allocations row being drawn from in DeductCredits.
type allocationRow struct {
	id    string
	total int64
	used  int64
	found bool
}

// avail is the spendable remainder in this bucket, floored at zero (a bucket
// already driven negative by a prior overage does not absorb more here).
func (a allocationRow) avail() int64 {
	return max(a.total-a.used, 0)
}

// DeductCredits charges amount against a workspace's credits, from one source after the
// other: the credits of the plan, then the one-time trial grant, then purchased packs
// (Epic 004). The credits of the plan end with their period, so they go first. Credits the
// customer paid for last the longest. When every bucket is empty, the rest is recorded
// against the plan bucket, or the first non-expiring bucket that exists, so no debt is
// lost. Each bucket gets one ledger entry, which never changes.
//
// With a refID the charge is idempotent: the same workspace, operation and reference count
// once. A job starts from its first chunk again after a provider error, and a queue
// delivers a message twice. Without a reference, that would charge the customer again for
// work that is already paid.
func (s *PgBillingStore) DeductCredits(ctx context.Context, workspaceID string, amount int64, op string, refID string) error {
	if amount <= 0 {
		return nil
	}
	current, err := s.planCredits(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("deduct credits: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	// Lock the buckets FOR UPDATE in a fixed order (plan, trial, purchased) so
	// concurrent deductions on the same workspace serialize deterministically.
	plan, err := lockAllocation(ctx, tx,
		`SELECT id, credits_total, credits_used FROM credit_allocations
		 WHERE workspace_id = $1 AND id = $2 FOR UPDATE`,
		workspaceID, current.rowID())
	if err != nil {
		return fmt.Errorf("lock plan allocation: %w", err)
	}
	trial, err := lockAllocation(ctx, tx,
		`SELECT id, credits_total, credits_used FROM credit_allocations
		 WHERE workspace_id = $1 AND source = 'trial' FOR UPDATE`,
		workspaceID)
	if err != nil {
		return fmt.Errorf("lock trial allocation: %w", err)
	}
	purchased, err := lockAllocation(ctx, tx,
		`SELECT id, credits_total, credits_used FROM credit_allocations
		 WHERE workspace_id = $1 AND source = 'purchased' FOR UPDATE`,
		workspaceID)
	if err != nil {
		return fmt.Errorf("lock purchased allocation: %w", err)
	}
	if !plan.found && !trial.found && !purchased.found {
		return fmt.Errorf("deduct credits: no allocation for workspace %s", workspaceID)
	}

	// A referenced charge is applied at most once, whichever buckets it lands
	// in. The unique index alone would miss a second attempt that takes another
	// allocation, for example after the month changed, so the reference is checked
	// as a whole. It is safe to read here and not before: the locks above serialize
	// every deduction for this workspace, so a concurrent duplicate has either
	// committed its rows or has not started.
	if refID != "" {
		var charged bool
		if err := tx.QueryRowContext(ctx,
			chargedQuery,
			workspaceID, op, refID).Scan(&charged); err != nil {
			return fmt.Errorf("check existing deduction: %w", err)
		}
		if charged {
			return tx.Commit()
		}
	}

	// Cascade the charge across the buckets in spend order, then record any
	// overage on the first bucket that exists so the debt is never lost (plan
	// preferred, because its period ends).
	buckets := []*allocationRow{&plan, &trial, &purchased}
	deltas := make([]int64, len(buckets))
	remaining := amount
	for i, b := range buckets {
		if b.found && remaining > 0 {
			d := min(remaining, b.avail())
			deltas[i] += d
			remaining -= d
		}
	}
	if remaining > 0 {
		for i, b := range buckets {
			if b.found {
				deltas[i] += remaining
				break
			}
		}
	}

	for i, b := range buckets {
		if deltas[i] == 0 {
			continue
		}
		if err := s.applyDeduction(ctx, tx, workspaceID, *b, deltas[i], op, refID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// lockAllocation runs a `SELECT ... FOR UPDATE` returning a single allocation
// row. A missing row yields found=false (not an error), so callers can cascade
// across whichever buckets exist.
func lockAllocation(ctx context.Context, tx *sql.Tx, query string, args ...any) (allocationRow, error) {
	var a allocationRow
	err := tx.QueryRowContext(ctx, query, args...).Scan(&a.id, &a.total, &a.used)
	switch {
	case err == nil:
		a.found = true
		return a, nil
	case errors.Is(err, sql.ErrNoRows):
		return a, nil
	default:
		return a, err
	}
}

// applyDeduction adds delta to a bucket's credits_used and appends the matching
// (debit) ledger entry, within the caller's transaction.
//
// The ledger row goes first, and the bucket is charged only if that row is new.
// A referenced deduction that already has its entry for this bucket conflicts
// on credit_ledger_usage_ref and takes no credits, so the guard lives where the
// money is written rather than in each caller that might forget it.
func (s *PgBillingStore) applyDeduction(ctx context.Context, tx *sql.Tx, workspaceID string, bucket allocationRow, delta int64, op, refID string) error {
	newUsed := bucket.used + delta

	var ledgerID int64
	err := tx.QueryRowContext(ctx,
		`INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation, reference_id)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT DO NOTHING
		 RETURNING id`,
		workspaceID, bucket.id, -delta, bucket.total-newUsed, op, refID).Scan(&ledgerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("insert ledger entry: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE credit_allocations SET credits_used = $1 WHERE id = $2`, newUsed, bucket.id); err != nil {
		return fmt.Errorf("update allocation: %w", err)
	}
	return nil
}

// CheckCredits returns the workspace's total spendable balance: what is left of the
// credits of its plan plus all non-expiring credits (the one-time trial grant and
// purchased packs, Epic 004). For a plan that was given, the first check of a month
// creates its credits (planCredits).
//
// Only a workspace with no credit rows at all returns the "no allocation" error, and the
// callers (the check before a job is queued, QuotaGuard) then allow the request. A
// workspace that has spent its buckets returns the real balance, zero or less, and is
// blocked: a trial has no recurring allowance, so a workspace that has spent its trial
// grant is out of credits and not unmetered.
//
// For a trial, the result is at most what its monthly limit leaves (LimitTrials).
func (s *PgBillingStore) CheckCredits(ctx context.Context, workspaceID string) (int64, error) {
	plan, err := s.planCredits(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("check credits: %w", err)
	}

	var nonExpiringRows int
	var nonExpiringRemaining int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(credits_total - credits_used), 0) FROM credit_allocations
		 WHERE workspace_id = $1 AND source IN ('trial', 'purchased')`,
		workspaceID).Scan(&nonExpiringRows, &nonExpiringRemaining); err != nil {
		return 0, fmt.Errorf("sum non-expiring credits: %w", err)
	}

	left, limited := s.trialLeft(ctx, workspaceID)
	if plan == nil && nonExpiringRows == 0 {
		if limited {
			return left, nil
		}
		return 0, errNoAllocation
	}
	balance := nonExpiringRemaining
	if plan != nil {
		balance += plan.CreditsTotal - plan.CreditsUsed
	}
	if limited {
		balance = min(balance, left)
	}
	return balance, nil
}

// chargedQuery, grantedQuery and seatsGrantedQuery look a reference up in its
// partial unique index (credit_ledger_usage_ref, credit_ledger_purchase_ref,
// credit_ledger_seats_ref), which covers only rows with a reference. A cached
// statement runs as a generic plan, where the reference parameter has no known value,
// so each query states that the reference is not empty; without that the planner
// cannot take the index.
//
// periodGrantedQuery is whether the allocation of a paid period has the credits of the
// period. Billing migration 16 moved allocations here whose entry is a "grant".
const (
	chargedQuery = `SELECT EXISTS(SELECT 1 FROM credit_ledger
		WHERE workspace_id = $1 AND operation = $2 AND reference_id = $3 AND reference_id <> '')`
	grantedQuery = `SELECT EXISTS(SELECT 1 FROM credit_ledger
		WHERE workspace_id = $1 AND reference_id = $2 AND reference_id <> '' AND operation = 'purchase')`
	seatsGrantedQuery = `SELECT EXISTS(SELECT 1 FROM credit_ledger
		WHERE workspace_id = $1 AND reference_id = $2 AND reference_id <> '' AND operation = 'seats')`
	periodGrantedQuery = `SELECT EXISTS(SELECT 1 FROM credit_ledger
		WHERE allocation_id = $1 AND operation IN ('payment', 'grant'))`
)

// GrantPurchasedCredits grants one purchased credit pack, exactly once per Stripe
// checkout, and records its billing event, in one transaction with the key referenceID
// (the Stripe session id).
//
// The webhook handler takes its idempotency marker back after any error, and Stripe then
// repeats the event. With two transactions, a grant could be stored without its event and
// be added again. The unique index on (workspace_id, reference_id) for purchase rows
// rejects two deliveries at the same time. The result is false, without an error, when
// this session was already granted, so the caller treats the duplicate as success.
func (s *PgBillingStore) GrantPurchasedCredits(ctx context.Context, workspaceID string, amount int64, referenceID string) (bool, error) {
	if referenceID == "" {
		return false, errors.New("grant purchased credits: reference id is required for idempotency")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	// Already granted for this checkout? A duplicate delivery lands here.
	var already bool
	if err := tx.QueryRowContext(ctx,
		grantedQuery,
		workspaceID, referenceID).Scan(&already); err != nil {
		return false, fmt.Errorf("check existing grant: %w", err)
	}
	if already {
		return false, tx.Commit()
	}

	// Add to the non-expiring purchased bucket (sentinel period).
	allocID := id.New()
	var total, used int64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO credit_allocations (id, workspace_id, credits_total, credits_used, week_start, week_end, source)
		 VALUES ($1, $2, $3, 0, $4, $5, $6)
		 ON CONFLICT (workspace_id, week_start, source) DO UPDATE SET
			credits_total = credit_allocations.credits_total + EXCLUDED.credits_total
		 RETURNING id, credits_total, credits_used`,
		allocID, workspaceID, amount, nonExpiringPeriodStart, nonExpiringPeriodEnd, SourcePurchased).
		Scan(&allocID, &total, &used); err != nil {
		return false, fmt.Errorf("grant purchased credits: %w", err)
	}

	// The ledger row carries the reference; the unique index makes a racing
	// second delivery fail here (unique violation) rather than double-grant.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation, reference_id)
		 VALUES ($1, $2, $3, $4, 'purchase', $5)`,
		workspaceID, allocID, amount, total-used, referenceID); err != nil {
		return false, fmt.Errorf("record purchase ledger entry: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO billing_events (workspace_id, event_type, detail)
		 VALUES ($1, 'credits_purchased', $2)`,
		workspaceID, fmt.Sprintf("Credit pack purchased, +%d credits", amount)); err != nil {
		return false, fmt.Errorf("record purchase event: %w", err)
	}
	if err := recordPurchase(ctx, tx, Purchase{WorkspaceID: workspaceID, ID: referenceID, Kind: PurchaseCredits}); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit purchase: %w", err)
	}
	return true, nil
}

func (s *PgBillingStore) GrantCredits(ctx context.Context, workspaceID string, amount int64, source string) error {
	// Plan grants land in the current calendar month; trial grants and
	// purchased packs land in the non-expiring sentinel period so they do not
	// expire (Epic 004). The credits of a payment are GrantPaidCredits.
	ps, pe := allocationPeriod(source, time.Now().UTC())
	allocID := id.New()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	// A conflict differs by bucket. A plan allowance is granted at most once per
	// period, so a second EnsureMonthlyAllocation for the month adds nothing (DO
	// NOTHING). Non-expiring buckets have one row per source, with the sentinel
	// period, so repeated grants accumulate there.
	//
	// The ledger row must name the allocation that actually holds the credits and
	// carry that allocation's running balance. On the accumulating branch a
	// conflict updates a pre-existing row, so the id generated here is never
	// inserted and the true balance is the accumulated total, not this grant's
	// amount; RETURNING hands back both.
	var inserted bool
	var balanceAfter int64
	if source == SourcePlan {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO credit_allocations (id, workspace_id, credits_total, credits_used, week_start, week_end, source)
			 VALUES ($1, $2, $3, 0, $4, $5, $6)
			 ON CONFLICT (workspace_id, week_start, source) DO NOTHING`,
			allocID, workspaceID, amount, ps, pe, source)
		if err != nil {
			return fmt.Errorf("grant credits: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("grant credits rows affected: %w", err)
		}
		inserted = n > 0
		// A fresh plan row holds exactly this grant with nothing drawn against it.
		balanceAfter = amount
	} else {
		var total, used int64
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO credit_allocations (id, workspace_id, credits_total, credits_used, week_start, week_end, source)
			 VALUES ($1, $2, $3, 0, $4, $5, $6)
			 ON CONFLICT (workspace_id, week_start, source) DO UPDATE SET
				credits_total = credit_allocations.credits_total + EXCLUDED.credits_total
			 RETURNING id, credits_total, credits_used`,
			allocID, workspaceID, amount, ps, pe, source).
			Scan(&allocID, &total, &used); err != nil {
			return fmt.Errorf("grant credits: %w", err)
		}
		inserted = true
		balanceAfter = total - used
	}

	if inserted {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation, reference_id)
			 VALUES ($1, $2, $3, $4, $5, '')`,
			workspaceID, allocID, amount, balanceAfter, "grant"); err != nil {
			return fmt.Errorf("insert ledger entry: %w", err)
		}
	}

	return tx.Commit()
}

// GrantTrialCredits grants the workspace's one-time trial credits: a
// non-expiring source='trial' allocation created at most once per workspace,
// EVER, keyed on the UNIQUE(workspace_id, week_start, source) constraint with
// the sentinel period. The grant, its ledger row, and its billing event are one
// transaction, so the audit trail cannot drift from the money.
//
// Two concurrent first grants race to the insert; DO NOTHING makes the loser a
// no-op (granted=false) rather than a double grant.
func (s *PgBillingStore) GrantTrialCredits(ctx context.Context, workspaceID string, amount int64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	granted, err := grantTrialCredits(ctx, tx, workspaceID, amount)
	if err != nil || !granted {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit trial grant: %w", err)
	}
	return true, nil
}

// HasTrialCredits implements BillingStore. The allocation middleware calls it on
// every touch of a workspace with no recurring allowance, so it is one read.
func (s *PgBillingStore) HasTrialCredits(ctx context.Context, workspaceID string) (bool, error) {
	var has bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM credit_allocations
		 WHERE workspace_id = $1 AND source = 'trial')`,
		workspaceID).Scan(&has); err != nil {
		return false, fmt.Errorf("check trial grant: %w", err)
	}
	return has, nil
}

// grantTrialCredits is GrantTrialCredits in a transaction of the caller.
func grantTrialCredits(ctx context.Context, tx *sql.Tx, workspaceID string, amount int64) (bool, error) {
	allocID := id.New()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO credit_allocations (id, workspace_id, credits_total, credits_used, week_start, week_end, source)
		 VALUES ($1, $2, $3, 0, $4, $5, $6)
		 ON CONFLICT (workspace_id, week_start, source) DO NOTHING`,
		allocID, workspaceID, amount, nonExpiringPeriodStart, nonExpiringPeriodEnd, SourceTrial)
	if err != nil {
		return false, fmt.Errorf("grant trial credits: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("grant trial credits rows affected: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if amount == 0 {
		return true, nil // no credits came in, so the ledger has no entry
	}
	return true, recordTrialCredits(ctx, tx, workspaceID, allocID, amount, amount)
}

// recordTrialCredits writes the ledger entry and the event of the one-time credits.
func recordTrialCredits(ctx context.Context, tx *sql.Tx, workspaceID, allocID string, amount, balance int64) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation, reference_id)
		 VALUES ($1, $2, $3, $4, 'trial_grant', '')`,
		workspaceID, allocID, amount, balance); err != nil {
		return fmt.Errorf("record trial grant ledger entry: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO billing_events (workspace_id, event_type, detail)
		 VALUES ($1, 'trial_credits_granted', $2)`,
		workspaceID, fmt.Sprintf("One-time trial grant, +%d credits", amount)); err != nil {
		return fmt.Errorf("record trial grant event: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Ledger
// ---------------------------------------------------------------------------

func (s *PgBillingStore) GetLedger(ctx context.Context, workspaceID string, from, to time.Time) ([]LedgerEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, allocation_id, amount, balance_after, operation, reference_id, created_at
		 FROM credit_ledger
		 WHERE workspace_id = $1 AND created_at >= $2 AND created_at < $3
		 ORDER BY created_at DESC`,
		workspaceID, from, to)
	if err != nil {
		return nil, fmt.Errorf("get ledger: %w", err)
	}
	defer rows.Close()

	var entries []LedgerEntry
	for rows.Next() {
		e, err := scanLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// scanLedgerEntry reads one row of the ledger column list shared by GetLedger
// and GetLedgerPage.
func scanLedgerEntry(rows *sql.Rows) (LedgerEntry, error) {
	var e LedgerEntry
	var allocID, refID sql.NullString
	if err := rows.Scan(&e.ID, &e.WorkspaceID, &allocID, &e.Amount, &e.BalanceAfter,
		&e.Operation, &refID, &e.CreatedAt); err != nil {
		return LedgerEntry{}, fmt.Errorf("scan ledger entry: %w", err)
	}
	e.AllocationID = allocID.String
	e.ReferenceID = refID.String
	return e, nil
}

// MaxLedgerPageSize bounds one page of ledger entries. GetLedgerPage clamps to
// it; handlers reuse it so a client sees the same ceiling it will get.
const MaxLedgerPageSize = 500

// GetLedgerPage returns the [offset, offset+limit) window of the workspace's
// ledger for the query's window and operation, plus the total the filter
// matches.
func (s *PgBillingStore) GetLedgerPage(ctx context.Context, workspaceID string, q LedgerQuery) (*LedgerPage, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > MaxLedgerPageSize {
		limit = MaxLedgerPageSize
	}
	offset := max(q.Offset, 0)

	// Constant skeleton + $N placeholder tokens only; every value binds
	// through args.
	const skeleton = `SELECT %s FROM credit_ledger
		 WHERE workspace_id = $1 AND created_at >= $2 AND created_at < $3%s`
	args := []any{workspaceID, q.From, q.To}
	opFilter := ""
	if q.Operation != "" {
		opFilter = " AND operation = $4"
		args = append(args, q.Operation)
	}

	page := &LedgerPage{Limit: limit, Offset: offset}
	countQuery := fmt.Sprintf(skeleton, "COUNT(*)", opFilter)
	if err := s.db.QueryRowContext(ctx, countQuery, args...).Scan(&page.Total); err != nil {
		return nil, fmt.Errorf("count ledger: %w", err)
	}

	query := fmt.Sprintf(skeleton+` ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`,
		"id, workspace_id, allocation_id, amount, balance_after, operation, reference_id, created_at",
		opFilter, len(args)+1, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("get ledger page: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		e, err := scanLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		page.Entries = append(page.Entries, e)
	}
	return page, rows.Err()
}

// GetUsageByOperation sums the debits (negative amounts, returned positive) in
// the window per operation. Credits that went back with a purchase were not used.
func (s *PgBillingStore) GetUsageByOperation(ctx context.Context, workspaceID string, from, to time.Time) (map[string]int64, error) {
	return s.sumLedgerByOperation(ctx, workspaceID, from, to, true)
}

// GetNetByOperation sums every movement in the window per operation, signed.
func (s *PgBillingStore) GetNetByOperation(ctx context.Context, workspaceID string, from, to time.Time) (map[string]int64, error) {
	return s.sumLedgerByOperation(ctx, workspaceID, from, to, false)
}

// sumLedgerByOperation groups the window's ledger by operation. debitsOnly
// restricts it to spend and returns the sum positive; otherwise every row
// counts and the sum keeps its sign.
//
// The two are one query with one predicate swapped rather than two, because a
// window they disagree about is a bug in exactly one of them.
func (s *PgBillingStore) sumLedgerByOperation(ctx context.Context, workspaceID string, from, to time.Time, debitsOnly bool) (map[string]int64, error) {
	sum, where := "SUM(amount)", ""
	if debitsOnly {
		sum, where = "SUM(-amount)", " AND "+spentCredits
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT operation, `+sum+` FROM credit_ledger
		 WHERE workspace_id = $1 AND created_at >= $2 AND created_at < $3`+where+`
		 GROUP BY operation`,
		workspaceID, from, to)
	if err != nil {
		return nil, fmt.Errorf("ledger by operation: %w", err)
	}
	defer rows.Close()

	byOp := make(map[string]int64)
	for rows.Next() {
		var op string
		var total int64
		if err := rows.Scan(&op, &total); err != nil {
			return nil, fmt.Errorf("scan ledger by operation: %w", err)
		}
		byOp[op] = total
	}
	return byOp, rows.Err()
}

// ---------------------------------------------------------------------------
// Feature Overrides
// ---------------------------------------------------------------------------

func (s *PgBillingStore) GetFeatureOverrides(ctx context.Context, workspaceID string) ([]FeatureOverride, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, feature, enabled, reason, created_by, created_at, expires_at
		 FROM feature_overrides
		 WHERE workspace_id = $1 AND (expires_at IS NULL OR expires_at > NOW())
		 ORDER BY created_at`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("get feature overrides: %w", err)
	}
	defer rows.Close()

	var overrides []FeatureOverride
	for rows.Next() {
		var o FeatureOverride
		var feat, reason sql.NullString
		if err := rows.Scan(&o.ID, &o.WorkspaceID, &feat, &o.Enabled, &reason,
			&o.CreatedBy, &o.CreatedAt, &o.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan feature override: %w", err)
		}
		o.Feature = Feature(feat.String)
		o.Reason = reason.String
		overrides = append(overrides, o)
	}
	return overrides, rows.Err()
}

func (s *PgBillingStore) ListAllFeatureOverrides(ctx context.Context) ([]FeatureOverride, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, feature, enabled, reason, created_by, created_at, expires_at
		 FROM feature_overrides
		 WHERE expires_at IS NULL OR expires_at > NOW()
		 ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list all feature overrides: %w", err)
	}
	defer rows.Close()

	var overrides []FeatureOverride
	for rows.Next() {
		var o FeatureOverride
		var feat, reason sql.NullString
		if err := rows.Scan(&o.ID, &o.WorkspaceID, &feat, &o.Enabled, &reason,
			&o.CreatedBy, &o.CreatedAt, &o.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan feature override: %w", err)
		}
		o.Feature = Feature(feat.String)
		o.Reason = reason.String
		overrides = append(overrides, o)
	}
	return overrides, rows.Err()
}

func (s *PgBillingStore) SetFeatureOverride(ctx context.Context, override *FeatureOverride) error {
	if override.ID == "" {
		override.ID = id.New()
	}
	if override.CreatedAt.IsZero() {
		override.CreatedAt = time.Now().UTC()
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO feature_overrides (id, workspace_id, feature, enabled, reason, created_by, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT (workspace_id, feature) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			reason = EXCLUDED.reason,
			created_by = EXCLUDED.created_by,
			created_at = EXCLUDED.created_at,
			expires_at = EXCLUDED.expires_at`,
		override.ID, override.WorkspaceID, string(override.Feature), override.Enabled,
		override.Reason, override.CreatedBy, override.CreatedAt, override.ExpiresAt)
	if err != nil {
		return fmt.Errorf("set feature override: %w", err)
	}
	return nil
}

func (s *PgBillingStore) DeleteFeatureOverride(ctx context.Context, workspaceID string, feature Feature) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM feature_overrides WHERE workspace_id = $1 AND feature = $2`,
		workspaceID, string(feature))
	if err != nil {
		return fmt.Errorf("delete feature override: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("feature override not found")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Notes
// ---------------------------------------------------------------------------

func (s *PgBillingStore) ListNotes(ctx context.Context, workspaceID string) ([]WorkspaceNote, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, author_email, content, created_at
		 FROM workspace_notes WHERE workspace_id = $1
		 ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list notes: %w", err)
	}
	defer rows.Close()

	var notes []WorkspaceNote
	for rows.Next() {
		var n WorkspaceNote
		if err := rows.Scan(&n.ID, &n.WorkspaceID, &n.AuthorEmail, &n.Content, &n.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan note: %w", err)
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

func (s *PgBillingStore) AddNote(ctx context.Context, note *WorkspaceNote) error {
	if note.CreatedAt.IsZero() {
		note.CreatedAt = time.Now().UTC()
	}
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO workspace_notes (workspace_id, author_email, content, created_at)
		 VALUES ($1, $2, $3, $4) RETURNING id`,
		note.WorkspaceID, note.AuthorEmail, note.Content, note.CreatedAt).
		Scan(&note.ID)
	if err != nil {
		return fmt.Errorf("add note: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Upsells
// ---------------------------------------------------------------------------

func (s *PgBillingStore) GetUpsellOpportunities(ctx context.Context) ([]UpsellOpportunity, error) {
	// Delegate to the upsell detection queries.
	return detectUpsells(ctx, s.db.DB)
}

// ---------------------------------------------------------------------------
// Metrics
// ---------------------------------------------------------------------------

func (s *PgBillingStore) GetPlatformMetrics(ctx context.Context) (*PlatformMetrics, error) {
	var m PlatformMetrics

	// Active workspaces: those that actually consumed credits this month (a
	// debit ledger entry). An allocation is no sign of activity: only paid plans
	// have one for the current period, and the rows of a trial or a purchase have a
	// period without an end, so they would count every workspace ever created.
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT workspace_id) FROM credit_ledger
		 WHERE created_at >= $1 AND `+spentCredits, MonthStart(time.Now().UTC())).Scan(&m.ActiveWorkspaces)
	if err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("active workspaces: %w", err)
	}

	// The revenue is the price of the paid seats. A plan without a subscription in
	// Stripe is not paid: an administrator gave it. A test card pays nothing either.
	err = s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(seat_count), 0) * $2::numeric / 100 FROM subscriptions
		  WHERE plan = $1 AND status = 'active' AND COALESCE(stripe_subscription_id, '') <> '' AND NOT stripe_sandbox`,
		string(PlanTeam), PriceCents[PlanTeam]).Scan(&m.MRR)
	if err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("mrr: %w", err)
	}

	// Credit utilization across the present credits of every plan.
	now := time.Now().UTC()
	err = s.db.QueryRowContext(ctx,
		`SELECT COALESCE(
			AVG(CASE WHEN credits_total > 0 THEN (credits_used::float / credits_total) * 100 ELSE 0 END),
			0)
		 FROM (`+currentPlanCredits+` ORDER BY a.workspace_id, a.week_end DESC) p`,
		MonthStart(now), MonthEnd(now)).Scan(&m.CreditUtilizationPct)
	if err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("credit utilization: %w", err)
	}

	return &m, nil
}

// ---------------------------------------------------------------------------
// Events
// ---------------------------------------------------------------------------

func (s *PgBillingStore) ListBillingEvents(ctx context.Context, limit, offset int, eventType string) ([]BillingEvent, error) {
	var rows *sql.Rows
	var err error
	if eventType != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, workspace_id, event_type, detail, created_at
			 FROM billing_events WHERE event_type = $1
			 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
			eventType, limit, offset)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, workspace_id, event_type, detail, created_at
			 FROM billing_events
			 ORDER BY created_at DESC LIMIT $1 OFFSET $2`,
			limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("list billing events: %w", err)
	}
	defer rows.Close()

	var events []BillingEvent
	for rows.Next() {
		var e BillingEvent
		if err := rows.Scan(&e.ID, &e.WorkspaceID, &e.EventType, &e.Detail, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan billing event: %w", err)
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (s *PgBillingStore) RecordBillingEvent(ctx context.Context, event *BillingEvent) error {
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO billing_events (workspace_id, event_type, detail, created_at)
		 VALUES ($1, $2, $3, $4) RETURNING id`,
		event.WorkspaceID, event.EventType, event.Detail, event.CreatedAt).
		Scan(&event.ID)
	if err != nil {
		return fmt.Errorf("record billing event: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Webhook idempotency
// ---------------------------------------------------------------------------

func (s *PgBillingStore) MarkStripeEventProcessed(ctx context.Context, eventID, eventType string) (bool, error) {
	// Insert-first with ON CONFLICT DO NOTHING: the first delivery inserts a row
	// (one row affected, alreadyProcessed=false); duplicate deliveries conflict
	// on the primary key and affect zero rows (alreadyProcessed=true).
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO processed_stripe_events (event_id, event_type)
		 VALUES ($1, $2)
		 ON CONFLICT (event_id) DO NOTHING`,
		eventID, eventType)
	if err != nil {
		return false, fmt.Errorf("mark stripe event processed: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("mark stripe event processed rows affected: %w", err)
	}
	return n == 0, nil
}

func (s *PgBillingStore) UnmarkStripeEvent(ctx context.Context, eventID string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM processed_stripe_events WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("unmark stripe event: %w", err)
	}
	return nil
}

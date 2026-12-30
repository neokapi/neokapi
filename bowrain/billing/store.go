package billing

import (
	"context"
	"time"
)

// BillingStore persists subscription, credit, and billing-related data.
type BillingStore interface {
	// Subscriptions
	GetSubscription(ctx context.Context, workspaceID string) (*Subscription, error)
	UpsertSubscription(ctx context.Context, sub *Subscription) error
	ListSubscriptions(ctx context.Context, limit, offset int) ([]*Subscription, error)

	// StartTrial creates the subscription of a trial without a card for a workspace
	// that has none. The account userID gets the one-time credits with its first
	// trial, and credited is true then. Every other workspace starts with a balance
	// of 0. started is false for a workspace that has a billing record already, and
	// nothing changes then.
	StartTrial(ctx context.Context, userID string, sub *Subscription, credits int64) (started, credited bool, err error)

	// OfferTrial reserves the trial of the account userID for a workspace that it has
	// just created. The trial starts with a card (TakeTrialOffer), and until then the
	// workspace has no plan and a balance of 0. offered is false for an account that
	// had its trial, or that has it reserved for another workspace, and nothing
	// changes then.
	OfferTrial(ctx context.Context, userID, workspaceID string) (offered bool, err error)

	// TakeTrialOffer marks the trial that is reserved for a workspace as used, and
	// adds its one-time credits. A second time changes nothing. credited is false when
	// the card (StripeClient.TrialCard) is empty, or gave them to another workspace
	// before. The trial then has a balance of 0.
	TakeTrialOffer(ctx context.Context, workspaceID, card string, credits int64) (credited bool, err error)

	// TrialCredits returns how many one-time credits a workspace got for its trial.
	TrialCredits(ctx context.Context, workspaceID string) (int64, error)

	// SetStripeCustomer stores the workspace's Stripe customer and leaves the
	// rest of its subscription as it is.
	SetStripeCustomer(ctx context.Context, workspaceID, customerID string) error

	// SetPlannedSeats stores the number of seats from the next period on, or 0
	// when no change is planned, and leaves the rest of the subscription as it is.
	SetPlannedSeats(ctx context.Context, workspaceID string, seats int) error

	// LockBilling locks the workspace's subscription against another change, in
	// this instance of the server and in the others, and returns the unlock. A
	// change that reads the subscription and then writes it, or that makes a
	// purchase in Stripe, runs under this lock.
	LockBilling(ctx context.Context, workspaceID string) (unlock func(), err error)

	// Credits

	// GetCurrentAllocation returns the credits of the workspace's plan that apply now:
	// those of the latest payment of its subscription, or those of this calendar month
	// for a plan that was given without one. The error is sql.ErrNoRows when it has none.
	GetCurrentAllocation(ctx context.Context, workspaceID string) (*CreditAllocation, error)
	DeductCredits(ctx context.Context, workspaceID string, amount int64, op string, refID string) error
	CheckCredits(ctx context.Context, workspaceID string) (remaining int64, err error)
	GrantCredits(ctx context.Context, workspaceID string, amount int64, source string) error

	// GrantPurchasedCredits grants a one-time credit pack idempotently, keyed on
	// referenceID (the Stripe checkout session id). It returns granted=false when
	// the reference was already granted — a duplicate webhook delivery — so the
	// caller can treat it as success without re-crediting. See the PgBillingStore
	// implementation for why the webhook's marker-rollback makes this necessary.
	GrantPurchasedCredits(ctx context.Context, workspaceID string, amount int64, referenceID string) (granted bool, err error)

	// GrantPaidCredits adds the credits of a paid invoice to the period that it pays
	// for, once for an invoice. granted is false when they were added before, and for
	// an invoice that gives none.
	GrantPaidCredits(ctx context.Context, paid PaidCredits) (granted bool, err error)

	// GrantTrialCredits grants the workspace's one-time trial credits
	// (source='trial', non-expiring). At most one grant per workspace, EVER —
	// keyed on the allocation table's unique constraint, so it is safe to call
	// again. Returns granted=false when the workspace already has its grant.
	//
	// An amount of 0 is for a workspace that gets none. Its balance is then 0. A
	// workspace without any allocation has no balance to check, and no limit.
	GrantTrialCredits(ctx context.Context, workspaceID string, amount int64) (granted bool, err error)

	// HasTrialCredits reports whether GrantTrialCredits or StartTrial was done for
	// the workspace, with any amount.
	HasTrialCredits(ctx context.Context, workspaceID string) (bool, error)

	// Ledger
	GetLedger(ctx context.Context, workspaceID string, from, to time.Time) ([]LedgerEntry, error)

	// GetLedgerPage returns one page of the ledger, filtered and counted in
	// SQL. It is what a client-facing history view reads: GetLedger returns
	// the whole window and is for callers that need every row.
	GetLedgerPage(ctx context.Context, workspaceID string, q LedgerQuery) (*LedgerPage, error)

	// GetUsageByOperation sums the debits in the window per operation, so the
	// usage breakdown does not depend on how many entries a page carries.
	GetUsageByOperation(ctx context.Context, workspaceID string, from, to time.Time) (map[string]int64, error)

	// GetNetByOperation sums EVERY movement in the window per operation, signed:
	// a debit stays negative, a purchase or grant positive.
	//
	// It exists because GetUsageByOperation answers a narrower question than its
	// key set suggests. Summing `amount < 0` only, it never mentions purchase,
	// grant, expire or plan_reset — so a client deriving the ledger's operation
	// filter from it could not offer the operations the ledger table right below
	// was displaying. This one names every operation the window contains.
	GetNetByOperation(ctx context.Context, workspaceID string, from, to time.Time) (map[string]int64, error)

	// Feature overrides
	GetFeatureOverrides(ctx context.Context, workspaceID string) ([]FeatureOverride, error)
	ListAllFeatureOverrides(ctx context.Context) ([]FeatureOverride, error)
	SetFeatureOverride(ctx context.Context, override *FeatureOverride) error
	DeleteFeatureOverride(ctx context.Context, workspaceID string, feature Feature) error

	// Notes
	ListNotes(ctx context.Context, workspaceID string) ([]WorkspaceNote, error)
	AddNote(ctx context.Context, note *WorkspaceNote) error

	// Upsells
	GetUpsellOpportunities(ctx context.Context) ([]UpsellOpportunity, error)

	// Metrics
	GetPlatformMetrics(ctx context.Context) (*PlatformMetrics, error)

	// Events
	ListBillingEvents(ctx context.Context, limit, offset int, eventType string) ([]BillingEvent, error)
	RecordBillingEvent(ctx context.Context, event *BillingEvent) error

	// Webhook idempotency
	//
	// MarkStripeEventProcessed records that a Stripe webhook event has been
	// processed. It returns alreadyProcessed=true when the event ID was already
	// present (i.e. this is a duplicate delivery), allowing callers to
	// short-circuit before re-applying side effects such as granting credits.
	// The insert uses ON CONFLICT DO NOTHING so concurrent duplicate deliveries
	// race to a single winner.
	MarkStripeEventProcessed(ctx context.Context, eventID, eventType string) (alreadyProcessed bool, err error)

	// UnmarkStripeEvent removes the processed marker for an event ID. It is used
	// to roll back the idempotency claim when downstream processing fails, so a
	// retried delivery is reprocessed instead of being silently skipped.
	UnmarkStripeEvent(ctx context.Context, eventID string) error
}

package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// WithdrawalDays is how long a customer can withdraw from a purchase. They get their
// money back, without the part for the credits that they used. The law gives consumers in
// Norway, the EU and the United Kingdom 14 days, and Bowrain gives them to every
// customer.
const WithdrawalDays = 14

// lateWithdrawal is how long Bowrain accepts a withdrawal after the last day. The day
// ends later in another time zone. When it is on a weekend or a public holiday, the
// next working day is the last one, and the longest such break is Easter in Norway,
// from Thursday to Monday.
const lateWithdrawal = 5 * 24 * time.Hour

// PurchaseKind is what a customer bought.
type PurchaseKind string

const (
	// PurchaseTrial is a subscription that starts with a trial. Nothing is paid yet.
	PurchaseTrial PurchaseKind = "trial"
	// PurchasePlan is a subscription with its first payment for a plan. The payment after a
	// trial and the one for a higher plan are too, so the days for a withdrawal start
	// again with them.
	PurchasePlan PurchaseKind = "plan"
	// PurchaseCredits is a credit pack.
	PurchaseCredits PurchaseKind = "credit_pack"
)

// Purchase is something that a workspace bought. A renewal is not one.
type Purchase struct {
	WorkspaceID string
	// ID is from Stripe: the subscription of a trial, the invoice of a plan, and the
	// Checkout session of a credit pack.
	ID   string
	Kind PurchaseKind
	// SubscriptionID and Plan are empty for a credit pack.
	SubscriptionID string
	Plan           Plan
	BoughtAt       time.Time
	// PaidSince is the time of the first payment that a withdrawal from a PurchasePlan pays
	// back. A customer who moves to a higher plan soon after the first purchase gets the
	// money for both.
	PaidSince time.Time
	// Sandbox is true for a test purchase.
	Sandbox bool
	// StartRequested is true when the customer asked for a start before the days for a
	// withdrawal are over (RequestStart). Without it, used credits cost nothing after a
	// withdrawal.
	StartRequested bool
	// WithdrawnAt is when the customer withdrew, or nil. WithdrawnBy is the person.
	WithdrawnAt *time.Time
	WithdrawnBy string
	// Refunded is what the customer got back, with the VAT, in the smallest unit of
	// Currency. Both are set when the withdrawal is complete.
	Refunded int64
	Currency string
}

// WithdrawUntil returns the last day on which the customer can withdraw.
func (p Purchase) WithdrawUntil() time.Time {
	return p.BoughtAt.UTC().Truncate(24*time.Hour).AddDate(0, 0, WithdrawalDays)
}

// boughtSince is the earliest purchase from which a customer can withdraw now.
func boughtSince(now time.Time) time.Time {
	return now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -WithdrawalDays).Add(-lateWithdrawal)
}

// PurchaseStore has the purchases of the workspaces.
type PurchaseStore interface {
	// RecordPurchase stores a purchase. A second time changes only the plan of a trial.
	RecordPurchase(ctx context.Context, p Purchase) error
	// OpenPurchases returns the purchases from which a workspace can withdraw, from the
	// newest.
	OpenPurchases(ctx context.Context, workspaceID string, now time.Time) ([]Purchase, error)
	// Withdraw marks a purchase of OpenPurchases as withdrawn by a person. It returns
	// sql.ErrNoRows when the workspace cannot withdraw from it.
	Withdraw(ctx context.Context, workspaceID, id, userID string, now time.Time) (Purchase, error)
	// RequestStart stores that a person asked for an immediate start of what the
	// workspace buys next. It is for a PurchasePlan, with or without a trial, or for
	// PurchaseCredits. The purchase keeps it.
	RequestStart(ctx context.Context, workspaceID string, kind PurchaseKind, userID string, now time.Time) error
	// UnusedCredits returns the use of the credits that payments for a purchase gave, by
	// payment: the invoice, or the Checkout session of a credit pack. A payment whose
	// credits are not added yet is not in the result.
	UnusedCredits(ctx context.Context, p Purchase, payments []string) (map[string]CreditUse, error)
	// TakeBackCredits removes the unused credits of a withdrawn purchase, and stores what
	// it returns. So a second call removes nothing, and returns the same for a payment.
	TakeBackCredits(ctx context.Context, p Purchase, payments []string) (map[string]CreditUse, error)
	// TakeBackRefunded removes the credits for money that a customer got back outside
	// Bowrain, as far as they are unused, and returns how many. A second call for the same
	// refund changes nothing. A refund whose payment has no credits yet stays open.
	TakeBackRefunded(ctx context.Context, r PaymentRefund) (int64, error)
	// ApplyRefunds does it for the open refunds of a payment. It runs after the credits of
	// each payment are added.
	ApplyRefunds(ctx context.Context, workspaceID, payment string) (int64, error)
	// SettleWithdrawal stores what the customer got back.
	SettleWithdrawal(ctx context.Context, p Purchase, refunded int64, currency string) error
	// UnsettledWithdrawals returns the withdrawals that are not complete.
	UnsettledWithdrawals(ctx context.Context) ([]Purchase, error)
	// PurchasesToConfirm returns the purchases and the withdrawals since a time
	// about which the owner has no email. Without a workspace it is those of all.
	PurchasesToConfirm(ctx context.Context, workspaceID string, since time.Time) ([]Purchase, error)
}

// CreditUse is how many of the credits for a payment are left.
type CreditUse struct {
	// Allocation has the credits. Payments for one period have the same one.
	Allocation string `json:"allocation"`
	Granted    int64  `json:"granted"`
	Unused     int64  `json:"unused"`
}

// refundOf returns the part of an amount that the unused credits have, rounded up.
func (u CreditUse) refundOf(amount int64) int64 {
	if u.Granted <= 0 {
		return amount
	}
	return (amount*u.Unused + u.Granted - 1) / u.Granted
}

const purchaseColumns = `p.workspace_id, p.id, p.kind, p.stripe_subscription_id, p.bought_at, p.stripe_sandbox,
	p.start_requested_at IS NOT NULL, p.withdrawn_at, p.withdrawn_by, p.refunded, p.currency, p.plan,
	COALESCE((SELECT MIN(f.bought_at) FROM billing_purchases f
	           WHERE f.workspace_id = p.workspace_id AND f.stripe_subscription_id = p.stripe_subscription_id
	             AND p.kind = 'plan' AND f.kind = 'plan'
	             AND f.bought_at BETWEEN p.bought_at - INTERVAL '14 days' AND p.bought_at), p.bought_at)`

// openPurchase is the condition for a purchase from which the customer can withdraw. $2
// is boughtSince. The first payment takes the place of the trial before it, a higher plan
// that of the one before it, and a withdrawn subscription has no purchases left. A workspace that changed its account of
// Stripe has only those of the present one.
const openPurchase = `p.withdrawn_at IS NULL AND p.bought_at >= $2
	AND p.stripe_sandbox = COALESCE((SELECT s.stripe_sandbox FROM subscriptions s WHERE s.workspace_id = p.workspace_id), FALSE)
	AND NOT EXISTS (
		SELECT 1 FROM billing_purchases o
		 WHERE o.workspace_id = p.workspace_id AND o.stripe_subscription_id = p.stripe_subscription_id
		   AND p.stripe_subscription_id <> '' AND o.id <> p.id
		   AND (o.kind = 'plan' AND p.kind = 'trial'
		        OR o.kind = 'plan' AND p.kind = 'plan' AND (o.bought_at, o.id) > (p.bought_at, p.id)
		        OR o.kind IN ('trial', 'plan') AND o.withdrawn_at IS NOT NULL))`

// sqlRunner is a database or a transaction.
type sqlRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// RequestStart implements PurchaseStore.
func (s *PgBillingStore) RequestStart(ctx context.Context, workspaceID string, kind PurchaseKind, userID string, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO billing_start_requests (workspace_id, kind, requested_at, requested_by) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (workspace_id, kind) DO UPDATE SET requested_at = EXCLUDED.requested_at, requested_by = EXCLUDED.requested_by`,
		workspaceID, string(kind), now.UTC(), userID)
	if err != nil {
		return fmt.Errorf("record the request for an immediate start: %w", err)
	}
	return nil
}

// recordPurchase stores a purchase in the account of Stripe that the workspace pays in,
// with the request for an immediate start.
func recordPurchase(ctx context.Context, db sqlRunner, p Purchase) error {
	if p.BoughtAt.IsZero() {
		p.BoughtAt = time.Now()
	}
	// The first payment after a trial has the request from the start of the trial.
	request := p.Kind
	if request == PurchaseTrial {
		request = PurchasePlan
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO billing_purchases (workspace_id, id, kind, stripe_subscription_id, bought_at, stripe_sandbox,
			start_requested_at, start_requested_by, plan)
		 SELECT w.id, $2, $3, $4, $5::timestamptz, COALESCE(s.stripe_sandbox, FALSE), r.requested_at, COALESCE(r.requested_by, ''), $7
		   FROM (SELECT $1::text AS id) w
		   LEFT JOIN subscriptions s ON s.workspace_id = w.id
		   LEFT JOIN billing_start_requests r ON r.workspace_id = w.id AND r.kind = $6
		 ON CONFLICT (workspace_id, id) DO UPDATE SET plan = EXCLUDED.plan
		  WHERE billing_purchases.kind = 'trial' AND billing_purchases.withdrawn_at IS NULL`,
		p.WorkspaceID, p.ID, string(p.Kind), p.SubscriptionID, p.BoughtAt.UTC(), string(request), string(p.Plan))
	if err != nil {
		return fmt.Errorf("record a purchase: %w", err)
	}
	return nil
}

// RecordPurchase implements PurchaseStore.
func (s *PgBillingStore) RecordPurchase(ctx context.Context, p Purchase) error {
	return recordPurchase(ctx, s.db, p)
}

func (s *PgBillingStore) purchases(ctx context.Context, where string, args ...any) ([]Purchase, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+purchaseColumns+` FROM billing_purchases p WHERE `+where+` ORDER BY p.bought_at DESC, p.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read the purchases: %w", err)
	}
	defer rows.Close()
	var out []Purchase
	for rows.Next() {
		p, err := scanPurchase(rows)
		if err != nil {
			return nil, fmt.Errorf("read a purchase: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func scanPurchase(row interface{ Scan(dest ...any) error }) (Purchase, error) {
	var p Purchase
	var kind string
	err := row.Scan(&p.WorkspaceID, &p.ID, &kind, &p.SubscriptionID, &p.BoughtAt, &p.Sandbox,
		&p.StartRequested, &p.WithdrawnAt, &p.WithdrawnBy, &p.Refunded, &p.Currency, &p.Plan, &p.PaidSince)
	p.Kind = PurchaseKind(kind)
	return p, err
}

// OpenPurchases implements PurchaseStore.
func (s *PgBillingStore) OpenPurchases(ctx context.Context, workspaceID string, now time.Time) ([]Purchase, error) {
	return s.purchases(ctx, `p.workspace_id = $1 AND `+openPurchase, workspaceID, boughtSince(now))
}

// Withdraw implements PurchaseStore.
func (s *PgBillingStore) Withdraw(ctx context.Context, workspaceID, id, userID string, now time.Time) (Purchase, error) {
	p, err := scanPurchase(s.db.QueryRowContext(ctx,
		`UPDATE billing_purchases p SET withdrawn_at = $4, withdrawn_by = $5
		  WHERE p.workspace_id = $1 AND p.id = $3 AND `+openPurchase+`
		 RETURNING `+purchaseColumns, workspaceID, boughtSince(now), id, now.UTC(), userID))
	if err != nil {
		return Purchase{}, fmt.Errorf("withdraw from a purchase: %w", err)
	}
	return p, nil
}

const (
	// opWithdrawal is the ledger operation for the credits of a withdrawn purchase. The
	// purchase is the reference.
	opWithdrawal = "withdrawal"
	// opRefund is the one for the credits of a PaymentRefund, which is the reference.
	opRefund = "refund"

	// opsOfPayments has the operations of the credits that a payment gave.
	opsOfPayments = `'` + opPayment + `', 'purchase'`
	// spentCredits is the condition for a ledger entry of credits that were used. The ones
	// that were taken back were not.
	spentCredits = `amount < 0 AND operation NOT IN ('` + opWithdrawal + `', '` + opRefund + `')`
)

// UnusedCredits implements PurchaseStore.
func (s *PgBillingStore) UnusedCredits(ctx context.Context, p Purchase, payments []string) (map[string]CreditUse, error) {
	return s.creditUse(ctx, p, payments, false)
}

// TakeBackCredits implements PurchaseStore.
func (s *PgBillingStore) TakeBackCredits(ctx context.Context, p Purchase, payments []string) (map[string]CreditUse, error) {
	return s.creditUse(ctx, p, payments, true)
}

// creditUse returns the use of the credits that payments gave, and with take removes
// what is unused.
func (s *PgBillingStore) creditUse(ctx context.Context, p Purchase, payments []string, take bool) (map[string]CreditUse, error) {
	uses := map[string]CreditUse{}
	plan, err := s.planCredits(ctx, p.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("the credits of the plan: %w", err)
	}
	err = inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		lock := ""
		if take {
			lock = " FOR UPDATE"
			if err := lockCredits(ctx, tx, p.WorkspaceID); err != nil {
				return err
			}
		}
		var stored []byte
		if err := tx.QueryRowContext(ctx,
			`SELECT credit_use FROM billing_purchases WHERE workspace_id = $1 AND id = $2`+lock, p.WorkspaceID, p.ID).Scan(&stored); err != nil {
			return err
		}
		if err := json.Unmarshal(stored, &uses); err != nil {
			return err
		}
		known := len(uses)
		for _, payment := range payments {
			if _, ok := uses[payment]; ok {
				continue
			}
			use, err := useOf(ctx, tx, p, payment, uses, plan.rowID(), lock)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if take && !hasAllocation(uses, use.Allocation) {
				if err := takeBack(ctx, tx, p.WorkspaceID, use, opWithdrawal, p.ID); err != nil {
					return err
				}
			}
			uses[payment] = use
		}
		if !take || len(uses) == known {
			return nil
		}
		stored, err := json.Marshal(uses)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE billing_purchases SET credit_use = $3 WHERE workspace_id = $1 AND id = $2`, p.WorkspaceID, p.ID, string(stored))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("the credits of a purchase: %w", err)
	}
	return uses, nil
}

func hasAllocation(uses map[string]CreditUse, id string) bool {
	for _, u := range uses {
		if u.Allocation == id {
			return true
		}
	}
	return false
}

// useOf reads the use of the credits that one payment gave. It returns sql.ErrNoRows when
// they are not added yet.
//
// A subscription has all the credits of its period, so their use is the same for each
// payment in it. The credits of a pack are used after all others in their allocation.
// Work that runs has reserved its credits, and those count as used. The
// credits that were taken back for a refund count as never given.
func useOf(ctx context.Context, tx *sql.Tx, p Purchase, payment string, uses map[string]CreditUse, planID, lock string) (CreditUse, error) {
	if lock != "" {
		lock += " OF a"
	}
	var granted, total, used, refunded int64
	var id, source string
	if err := tx.QueryRowContext(ctx,
		`SELECT a.id, a.source, l.amount, a.credits_total, a.credits_used,
		        (SELECT COALESCE(SUM(r.credits), 0) FROM billing_refunds r WHERE r.workspace_id = $1 AND r.payment = $2)
		   FROM credit_ledger l JOIN credit_allocations a ON a.id = l.allocation_id
		  WHERE l.workspace_id = $1 AND l.reference_id = $2 AND l.reference_id <> ''
		    AND l.operation IN (`+opsOfPayments+`)
		  LIMIT 1`+lock,
		p.WorkspaceID, payment).Scan(&id, &source, &granted, &total, &used, &refunded); err != nil {
		return CreditUse{}, err
	}
	if p.Kind == PurchasePlan {
		for _, u := range uses {
			if u.Allocation == id {
				return u, nil
			}
		}
		granted = total
	} else {
		granted -= refunded
	}
	left := total - used
	if id == planID || source == SourcePurchased {
		reserved, err := reservedFrom(ctx, tx, p, planID)
		if err != nil {
			return CreditUse{}, err
		}
		left -= reserved
	}
	return CreditUse{Allocation: id, Granted: granted, Unused: max(min(granted, left), 0)}, nil
}

// reservedFrom returns how many of the credits that running work has reserved can be
// charged to those of a purchase. The credits that stay after a withdrawal from a plan or
// a pack pay for that work first.
func reservedFrom(ctx context.Context, tx *sql.Tx, p Purchase, planID string) (int64, error) {
	other := ""
	switch p.Kind {
	case PurchasePlan:
		other = SourcePurchased
	case PurchaseCredits:
		other = SourcePayment
	}
	var reserved, elsewhere int64
	err := tx.QueryRowContext(ctx,
		`SELECT (SELECT COALESCE(SUM(credits), 0) FROM credit_reservations WHERE workspace_id = $1 AND expires_at > NOW()),
		        (SELECT COALESCE(SUM(GREATEST(credits_total - credits_used, 0)), 0) FROM credit_allocations
		          WHERE workspace_id = $1 AND $2 <> ''
		            AND (source = 'trial' OR source = 'purchased' AND $2 = 'purchased' OR id = $3 AND $2 = 'payment'))`,
		p.WorkspaceID, other, planID).Scan(&reserved, &elsewhere)
	if err != nil {
		return 0, fmt.Errorf("read the reserved credits: %w", err)
	}
	return max(reserved-elsewhere, 0), nil
}

// takeBack removes the unused credits of a payment from their allocation.
func takeBack(ctx context.Context, tx *sql.Tx, workspaceID string, use CreditUse, op, reference string) error {
	if use.Unused <= 0 {
		return nil
	}
	var balance int64
	if err := tx.QueryRowContext(ctx,
		`UPDATE credit_allocations SET credits_total = credits_total - $2 WHERE id = $1 RETURNING credits_total - credits_used`,
		use.Allocation, use.Unused).Scan(&balance); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation, reference_id)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		workspaceID, use.Allocation, -use.Unused, balance, op, reference)
	return err
}

// SettleWithdrawal implements PurchaseStore.
func (s *PgBillingStore) SettleWithdrawal(ctx context.Context, p Purchase, refunded int64, currency string) error {
	err := inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		settled, err := changes(ctx, tx,
			`UPDATE billing_purchases SET settled_at = $3, refunded = $4, currency = $5
			  WHERE workspace_id = $1 AND id = $2 AND withdrawn_at IS NOT NULL AND settled_at IS NULL`,
			p.WorkspaceID, p.ID, time.Now().UTC(), refunded, currency)
		if err != nil || !settled {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO billing_events (workspace_id, event_type, detail) VALUES ($1, 'purchase_withdrawn', $2)`,
			p.WorkspaceID, fmt.Sprintf("The customer withdrew from %s (%s), and gets %d %s back", p.ID, p.Kind, refunded, currency))
		return err
	})
	if err != nil {
		return fmt.Errorf("complete a withdrawal: %w", err)
	}
	return nil
}

// UnsettledWithdrawals implements PurchaseStore.
func (s *PgBillingStore) UnsettledWithdrawals(ctx context.Context) ([]Purchase, error) {
	return s.purchases(ctx, `p.withdrawn_at IS NOT NULL AND p.settled_at IS NULL`)
}

// PurchasesToConfirm implements PurchaseStore. A purchase that was withdrawn before its
// email needs only the one about the withdrawal.
func (s *PgBillingStore) PurchasesToConfirm(ctx context.Context, workspaceID string, since time.Time) ([]Purchase, error) {
	return s.purchases(ctx,
		`($1 = '' OR p.workspace_id = $1)
		 AND (p.withdrawn_at IS NULL AND p.bought_at >= $2 OR p.withdrawn_at >= $2)
		 AND NOT EXISTS (SELECT 1 FROM billing_notices n
		                  WHERE n.workspace_id = p.workspace_id AND n.occasion = p.id
		                    AND n.notice = CASE WHEN p.withdrawn_at IS NULL THEN $3 ELSE $4 END)`,
		workspaceID, since.UTC(), string(NoticePurchase), string(NoticeWithdrawal))
}

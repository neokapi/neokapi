package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// Notice is a kind of email about billing. A workspace gets each one once for an
// occasion, such as the end of its trial (billing_notices).
type Notice string

const (
	// NoticeTrialEnds is the email before a trial ends. Its occasion is the end, so
	// a trial that got more days has a new one.
	NoticeTrialEnds Notice = "trial_ends"
	// NoticeCreditsLow is the email about creditsLowShare. Its occasion is the period
	// of the credits (creditOccasion).
	NoticeCreditsLow Notice = "credits_low"
	// NoticeCreditsUsedUp is the email about a balance of zero. Its occasion is the
	// period of the credits.
	NoticeCreditsUsedUp Notice = "credits_used_up"
	// NoticePaymentDue is the email about a failed payment. Its occasion is the
	// invoice, whose payment Stripe tries more than once.
	NoticePaymentDue Notice = "payment_due"
	// NoticePaymentConfirm is the email about a payment that waits for the buyer's
	// confirmation at the bank. Its occasion is the invoice.
	NoticePaymentConfirm Notice = "payment_confirm"
	// NoticePurchase is the confirmation of a purchase, with the right to withdraw from
	// it. Its occasion is the purchase.
	NoticePurchase Notice = "purchase"
	// NoticeWithdrawal is the confirmation of a withdrawal. Its occasion is the purchase.
	NoticeWithdrawal Notice = "withdrawal"
	// NoticeRunning is the email that a subscription runs. Its occasion is the day on
	// which it is due (RunningSubscriptions).
	NoticeRunning Notice = "subscription_running"
)

// creditsLowShare is the used part of the credits of the plan at which the owner gets an
// email.
const creditsLowShare = 0.8

// NoticeStore marks the emails that a workspace got.
type NoticeStore interface {
	// ClaimNotice marks an email as sent, and returns false when it was already. Of
	// several requests or servers, one gets true.
	ClaimNotice(ctx context.Context, workspaceID string, notice Notice, occasion string, now time.Time) (bool, error)
	// ReleaseNotice removes the mark of an email that was not sent.
	ReleaseNotice(ctx context.Context, workspaceID string, notice Notice, occasion string) error
}

// BillingMailer sends the emails about credits and payments. The server implements
// it, which has the mail settings, the owner and the address of the app.
type BillingMailer interface {
	// SendCreditsLow has the day of the next credits in its text.
	SendCreditsLow(ctx context.Context, workspaceID string, used, total int64, next time.Time) error
	SendCreditsUsedUp(ctx context.Context, workspaceID string) error
	// SendPaymentDue writes to the address of the buyer.
	SendPaymentDue(ctx context.Context, workspaceID, email string) error
	// SendPaymentConfirm writes to the address of the buyer.
	SendPaymentConfirm(ctx context.Context, workspaceID, email string) error
	// SendPurchase writes to the owner about a purchase, or about the withdrawal from it.
	SendPurchase(ctx context.Context, p Purchase) error
	// SendRunning writes to the owner that the subscription runs, and how to cancel it.
	SendRunning(ctx context.Context, r RunningSubscription) error
}

// BillingNotifier sends each email about credits and payments once for its occasion.
// All methods can be called on a nil receiver and then do nothing.
type BillingNotifier struct {
	Store  NoticeStore
	Mailer BillingMailer
}

// NotifyCreditsLow sends the email about the credits of a plan that are nearly used
// up. next is the time of the next ones.
func (n *BillingNotifier) NotifyCreditsLow(ctx context.Context, workspaceID string, alloc *CreditAllocation, next time.Time) {
	now := time.Now()
	n.once(ctx, workspaceID, NoticeCreditsLow, creditOccasion(alloc, now), now, func() error {
		return n.Mailer.SendCreditsLow(ctx, workspaceID, alloc.CreditsUsed, alloc.CreditsTotal, next)
	})
}

// NotifyCreditsUsedUp sends the email about a workspace without credits. alloc is the
// credits of its plan, and nil when it has none.
func (n *BillingNotifier) NotifyCreditsUsedUp(ctx context.Context, workspaceID string, alloc *CreditAllocation) {
	now := time.Now()
	n.once(ctx, workspaceID, NoticeCreditsUsedUp, creditOccasion(alloc, now), now, func() error {
		return n.Mailer.SendCreditsUsedUp(ctx, workspaceID)
	})
}

// NotifyPaymentDue sends the email about the failed payment of an invoice.
func (n *BillingNotifier) NotifyPaymentDue(ctx context.Context, email, workspaceID, invoiceID string) {
	n.once(ctx, workspaceID, NoticePaymentDue, invoiceID, time.Now(), func() error {
		return n.Mailer.SendPaymentDue(ctx, workspaceID, email)
	})
}

// NotifyPaymentConfirm sends the email about an invoice whose payment waits for the
// buyer's confirmation at the bank.
func (n *BillingNotifier) NotifyPaymentConfirm(ctx context.Context, email, workspaceID, invoiceID string) {
	n.once(ctx, workspaceID, NoticePaymentConfirm, invoiceID, time.Now(), func() error {
		return n.Mailer.SendPaymentConfirm(ctx, workspaceID, email)
	})
}

// confirmFor is how long after a purchase or a withdrawal its email is tried.
const confirmFor = 7 * 24 * time.Hour

// NotifyPurchases sends the confirmation of each purchase and each complete withdrawal
// for which a workspace has none, or without a workspace for those of all.
func (n *BillingNotifier) NotifyPurchases(ctx context.Context, workspaceID string) {
	if n == nil {
		return
	}
	store, ok := n.Store.(PurchaseStore)
	if !ok {
		return
	}
	now := time.Now()
	list, err := store.PurchasesToConfirm(ctx, workspaceID, now.Add(-confirmFor))
	if err != nil {
		slog.WarnContext(ctx, "cannot read the purchases to confirm", "workspace", workspaceID, "error", err)
		return
	}
	for _, p := range list {
		notice := NoticePurchase
		if p.WithdrawnAt != nil {
			notice = NoticeWithdrawal
		}
		n.once(ctx, p.WorkspaceID, notice, p.ID, now, func() error { return n.Mailer.SendPurchase(ctx, p) })
	}
}

// creditOccasion is the occasion of an email about credits. It is sent once for the
// period of a payment, and once in a calendar month to a workspace whose credits do not
// come with a payment. creditEmailsDueQuery has the same rule in SQL.
func creditOccasion(alloc *CreditAllocation, now time.Time) string {
	if alloc != nil && alloc.Source == SourcePayment {
		return alloc.PeriodStart.UTC().Format(time.DateOnly)
	}
	return MonthStart(now).Format("2006-01")
}

// once sends an email that the workspace has not had for this occasion. After an
// error the next call sends it.
func (n *BillingNotifier) once(ctx context.Context, workspaceID string, notice Notice, occasion string, now time.Time, send func() error) {
	if n == nil || n.Mailer == nil || n.Store == nil {
		return
	}
	first, err := n.Store.ClaimNotice(ctx, workspaceID, notice, occasion, now)
	if err != nil {
		slog.WarnContext(ctx, "an email about billing was not sent", "workspace", workspaceID, "email", notice, "error", err)
		return
	}
	if !first {
		return
	}
	if err := send(); err != nil {
		slog.WarnContext(ctx, "an email about billing was not sent", "workspace", workspaceID, "email", notice, "error", err)
		releaseNotice(ctx, n.Store, workspaceID, notice, occasion)
	}
}

// releaseNotice removes the mark of an email that was not sent, also when the
// request or the server ends now.
func releaseNotice(ctx context.Context, store NoticeStore, workspaceID string, notice Notice, occasion string) {
	if err := store.ReleaseNotice(context.WithoutCancel(ctx), workspaceID, notice, occasion); err != nil {
		slog.WarnContext(ctx, "an email about billing is not tried again", "workspace", workspaceID, "email", notice, "error", err)
	}
}

// ClaimNotice implements NoticeStore.
func (s *PgBillingStore) ClaimNotice(ctx context.Context, workspaceID string, notice Notice, occasion string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO billing_notices (workspace_id, notice, occasion, claimed_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT DO NOTHING`, workspaceID, string(notice), occasion, now.UTC())
	if err != nil {
		return false, fmt.Errorf("mark an email about billing: %w", err)
	}
	marked, err := res.RowsAffected()
	return marked == 1, err
}

// ReleaseNotice implements NoticeStore.
func (s *PgBillingStore) ReleaseNotice(ctx context.Context, workspaceID string, notice Notice, occasion string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM billing_notices WHERE workspace_id = $1 AND notice = $2 AND occasion = $3`,
		workspaceID, string(notice), occasion)
	if err != nil {
		return fmt.Errorf("remove the mark of an email about billing: %w", err)
	}
	return nil
}

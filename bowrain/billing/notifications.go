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
	// NoticeCreditsLow is the email about creditsLowShare. Its occasion is the month.
	NoticeCreditsLow Notice = "credits_low"
	// NoticeCreditsUsedUp is the email about a balance of zero. Its occasion is the
	// month.
	NoticeCreditsUsedUp Notice = "credits_used_up"
	// NoticePaymentDue is the email about a failed payment. Its occasion is the
	// invoice, whose payment Stripe tries more than once.
	NoticePaymentDue Notice = "payment_due"
)

// creditsLowShare is the used part of the monthly credits at which the owner gets an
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
	SendCreditsLow(ctx context.Context, workspaceID string, used, total int64, resetAt time.Time) error
	SendCreditsUsedUp(ctx context.Context, workspaceID string) error
	// SendPaymentDue writes to the address of the buyer.
	SendPaymentDue(ctx context.Context, workspaceID, email string) error
}

// BillingNotifier sends each email about credits and payments once for its occasion.
// All methods can be called on a nil receiver and then do nothing.
type BillingNotifier struct {
	Store  NoticeStore
	Mailer BillingMailer
}

// NotifyCreditsLow sends the email about monthly credits that are nearly used up.
func (n *BillingNotifier) NotifyCreditsLow(ctx context.Context, workspaceID string, used, total int64) {
	now := time.Now()
	n.once(ctx, workspaceID, NoticeCreditsLow, monthOf(now), now, func() error {
		return n.Mailer.SendCreditsLow(ctx, workspaceID, used, total, MonthEnd(now.UTC()))
	})
}

// NotifyCreditsUsedUp sends the email about a workspace without credits.
func (n *BillingNotifier) NotifyCreditsUsedUp(ctx context.Context, workspaceID string) {
	now := time.Now()
	n.once(ctx, workspaceID, NoticeCreditsUsedUp, monthOf(now), now, func() error {
		return n.Mailer.SendCreditsUsedUp(ctx, workspaceID)
	})
}

// NotifyPaymentDue sends the email about the failed payment of an invoice.
func (n *BillingNotifier) NotifyPaymentDue(ctx context.Context, email, workspaceID, invoiceID string) {
	n.once(ctx, workspaceID, NoticePaymentDue, invoiceID, time.Now(), func() error {
		return n.Mailer.SendPaymentDue(ctx, workspaceID, email)
	})
}

// monthOf is the occasion of an email that is sent once a month.
func monthOf(now time.Time) string { return MonthStart(now.UTC()).Format("2006-01") }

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

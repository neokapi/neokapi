package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/stripe/stripe-go/v87"
)

// PaymentRefund is money that a customer got back outside Bowrain: a refund by Link or in
// the Stripe Dashboard, or a dispute that the customer won. A withdrawal in Bowrain is not
// one. It takes back the credits itself (StripeClient.Withdraw).
type PaymentRefund struct {
	// ID is the refund or the dispute in Stripe.
	ID string
	StripePayment
	// Amount is what the customer got back, with the VAT, in the smallest unit of Currency.
	Amount   int64
	Currency string
}

// StripePayment is a payment for credits.
type StripePayment struct {
	WorkspaceID string
	// Payment is the invoice, or the Checkout session of a credit pack. It is the reference
	// of the credits in the ledger.
	Payment string
	// Paid is what the customer paid, with the VAT.
	Paid int64
}

// PaymentOf returns what a payment was for. The result is empty for a payment that is not
// for a workspace.
func (c *StripeClient) PaymentOf(ctx context.Context, paymentIntent string) (StripePayment, error) {
	params := &stripe.InvoicePaymentListParams{Payment: &stripe.InvoicePaymentListPaymentParams{
		Type: stripe.String("payment_intent"), PaymentIntent: stripe.String(paymentIntent),
	}}
	params.AddExpand("data.invoice")
	for p, err := range c.sc.V1InvoicePayments.List(ctx, params).All(ctx) {
		if err != nil {
			return StripePayment{}, fmt.Errorf("find the invoice of a payment: %w", err)
		}
		// A credit pack can have an invoice too, but its credits have the reference of the
		// Checkout session.
		inv := p.Invoice
		if inv == nil || inv.Parent == nil || inv.Parent.SubscriptionDetails == nil {
			continue
		}
		workspaceID := inv.Metadata["workspace_id"]
		if workspaceID == "" {
			workspaceID = inv.Parent.SubscriptionDetails.Metadata["workspace_id"]
		}
		return StripePayment{WorkspaceID: workspaceID, Payment: inv.ID, Paid: inv.AmountPaid}, nil
	}
	for sess, err := range c.sc.V1CheckoutSessions.List(ctx, &stripe.CheckoutSessionListParams{
		PaymentIntent: stripe.String(paymentIntent),
	}).All(ctx) {
		if err != nil {
			return StripePayment{}, fmt.Errorf("find the Checkout session of a payment: %w", err)
		}
		return StripePayment{WorkspaceID: sess.Metadata["workspace_id"], Payment: sess.ID, Paid: sess.AmountTotal}, nil
	}
	return StripePayment{}, nil
}

func (h *WebhookHandler) handleRefund(ctx context.Context, event stripe.Event) error {
	var r stripe.Refund
	if err := json.Unmarshal(event.Data.Raw, &r); err != nil {
		return fmt.Errorf("unmarshal refund: %w", err)
	}
	// One that is pending can still fail. Stripe sends refund.updated when it succeeds.
	if r.Status != stripe.RefundStatusSucceeded || r.PaymentIntent == nil || r.Metadata[purchaseKey] != "" {
		return nil
	}
	return h.paidBack(ctx, r.PaymentIntent.ID, PaymentRefund{ID: r.ID, Amount: r.Amount, Currency: string(r.Currency)})
}

func (h *WebhookHandler) handleDisputeClosed(ctx context.Context, event stripe.Event) error {
	var d stripe.Dispute
	if err := json.Unmarshal(event.Data.Raw, &d); err != nil {
		return fmt.Errorf("unmarshal dispute: %w", err)
	}
	// A prevented dispute is one that Stripe settled with a refund to the customer.
	if d.Status != stripe.DisputeStatusLost && d.Status != stripe.DisputeStatusPrevented || d.PaymentIntent == nil {
		return nil
	}
	return h.paidBack(ctx, d.PaymentIntent.ID, PaymentRefund{ID: d.ID, Amount: d.Amount, Currency: string(d.Currency)})
}

// paidBack takes back the credits for the part of a payment that the customer got back.
// The subscription stays as it is in Stripe.
func (h *WebhookHandler) paidBack(ctx context.Context, paymentIntent string, r PaymentRefund) error {
	if h.subs == nil || h.purchases == nil {
		return nil
	}
	var err error
	if r.StripePayment, err = h.subs.PaymentOf(ctx, paymentIntent); err != nil {
		return err
	}
	if r.WorkspaceID == "" {
		slog.InfoContext(ctx, "a refund is not for a payment of a workspace", "refund", r.ID)
		return nil
	}
	if ignored, err := h.ignores(ctx, r.WorkspaceID); err != nil || ignored {
		return err
	}
	unlock, err := h.store.LockBilling(ctx, r.WorkspaceID)
	if err != nil {
		return err
	}
	defer unlock()
	taken, err := h.purchases.TakeBackRefunded(ctx, r)
	if err != nil {
		return err
	}
	slog.WarnContext(ctx, "a customer got money back outside Bowrain", "workspace", r.WorkspaceID,
		"payment", r.Payment, "refund", r.ID, "amount", r.Amount, "paid", r.Paid, "currency", r.Currency, "credits", taken)
	return nil
}

// TakeBackRefunded implements PurchaseStore.
func (s *PgBillingStore) TakeBackRefunded(ctx context.Context, r PaymentRefund) (int64, error) {
	plan, err := s.planCredits(ctx, r.WorkspaceID)
	if err != nil {
		return 0, fmt.Errorf("the credits of the plan: %w", err)
	}
	var taken int64
	err = inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		if err := lockCredits(ctx, tx, r.WorkspaceID); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx,
			`SELECT credits FROM billing_refunds WHERE workspace_id = $1 AND id = $2`, r.WorkspaceID, r.ID).Scan(&taken)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		use, err := refundedCredits(ctx, tx, r, plan.rowID())
		if err != nil {
			return err
		}
		if err := takeBack(ctx, tx, r.WorkspaceID, use, opRefund, r.ID); err != nil {
			return err
		}
		taken = use.Unused
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO billing_refunds (workspace_id, id, payment, amount, currency, credits) VALUES ($1, $2, $3, $4, $5, $6)`,
			r.WorkspaceID, r.ID, r.Payment, r.Amount, r.Currency, taken); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO billing_events (workspace_id, event_type, detail) VALUES ($1, 'payment_refunded', $2)`,
			r.WorkspaceID, fmt.Sprintf("The customer got %d of %d %s back for %s (%s), -%d credits", r.Amount, r.Paid, r.Currency, r.Payment, r.ID, taken))
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("take back the credits of a refund: %w", err)
	}
	return taken, nil
}

// refundedCredits returns the credits for the part of a payment that went back. Unused is
// how many of them can be taken back: the ones that were used, or that running work has
// reserved, stay.
//
// Money that went back before counts too, by a withdrawal as well. Stripe can report the
// same money as a refund and as a dispute, and the credits of other payments stay then.
func refundedCredits(ctx context.Context, tx *sql.Tx, r PaymentRefund, planID string) (CreditUse, error) {
	var use CreditUse
	var before int64
	err := tx.QueryRowContext(ctx,
		`SELECT allocation_id, SUM(amount),
		        (SELECT COALESCE(SUM(b.amount), 0) FROM billing_refunds b WHERE b.workspace_id = $1 AND b.payment = $2) +
		        (SELECT COALESCE(SUM(p.refunded), 0) FROM billing_purchases p WHERE p.workspace_id = $1 AND p.id = $2)
		   FROM credit_ledger
		  WHERE workspace_id = $1 AND reference_id = $2 AND reference_id <> '' AND operation IN (`+opsOfPayments+`)
		  GROUP BY allocation_id`, r.WorkspaceID, r.Payment).Scan(&use.Allocation, &use.Granted, &before)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.Paid <= 0 {
		return CreditUse{}, nil
	}
	if err != nil {
		return CreditUse{}, err
	}
	var source string
	var left int64
	if err := tx.QueryRowContext(ctx,
		`SELECT source, credits_total - credits_used FROM credit_allocations WHERE id = $1 FOR UPDATE`,
		use.Allocation).Scan(&source, &left); err != nil {
		return CreditUse{}, err
	}
	if use.Allocation == planID || source == SourcePurchased {
		of := Purchase{WorkspaceID: r.WorkspaceID, Kind: PurchasePlan}
		if source == SourcePurchased {
			of.Kind = PurchaseCredits
		}
		reserved, err := reservedFrom(ctx, tx, of, planID)
		if err != nil {
			return CreditUse{}, err
		}
		left -= reserved
	}
	use.Granted = use.Granted * max(min(r.Amount, r.Paid-before), 0) / r.Paid
	use.Unused = max(min(use.Granted, left), 0)
	return use, nil
}

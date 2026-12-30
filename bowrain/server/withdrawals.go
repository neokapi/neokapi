package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/observe"
)

// A customer can withdraw from a purchase for 14 days. They get the money back, without
// the part for the credits that they used.
// The withdrawal counts from the moment it is stored. When Stripe does not answer then,
// the server completes it later (finishWithdrawals).

// withdrawalInterval is the time until a withdrawal that is not complete is tried again.
const withdrawalInterval = 10 * time.Minute

// errWithdrawalWaits is a withdrawal whose last part follows after a renewal.
var errWithdrawalWaits = errors.New("a renewal with the withdrawn seats is not complete yet")

var errNoPurchase = refusal.New("you can no longer withdraw from this purchase here. Load the page again")

// openPurchase is a purchase from which the customer can withdraw.
type openPurchase struct {
	ID       string               `json:"id"`
	Kind     billing.PurchaseKind `json:"kind"`
	BoughtAt time.Time            `json:"bought_at"`
	// WithdrawUntil is the last day, as a date.
	WithdrawUntil string `json:"withdraw_until"`
	Seats         int    `json:"seats,omitempty"`
	Credits       int64  `json:"credits,omitempty"`
	// Paid is what the customer paid, and Amount what they get back of it, in the smallest
	// unit of Currency. The difference is the price of the UsedCredits.
	Paid        int64  `json:"paid"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency"`
	UsedCredits int64  `json:"used_credits,omitempty"`
}

// HandleListPurchases returns the purchases from which the workspace can withdraw, from
// the newest, with what it gets back for each.
// GET /api/v1/:ws/billing/purchases
func (s *Server) HandleListPurchases(c *echo.Context) error {
	account, _, err := s.billingReady(c)
	if err != nil {
		return err
	}
	out := []openPurchase{}
	store, ok := s.BillingStore.(billing.PurchaseStore)
	if !ok {
		return c.JSON(http.StatusOK, map[string]any{"purchases": out})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	purchases, err := store.OpenPurchases(ctx, wsID, time.Now())
	if err != nil {
		return serverErr(c, err)
	}
	for _, p := range purchases {
		w, err := account.client.WithdrawalOf(ctx, store, p)
		if errors.Is(err, billing.ErrNoStripeSubscription) || err == nil && w.Nothing {
			continue
		}
		if err != nil {
			return serverErr(c, err)
		}
		open := openPurchase{
			ID: p.ID, Kind: p.Kind, BoughtAt: p.BoughtAt, WithdrawUntil: p.WithdrawUntil().Format(time.DateOnly),
			Seats: w.Seats, Paid: w.Paid, Amount: w.Amount, Currency: w.Currency, UsedCredits: w.UsedCredits,
		}
		if p.Kind == billing.PurchaseCredits {
			open.Credits = billing.CreditPackCredits
		}
		out = append(out, open)
	}
	return c.JSON(http.StatusOK, map[string]any{"purchases": out})
}

// HandleWithdraw withdraws from a purchase. The status in the response is "done", or
// "received" when the server completes the withdrawal later.
// POST /api/v1/:ws/billing/withdraw
func (s *Server) HandleWithdraw(c *echo.Context) error {
	account, _, err := s.billingReady(c)
	if err != nil {
		return err
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := c.Bind(&req); err != nil || req.ID == "" {
		return apiErr(c, http.StatusBadRequest, "id is required")
	}
	store, ok := s.BillingStore.(billing.PurchaseStore)
	if !ok {
		return refusedOr(c, http.StatusConflict, errNoPurchase)
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	var p billing.Purchase
	status := "done"
	err = func() error {
		_, unlock, err := s.lockAccount(ctx, wsID, account)
		if err != nil {
			return err
		}
		defer unlock()
		p, err = store.Withdraw(ctx, wsID, req.ID, userID, time.Now())
		if errors.Is(err, sql.ErrNoRows) {
			return errNoPurchase
		}
		if err != nil {
			return err
		}
		// The customer has withdrawn. A canceled request changes nothing about it.
		if err := finishWithdrawal(context.WithoutCancel(ctx), store, account, p); err != nil {
			logUnfinished(ctx, p, err)
			status = "received"
		}
		return nil
	}()
	if err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	s.afterWithdrawal(ctx, account, p)
	return c.JSON(http.StatusOK, map[string]string{"status": status})
}

// finishWithdrawal ends what was bought, removes its credits and pays the customer back.
// It can run again after an error. The caller has the billing lock of the workspace.
func finishWithdrawal(ctx context.Context, store billing.PurchaseStore, account *stripeAccount, p billing.Purchase) error {
	w, err := account.client.Withdraw(ctx, store, p)
	if err != nil {
		return err
	}
	if w.Waits {
		return errWithdrawalWaits
	}
	return store.SettleWithdrawal(ctx, p, w.Amount, w.Currency)
}

// logUnfinished logs why a withdrawal is not complete. The wait for a renewal is no error.
func logUnfinished(ctx context.Context, p billing.Purchase, err error) {
	level := slog.LevelError
	if errors.Is(err, errWithdrawalWaits) {
		level = slog.LevelInfo
	}
	slog.Log(ctx, level, "a withdrawal is not complete yet", "workspace", p.WorkspaceID, "purchase", p.ID, "error", err)
}

// afterWithdrawal updates the plan of the workspace, and confirms the withdrawal.
func (s *Server) afterWithdrawal(ctx context.Context, account *stripeAccount, p billing.Purchase) {
	ctx = context.WithoutCancel(ctx)
	if p.SubscriptionID != "" {
		account.sync(ctx, p.WorkspaceID, p.SubscriptionID)
	}
	if s.BillingHooks != nil {
		s.BillingHooks.Notifier.NotifyPurchases(ctx, p.WorkspaceID)
	}
}

// startWithdrawals completes the withdrawals that a request could not complete.
func (s *Server) startWithdrawals() {
	store, ok := s.BillingStore.(billing.PurchaseStore)
	if !ok || s.StripeClient == nil && s.sandboxAccount == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(withdrawalInterval)
		defer ticker.Stop()
		for {
			_ = observe.Contain(ctx, "withdrawals", func() error {
				s.finishWithdrawals(ctx, store)
				return nil
			})
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	s.stopWithdrawals = func() {
		cancel()
		<-done
	}
}

func (s *Server) finishWithdrawals(ctx context.Context, store billing.PurchaseStore) {
	open, err := store.UnsettledWithdrawals(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "cannot read the withdrawals that are not complete", "error", err)
		}
		return
	}
	for _, p := range open {
		account := s.accountFor(&billing.Subscription{Sandbox: p.Sandbox})
		if account == nil {
			continue
		}
		err := func() error {
			unlock, err := s.BillingStore.LockBilling(ctx, p.WorkspaceID)
			if err != nil {
				return err
			}
			defer unlock()
			return finishWithdrawal(ctx, store, account, p)
		}()
		if err != nil {
			logUnfinished(ctx, p, err)
			continue
		}
		s.afterWithdrawal(ctx, account, p)
	}
}

package server

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// StripeSandboxConfig is the second account of Stripe: a sandbox, for the workspaces
// that an administrator put into it (HandleAdminSetStripeSandbox). It is optional.
type StripeSandboxConfig struct {
	SecretKey      string
	WebhookSecret  string
	TeamPriceID    string
	CreditPriceID  string
	PublishableKey string
	Options        []billing.StripeOption
}

// stripeAccount is an account of Stripe that workspaces of this server pay in.
type stripeAccount struct {
	client         *billing.StripeClient
	webhooks       *billing.WebhookHandler
	teamPriceID    string
	creditPriceID  string
	publishableKey string
	sandbox        bool
}

// errAccountChanged rejects a purchase that began before an administrator changed the
// account of the workspace.
var errAccountChanged = refusal.New("the payment settings of the workspace have just changed. Load the page again")

// sellingAccount is the account that sells, or nil on a server without a Stripe key.
func (s *Server) sellingAccount() *stripeAccount {
	if s.StripeClient == nil {
		return nil
	}
	return &stripeAccount{
		client:         s.StripeClient,
		webhooks:       s.WebhookHandler,
		teamPriceID:    s.Config.StripeTeamPriceID,
		creditPriceID:  s.Config.StripeCreditPriceID,
		publishableKey: s.Config.StripePublishableKey,
	}
}

// accountFor is the account that the workspace with this billing record pays in, or nil
// when the server has no key for it. sub is nil for a workspace without a record.
func (s *Server) accountFor(sub *billing.Subscription) *stripeAccount {
	if inSandbox(sub) {
		return s.sandboxAccount
	}
	return s.sellingAccount()
}

func inSandbox(sub *billing.Subscription) bool { return sub != nil && sub.Sandbox }

// paymentOpenFor reports whether the workspace with this billing record can subscribe,
// and whether its trial ends. In the sandbox it always can.
func (s *Server) paymentOpenFor(sub *billing.Subscription) bool {
	return inSandbox(sub) || s.paymentOpen()
}

// billingRecord returns the billing record of a workspace, or nil when it has none.
func (s *Server) billingRecord(ctx context.Context, wsID string) (*billing.Subscription, error) {
	if s.BillingStore == nil {
		return nil, nil
	}
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if noSuch(err) {
		return nil, nil
	}
	return sub, err
}

// accountOf returns the billing record of the request's workspace and the account that
// it pays in. It writes the response for a server that has no key for the account, and
// the caller returns the error.
func (s *Server) accountOf(c *echo.Context) (*stripeAccount, *billing.Subscription, error) {
	wsID, _ := c.Get("workspace_id").(string)
	sub, err := s.billingRecord(c.Request().Context(), wsID)
	if err != nil {
		return nil, nil, answered(serverErr(c, err))
	}
	account := s.accountFor(sub)
	if account == nil {
		return nil, nil, answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "stripe not configured"}))
	}
	return account, sub, nil
}

// lockAccount locks the billing of a workspace for a purchase in the account, and
// returns its record as it is under the lock. The caller calls unlock when err is nil.
func (s *Server) lockAccount(ctx context.Context, wsID string, account *stripeAccount) (sub *billing.Subscription, unlock func(), err error) {
	unlock, err = s.BillingStore.LockBilling(ctx, wsID)
	if err != nil {
		return nil, nil, err
	}
	sub, err = s.billingRecord(ctx, wsID)
	if err == nil && inSandbox(sub) != account.sandbox {
		err = errAccountChanged
	}
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return sub, unlock, nil
}

// priceFor resolves a plan to the id of its price in the account. Only the self-serve
// plans have one: Enterprise is sold by hand. A price that is not set yields "", which
// the caller turns into "not purchasable", never into a call to Stripe.
func (a *stripeAccount) priceFor(plan billing.Plan) string {
	if a != nil && plan == billing.PlanTeam {
		return a.teamPriceID
	}
	return ""
}

// newWebhookHandler creates the handler for the events of an account. The Billing page
// applies its changes through it too, so it is there without a webhook secret, and then
// rejects every event.
func (s *Server) newWebhookHandler(client *billing.StripeClient, secret string) *billing.WebhookHandler {
	h := billing.NewWebhookHandler(s.BillingStore, secret)
	h.SetSubscriptionReader(client)
	h.SetCardSetter(client)
	// Wire plan syncer so webhooks update workspace.plan.
	if s.AuthStore != nil {
		h.SetPlanSyncer(s.planSyncer())
		// The end of a deleted workspace's subscription is an event too.
		h.SetDeletedWorkspaces(s.AuthStore.WorkspaceDeleted)
	}
	// A credit pack releases the work held for want of credits.
	h.SetCreditsAdded(s.releaseWorkspaceBudgetHolds)
	h.SetSeatsApplied(s.CheckEditorSeats)
	return h
}

// openSandboxAccount connects the server to the sandbox of cfg, or returns nil without a
// key for one. Its handler has no event tracker, because a test purchase is no sale.
func (s *Server) openSandboxAccount(cfg StripeSandboxConfig) *stripeAccount {
	if cfg.SecretKey == "" || s.BillingStore == nil {
		return nil
	}
	client := billing.NewStripeClient(cfg.SecretKey, cfg.Options...)
	webhooks := s.newWebhookHandler(client, cfg.WebhookSecret)
	webhooks.SetSandbox()
	return &stripeAccount{
		client:         client,
		webhooks:       webhooks,
		teamPriceID:    cfg.TeamPriceID,
		creditPriceID:  cfg.CreditPriceID,
		publishableKey: cfg.PublishableKey,
		sandbox:        true,
	}
}

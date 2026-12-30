package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// WorkspacePlanSyncer updates the cached plan and Stripe customer ID
// on the workspace record. Implemented by AuthStore.
type WorkspacePlanSyncer interface {
	SyncWorkspacePlan(ctx context.Context, workspaceID, plan, stripeCustomerID string) error
}

// EventTracker captures product analytics events (e.g. PostHog).
type EventTracker interface {
	CaptureEvent(distinctID, event string, properties map[string]any)
}

// SubscriptionReader reads subscriptions from Stripe. StripeClient implements it.
type SubscriptionReader interface {
	// Subscription returns the subscription as Stripe has it now, or
	// ErrNoStripeSubscription.
	Subscription(ctx context.Context, id string) (StripeSubscription, error)
	// UnfinishedSubscriptions returns the customer's subscriptions that have not
	// ended, the newest first, or ErrNoStripeCustomer.
	UnfinishedSubscriptions(ctx context.Context, customerID string) ([]StripeSubscription, error)
	// PaidCredits returns the credits that an invoice of a subscription gives.
	PaidCredits(ctx context.Context, invoiceID string) (PaidCredits, error)
	// NeedsConfirmation reports whether the payment of an open invoice waits until the
	// buyer confirms it at the bank.
	NeedsConfirmation(ctx context.Context, invoiceID string) (bool, error)
	// PaymentOf returns what a payment was for.
	PaymentOf(ctx context.Context, paymentIntent string) (StripePayment, error)
	// TrialCard returns the card that started the trial of a subscription, as a hash, or
	// nothing for another payment method.
	TrialCard(ctx context.Context, subscriptionID string) (string, error)
}

// CardSetter uses the card of a completed payment form. StripeClient implements
// it.
type CardSetter interface {
	UseCard(ctx context.Context, sessionID, subscriptionID string) (PaymentOutcome, error)
}

// WebhookHandler applies what happens in Stripe to a workspace: the webhook
// events (HandleWebhook), and what a request of the owner has just changed (Sync
// and FinishPayment).
//
// A workspace has one current subscription, whose id is in its billing record.
// Only an event for that subscription changes the workspace. An event for another
// one changes nothing, with one exception: a subscription that has started
// becomes the current one when the workspace has none or when the current one has
// ended.
//
// A handler is for one account of Stripe. A workspace of the other account
// (Subscription.Sandbox) is not changed by its events.
//
// Stripe delivers events late, twice and in any order. So with a
// SubscriptionReader an event only gives the id of the subscription to look at,
// and the state comes from Stripe.
type WebhookHandler struct {
	store         BillingStore
	subs          SubscriptionReader
	cards         CardSetter
	planSyncer    WorkspacePlanSyncer
	notifier      *BillingNotifier
	tracker       EventTracker
	creditsAdded  func(ctx context.Context, workspaceID string)
	purchases     PurchaseStore
	seatsApplied  func(ctx context.Context, workspaceID string)
	deleted       func(ctx context.Context, workspaceID string) (bool, error)
	webhookSecret string
	sandbox       bool
}

// NewWebhookHandler creates a WebhookHandler. Without a webhook secret it
// rejects every event.
func NewWebhookHandler(store BillingStore, webhookSecret string) *WebhookHandler {
	purchases, _ := store.(PurchaseStore)
	return &WebhookHandler{
		store:         store,
		purchases:     purchases,
		webhookSecret: webhookSecret,
	}
}

// SetSubscriptionReader configures where the state of a subscription is read.
// Without one, the state is what the event contains.
func (h *WebhookHandler) SetSubscriptionReader(subs SubscriptionReader) {
	h.subs = subs
}

// SetCardSetter configures what uses the card of a completed payment form.
func (h *WebhookHandler) SetCardSetter(cards CardSetter) {
	h.cards = cards
}

// SetPlanSyncer configures the workspace plan syncer. When set, webhook
// handlers will update the workspace plan cache after subscription changes.
func (h *WebhookHandler) SetPlanSyncer(syncer WorkspacePlanSyncer) {
	h.planSyncer = syncer
}

// SetNotifier configures the billing email notifier.
func (h *WebhookHandler) SetNotifier(notifier *BillingNotifier) {
	h.notifier = notifier
}

// SetCreditsAdded configures what runs after credits are added to a
// workspace, such as releasing work held for want of credits.
func (h *WebhookHandler) SetCreditsAdded(fn func(ctx context.Context, workspaceID string)) {
	h.creditsAdded = fn
}

// SetSeatsApplied configures what runs after a subscription from Stripe is stored with
// its seats, such as a count of the editors. The caller has the billing lock.
func (h *WebhookHandler) SetSeatsApplied(fn func(ctx context.Context, workspaceID string)) {
	h.seatsApplied = fn
}

// SetDeletedWorkspaces configures what reports a workspace that was deleted. An
// event about one changes nothing: its subscription ends with it, and the events
// of that arrive later.
func (h *WebhookHandler) SetDeletedWorkspaces(deleted func(ctx context.Context, workspaceID string) (bool, error)) {
	h.deleted = deleted
}

// SetSandbox makes the handler one for the events of the Stripe sandbox.
func (h *WebhookHandler) SetSandbox() {
	h.sandbox = true
}

// ignores reports whether an event changes nothing: its workspace was deleted, or pays
// in the other account of Stripe.
func (h *WebhookHandler) ignores(ctx context.Context, workspaceID string) (bool, error) {
	if h.deleted != nil {
		deleted, err := h.deleted(ctx, workspaceID)
		if err != nil {
			return false, fmt.Errorf("look for a deleted workspace: %w", err)
		}
		if deleted {
			slog.InfoContext(ctx, "an event from Stripe is about a deleted workspace", "workspace", workspaceID)
			return true, nil
		}
	}
	sub, err := h.recordIn(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	return !h.isFor(ctx, workspaceID, sub), nil
}

// isFor reports whether a workspace with this billing record pays in the account of
// the handler. sub is nil for a workspace without a record, which pays in the account
// that sells.
func (h *WebhookHandler) isFor(ctx context.Context, workspaceID string, sub *Subscription) bool {
	if (sub != nil && sub.Sandbox) == h.sandbox {
		return true
	}
	slog.WarnContext(ctx, "an event from Stripe is about a workspace that pays in another account",
		"workspace", workspaceID, "sandbox_event", h.sandbox)
	return false
}

// SetEventTracker configures the event tracker for conversion tracking.
func (h *WebhookHandler) SetEventTracker(tracker EventTracker) {
	h.tracker = tracker
}

// track fires a fire-and-forget analytics event when a tracker is configured.
func (h *WebhookHandler) track(distinctID, event string, props map[string]any) {
	if h.tracker == nil {
		return
	}
	h.tracker.CaptureEvent(distinctID, event, props)
}

// syncPlan updates the cached workspace plan. Errors are logged, not returned,
// because failing to sync the cache should not reject the webhook.
func (h *WebhookHandler) syncPlan(ctx context.Context, workspaceID string, plan Plan, customerID string) {
	if h.planSyncer == nil {
		return
	}
	if err := h.planSyncer.SyncWorkspacePlan(ctx, workspaceID, string(plan), customerID); err != nil {
		slog.Info("failed to sync workspace plan for", "id", workspaceID, "error", err)
	}
}

// Verifies reports whether the handler has the secret that proves an event is
// from Stripe.
func (h *WebhookHandler) Verifies() bool {
	return h.webhookSecret != ""
}

// Sync applies the subscription as Stripe has it now to the workspace. A request
// that changed the subscription calls it, so the workspace has the change before
// the webhook event arrives.
func (h *WebhookHandler) Sync(ctx context.Context, workspaceID, subscriptionID string) error {
	change, err := h.applySubscription(ctx, workspaceID, StripeSubscription{ID: subscriptionID, WorkspaceID: workspaceID}, fromUpdate)
	if err != nil || change.after == nil {
		return err
	}
	if change.after.Status == "canceled" {
		return h.recordEnd(ctx, change)
	}
	return h.addLatestCredits(ctx, workspaceID, change)
}

// addLatestCredits adds the credits of the latest invoice of a subscription that was
// just applied, when it is paid. The invoice.paid event adds them too. Whichever comes
// first does it, so credits do not depend on one event.
//
// The credits of an invoice that came before its subscription can be used from now on,
// so the work that waits for credits starts in that case too.
func (h *WebhookHandler) addLatestCredits(ctx context.Context, workspaceID string, change recordChange) error {
	var paid PaidCredits
	if h.subs != nil && change.latestInvoice != "" {
		var err error
		if paid, err = h.subs.PaidCredits(ctx, change.latestInvoice); err != nil {
			return err
		}
	}
	granted, err := h.addPaidCredits(ctx, workspaceID, paid)
	if err != nil {
		return err
	}
	before, after := change.before, change.after
	starts := after.paysByInvoice() && !(before.paysByInvoice() && before.StripeSubscriptionID == after.StripeSubscriptionID)
	if (granted || starts) && h.creditsAdded != nil {
		h.creditsAdded(ctx, workspaceID)
	}
	h.notifier.NotifyPurchases(ctx, workspaceID)
	return nil
}

// FinishPayment applies a completed payment form to its workspace: the plan, the
// credits or the card. The webhook event of the form does the same. Either may
// come first, and a second time changes nothing.
func (h *WebhookHandler) FinishPayment(ctx context.Context, form FormState) (PaymentOutcome, error) {
	outcome := PaymentOutcome{Status: PaymentDone}
	if !form.Paid {
		outcome.Status = PaymentProcessing
	}
	switch form.Kind {
	case PayCard:
		return h.useCard(ctx, form.WorkspaceID, form.ID)
	case PayCredits:
		if form.Paid {
			return outcome, h.addCreditPack(ctx, form.WorkspaceID, form.ID)
		}
	case PayPlan:
		if form.SubscriptionID != "" {
			return outcome, h.Sync(ctx, form.WorkspaceID, form.SubscriptionID)
		}
	}
	return outcome, nil
}

// useCard makes the card of a completed form the workspace's, and then applies its
// subscription: the new card may have paid an open invoice.
func (h *WebhookHandler) useCard(ctx context.Context, workspaceID, formID string) (PaymentOutcome, error) {
	if h.cards == nil {
		return PaymentOutcome{}, errors.New("no access to the cards in Stripe")
	}
	outcome, subscriptionID, err := h.useCardLocked(ctx, workspaceID, formID)
	if subscriptionID == "" {
		return outcome, err
	}
	return outcome, errors.Join(err, h.Sync(ctx, workspaceID, subscriptionID))
}

func (h *WebhookHandler) useCardLocked(ctx context.Context, workspaceID, formID string) (PaymentOutcome, string, error) {
	unlock, err := h.store.LockBilling(ctx, workspaceID)
	if err != nil {
		return PaymentOutcome{}, "", err
	}
	defer unlock()
	stored, err := h.recordIn(ctx, workspaceID)
	if err != nil {
		return PaymentOutcome{}, "", err
	}
	if stored == nil || stored.StripeSubscriptionID == "" || !h.isFor(ctx, workspaceID, stored) {
		// The plan has ended, and no payment follows.
		return PaymentOutcome{Status: PaymentDone}, "", nil
	}
	outcome, err := h.cards.UseCard(ctx, formID, stored.StripeSubscriptionID)
	return outcome, stored.StripeSubscriptionID, err
}

// addCreditPack adds the credits of a paid Checkout session, once for a session.
func (h *WebhookHandler) addCreditPack(ctx context.Context, workspaceID, sessionID string) error {
	added, err := h.addCreditPackLocked(ctx, workspaceID, sessionID)
	if added && h.creditsAdded != nil {
		h.creditsAdded(ctx, workspaceID)
	}
	h.notifier.NotifyPurchases(ctx, workspaceID)
	return err
}

// addCreditPackLocked reports whether the workspace has the credits of the session. It
// has none from an account that it no longer pays in.
func (h *WebhookHandler) addCreditPackLocked(ctx context.Context, workspaceID, sessionID string) (bool, error) {
	unlock, err := h.store.LockBilling(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	defer unlock()
	stored, err := h.recordIn(ctx, workspaceID)
	if err != nil || !h.isFor(ctx, workspaceID, stored) {
		return false, err
	}
	if _, err := h.store.GrantPurchasedCredits(ctx, workspaceID, CreditPackCredits, sessionID); err != nil {
		return false, fmt.Errorf("grant credits: %w", err)
	}
	return true, h.applyRefunds(ctx, workspaceID, sessionID)
}

// takeTrialOffer gives a workspace the credits of the trial that its owner has just
// started. A trial without a card gets none, and neither does one whose card gave them to
// another workspace before.
func (h *WebhookHandler) takeTrialOffer(ctx context.Context, workspaceID string, sub *Subscription) error {
	var card string
	if h.subs != nil {
		var err error
		if card, err = h.subs.TrialCard(ctx, sub.StripeSubscriptionID); err != nil {
			return fmt.Errorf("read the card of the trial: %w", err)
		}
	}
	credited, err := h.store.TakeTrialOffer(ctx, workspaceID, card, FreeTrialGrantCredits)
	if err != nil || credited {
		return err
	}
	detail := "The trial has no credits, because its card started another trial before"
	if card == "" {
		detail = "The trial has no credits, because it was not started with a card"
	}
	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: workspaceID, EventType: "trial_without_credits", Detail: detail,
	})
}

// startsTrial records the purchase of a subscription that is in its trial. The purchases
// with a payment are recorded with their credits (GrantPaidCredits).
func (h *WebhookHandler) startsTrial(ctx context.Context, sub *Subscription) error {
	if h.purchases == nil || sub.TrialEndsAt == nil || sub.StripeSubscriptionID == "" {
		return nil
	}
	return h.purchases.RecordPurchase(ctx, Purchase{
		WorkspaceID: sub.WorkspaceID, ID: sub.StripeSubscriptionID, Kind: PurchaseTrial,
		SubscriptionID: sub.StripeSubscriptionID, BoughtAt: sub.CurrentPeriodStart,
	})
}

// recordIn returns the billing record of a workspace, or nil when it has none.
func (h *WebhookHandler) recordIn(ctx context.Context, workspaceID string) (*Subscription, error) {
	sub, err := h.store.GetSubscription(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the workspace's subscription: %w", err)
	}
	return sub, nil
}

// addPaidCredits adds the credits of an invoice, once for an invoice, and reports
// whether it added any. One that is not paid gives none.
//
// The credits are for the subscription of the invoice, and the workspace can use them
// while that is its current one. So the order of the events does not matter: an invoice
// can come before its subscription is known here, or after it has ended.
func (h *WebhookHandler) addPaidCredits(ctx context.Context, workspaceID string, paid PaidCredits) (bool, error) {
	if paid.WorkspaceID != workspaceID || (paid.Period <= 0 && paid.Seats <= 0) {
		return false, nil
	}
	granted, err := h.store.GrantPaidCredits(ctx, paid)
	if err != nil {
		return false, fmt.Errorf("add the credits of a payment: %w", err)
	}
	if err := h.applyRefunds(ctx, workspaceID, paid.InvoiceID); err != nil {
		return false, err
	}
	if granted && paid.AfterTrial {
		h.track(workspaceID, analytics.EventTrialConverted, map[string]any{
			"workspace_id": workspaceID,
			"plan":         string(paid.Plan),
		})
	}
	return granted, nil
}

// HandleWebhook verifies the Stripe signature and processes the event.
//
// Stripe delivers webhooks at-least-once and retries on any non-2xx response,
// so the handler must be idempotent: a duplicate delivery of the same event.ID
// must not re-apply side effects (e.g. double-granting credits). Before
// dispatching, the event ID is recorded in a processed-events table; a
// duplicate ID short-circuits and returns nil (HTTP 200) so Stripe stops
// retrying. If dispatch fails, the marker is rolled back so a subsequent retry
// reprocesses the event.
//
// A nil return maps to HTTP 200 at the server. We return nil for handled
// events, duplicate deliveries, and intentionally-ignored event types; we
// return a non-nil error only for genuine processing failures that should be
// retried.
func (h *WebhookHandler) HandleWebhook(payload []byte, signature string) error {
	// Anybody can sign an event with an empty secret.
	if !h.Verifies() {
		return refusal.New("the server has no webhook secret")
	}
	// Accept an event of another API version. By default ConstructEvent rejects
	// one whose api_version differs from the version of stripe-go, so an endpoint
	// with another version would get a 400 for every event, and no change of a
	// plan or of credits would apply. An event's ids and metadata are the same in
	// each version, and the state of a subscription is read from the API in the
	// version of stripe-go. The billing go-live runbook also sets the version of
	// the endpoint when it is registered.
	event, err := stripe.ConstructEvent(payload, signature, h.webhookSecret, stripe.WithIgnoreAPIVersionMismatch())
	if err != nil {
		return fmt.Errorf("verify webhook signature: %w: %w", refusal.New("the webhook's signature does not verify"), err)
	}

	ctx := context.Background()

	// Idempotency: claim the event ID before applying any side effects. If it was
	// already processed, this is a duplicate delivery, and the response is 200.
	marker := h.markerOf(event.ID)
	if event.ID != "" {
		alreadyProcessed, err := h.store.MarkStripeEventProcessed(ctx, marker, string(event.Type))
		if err != nil {
			return fmt.Errorf("record stripe event: %w", err)
		}
		if alreadyProcessed {
			slog.Info("skipping duplicate stripe event", "id", event.ID, "type", event.Type)
			return nil
		}
	}

	if err := h.dispatch(ctx, event); err != nil {
		// Processing failed: release the idempotency claim so Stripe's retry is
		// reprocessed instead of being silently skipped as a duplicate.
		if event.ID != "" {
			if uerr := h.store.UnmarkStripeEvent(ctx, marker); uerr != nil {
				slog.Info("failed to roll back stripe event marker", "id", event.ID, "error", uerr)
			}
		}
		return err
	}
	return nil
}

// markerOf returns what marks an event as processed. Each handler has its own marks: when
// both webhook addresses are in one account of Stripe, each gets every event, and the one
// that ignores it must not hide it from the other.
func (h *WebhookHandler) markerOf(eventID string) string {
	if h.sandbox {
		return "sandbox:" + eventID
	}
	return eventID
}

// dispatch routes a verified event to its type-specific handler. Returning nil
// for unhandled types yields HTTP 200 so Stripe does not retry them forever.
func (h *WebhookHandler) dispatch(ctx context.Context, event stripe.Event) error {
	switch event.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		// The second arrives for a payment method that takes time, such as a bank
		// debit: the session completes first, and the money comes later.
		return h.handleCheckoutCompleted(ctx, event)
	case "customer.subscription.created", "customer.subscription.updated":
		// Stripe sends `updated` only when something changes after `created`, so a
		// new subscription can have no `updated` at all. Both have the same shape.
		return h.handleSubscriptionUpdated(ctx, event)
	case "customer.subscription.deleted":
		return h.handleSubscriptionDeleted(ctx, event)
	case "invoice.paid":
		return h.handleInvoicePaid(ctx, event)
	case "invoice.payment_failed":
		return h.handlePaymentFailed(ctx, event)
	case "invoice.payment_action_required":
		// Stripe sends it together with invoice.payment_failed, in any order.
		return h.handlePaymentActionRequired(ctx, event)
	case "refund.created", "refund.updated":
		return h.handleRefund(ctx, event)
	case "charge.dispute.closed":
		return h.handleDisputeClosed(ctx, event)
	default:
		slog.Info("unhandled stripe event type:", "value", event.Type)
	}
	return nil
}

func (h *WebhookHandler) handleCheckoutCompleted(ctx context.Context, event stripe.Event) error {
	var sess stripe.CheckoutSession
	if err := json.Unmarshal(event.Data.Raw, &sess); err != nil {
		return fmt.Errorf("unmarshal checkout session: %w", err)
	}

	workspaceID := sess.Metadata["workspace_id"]
	if workspaceID == "" {
		slog.Info("checkout.session.completed: no workspace_id in metadata")
		return nil
	}
	if ignored, err := h.ignores(ctx, workspaceID); err != nil || ignored {
		return err
	}

	// Handle one-time credit pack purchase. Purchased packs are non-expiring
	// (SourcePurchased), and spend draws from them only after the credits of the plan
	// and the trial grant (Epic 004).
	//
	// Granted idempotently on the checkout session id: Stripe delivers webhooks
	// at-least-once and this handler's marker is rolled back on any error, so a
	// naive grant would double-credit a $5 pack on retry. A duplicate delivery
	// returns granted=false and is a no-op success.
	if sess.Metadata["type"] == "credit_pack" {
		if sess.PaymentStatus == stripe.CheckoutSessionPaymentStatusUnpaid {
			// The money comes later, and checkout.session.async_payment_succeeded
			// with it.
			return nil
		}
		if err := h.addCreditPack(ctx, workspaceID, sess.ID); err != nil {
			return err
		}
		h.track(workspaceID, analytics.EventCheckoutCompleted, map[string]any{
			"workspace_id": workspaceID,
			"type":         "credit_pack",
		})
		return nil
	}

	// A new card. The owner's page did the same if it was open.
	if sess.Metadata["type"] == string(PayCard) {
		outcome, err := h.useCard(ctx, workspaceID, sess.ID)
		if declined, ok := errors.AsType[*CardError](err); ok {
			// The card is stored, and the Billing page shows the invoice that is
			// still open. Another delivery of the event would change nothing.
			slog.InfoContext(ctx, "the new card did not pay the open invoice", "workspace", workspaceID, "error", declined)
			return nil
		}
		if outcome.Status == PaymentConfirm {
			slog.InfoContext(ctx, "the bank of the new card asks for a confirmation of the open invoice", "workspace", workspaceID)
		}
		return err
	}

	if event.Type == "checkout.session.async_payment_succeeded" {
		// The customer.subscription.updated event has the new state.
		return nil
	}

	// Stripe can send a session without its customer or subscription object. The
	// customer.subscription.* events that follow have both ids.
	state := StripeSubscription{
		WorkspaceID: workspaceID,
		Status:      stripe.SubscriptionStatusActive,
		// The checkout handler stamped the plan and the seats it asked Stripe for.
		// They apply when the subscription itself cannot be read.
		Plan:  planFromMetadata(sess.Metadata),
		Seats: seatsFromMetadata(sess.Metadata),
	}
	if sess.Customer != nil {
		state.CustomerID = sess.Customer.ID
	}
	if sess.Subscription != nil {
		state.ID = sess.Subscription.ID
	}
	if h.subs != nil && state.ID == "" {
		slog.WarnContext(ctx, "checkout.session.completed without a subscription", "workspace", workspaceID, "session", sess.ID)
		return nil
	}

	change, err := h.applySubscription(ctx, workspaceID, state, fromCheckout)
	if err != nil || change.after == nil {
		return err
	}
	after := change.after

	h.track(workspaceID, analytics.EventCheckoutCompleted, map[string]any{
		"workspace_id": workspaceID,
		"plan":         string(after.Plan),
		"seats":        after.SeatCount,
	})
	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: workspaceID,
		EventType:   "subscription_created",
		Detail:      fmt.Sprintf("Checkout completed, plan=%s, seats=%d, customer=%s", after.Plan, after.SeatCount, after.StripeCustomerID),
	})
}

// eventSource is what an event tells about a subscription when its state cannot
// be read from Stripe.
type eventSource int

const (
	fromCheckout eventSource = iota
	fromUpdate
	fromDelete
	fromPaymentFailure
)

// recordChange is a change of a workspace's billing record.
type recordChange struct {
	before *Subscription
	// after is nil when nothing changed.
	after *Subscription
	// latestInvoice is the invoice of the last payment or change of the
	// subscription, when Stripe was asked for it.
	latestInvoice string
}

// applySubscription applies the state of a subscription to its workspace. See
// WebhookHandler for the rule.
func (h *WebhookHandler) applySubscription(ctx context.Context, workspaceID string, state StripeSubscription, source eventSource) (recordChange, error) {
	unlock, err := h.store.LockBilling(ctx, workspaceID)
	if err != nil {
		return recordChange{}, err
	}
	defer unlock()

	before, err := h.store.GetSubscription(ctx, workspaceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return recordChange{}, fmt.Errorf("read the workspace's subscription: %w", err)
	}
	stored := Subscription{WorkspaceID: workspaceID, Plan: PlanNone, Status: "active"}
	if err == nil && before != nil {
		stored = *before
	}
	if !h.isFor(ctx, workspaceID, before) {
		// An administrator changed the account after the event was checked.
		return recordChange{before: before}, nil
	}

	var next StripeSubscription
	var applies bool
	if h.subs == nil {
		next, applies = state, appliesFromEvent(stored, state, source)
	} else if next, applies, err = h.currentInStripe(ctx, stored, state); err != nil {
		return recordChange{}, err
	}
	if !applies {
		return recordChange{before: before}, h.noteOtherSubscription(ctx, stored, next)
	}

	after := recordOf(workspaceID, next)
	if after.StripeCustomerID == "" {
		after.StripeCustomerID = stored.StripeCustomerID
	}
	startsOffer := stored.Status == StatusTrialOffered && after.Plan != PlanNone
	if startsOffer {
		// It comes before the new record: when one of the two fails, the next delivery
		// of the event finds the offer again.
		if err := h.takeTrialOffer(ctx, workspaceID, after); err != nil {
			return recordChange{}, err
		}
	}
	if err := h.store.UpsertSubscription(ctx, after); err != nil {
		return recordChange{}, fmt.Errorf("upsert subscription: %w", err)
	}
	h.syncPlan(ctx, workspaceID, after.Plan, after.StripeCustomerID)
	if h.seatsApplied != nil {
		h.seatsApplied(ctx, workspaceID)
	}
	if err := h.startsTrial(ctx, after); err != nil {
		return recordChange{}, err
	}
	if startsOffer && after.TrialEndsAt != nil {
		days := int(after.TrialEndsAt.Sub(after.CurrentPeriodStart).Round(24*time.Hour).Hours() / 24)
		h.track(workspaceID, analytics.EventTrialStarted, map[string]any{
			"workspace_id": workspaceID,
			"plan":         string(after.Plan),
			"trial_days":   days,
		})
		_ = h.store.RecordBillingEvent(ctx, trialStarted(workspaceID, after.Plan, days))
	}
	// A purchase during a trial without a card converts the trial (epic 007/018 funnel
	// join). The first event about it ends the trial. A trial with a card converts with
	// its first payment (addPaidCredits).
	if stored.Status == "trialing" && stored.StripeSubscriptionID == "" && after.Plan != PlanNone {
		h.track(workspaceID, analytics.EventTrialConverted, map[string]any{
			"workspace_id": workspaceID,
			"plan":         string(after.Plan),
		})
	}
	return recordChange{before: before, after: after, latestInvoice: next.LatestInvoiceID}, nil
}

// currentInStripe reads the subscription of an event from Stripe and returns the
// state that applies to the workspace, and whether it does.
func (h *WebhookHandler) currentInStripe(ctx context.Context, stored Subscription, event StripeSubscription) (StripeSubscription, bool, error) {
	state, err := h.readSubscription(ctx, event)
	if err != nil {
		return StripeSubscription{}, false, err
	}
	if stored.StripeSubscriptionID != "" && stored.StripeSubscriptionID != state.ID {
		current, err := h.readSubscription(ctx, StripeSubscription{ID: stored.StripeSubscriptionID})
		if err != nil {
			return StripeSubscription{}, false, err
		}
		return state, current.Finished() && state.Open(), nil
	}
	if state.Open() {
		return state, true, nil
	}
	if stored.StripeSubscriptionID == "" || state.Pending() {
		return state, false, nil
	}
	// The current subscription has ended. Another one that has started takes its
	// place, since the workspace pays for it.
	customerID := state.CustomerID
	if customerID == "" {
		customerID = stored.StripeCustomerID
	}
	if customerID == "" {
		return state, true, nil
	}
	rest, err := h.subs.UnfinishedSubscriptions(ctx, customerID)
	if err != nil && !errors.Is(err, ErrNoStripeCustomer) {
		return StripeSubscription{}, false, err
	}
	for _, s := range rest {
		if s.Open() && s.WorkspaceID == stored.WorkspaceID {
			return s, true, nil
		}
	}
	return state, true, nil
}

// readSubscription reads a subscription from Stripe. One that Stripe does not
// have has ended.
func (h *WebhookHandler) readSubscription(ctx context.Context, known StripeSubscription) (StripeSubscription, error) {
	state, err := h.subs.Subscription(ctx, known.ID)
	if errors.Is(err, ErrNoStripeSubscription) {
		known.Status = stripe.SubscriptionStatusCanceled
		return known, nil
	}
	if err != nil {
		return StripeSubscription{}, err
	}
	return state, nil
}

// appliesFromEvent reports whether an event applies to the workspace when only
// the event is known.
func appliesFromEvent(stored Subscription, event StripeSubscription, source eventSource) bool {
	if stored.StripeSubscriptionID != "" && event.ID != "" && stored.StripeSubscriptionID != event.ID {
		return false
	}
	switch source {
	case fromUpdate:
		// After the end of a subscription the record has no id. A late event for
		// the ended subscription looks like one for a new subscription, and only
		// the checkout tells them apart.
		return !event.Pending() && (stored.Status != "canceled" || stored.StripeSubscriptionID != "")
	default:
		return true
	}
}

// recordOf returns the billing record of a workspace whose current subscription
// has this state. The record of an ended subscription has no subscription id.
func recordOf(workspaceID string, s StripeSubscription) *Subscription {
	if s.Finished() {
		return &Subscription{
			WorkspaceID:      workspaceID,
			StripeCustomerID: s.CustomerID,
			Plan:             PlanNone,
			Status:           "canceled",
			SeatCount:        1,
		}
	}
	plan := PlanNone
	if s.GivesPlan() {
		plan = s.Plan
	}
	return &Subscription{
		WorkspaceID:          workspaceID,
		StripeCustomerID:     s.CustomerID,
		StripeSubscriptionID: s.ID,
		Plan:                 plan,
		Status:               string(s.Status),
		SeatCount:            max(s.Seats, 1),
		PlannedSeats:         s.PlannedSeats,
		CurrentPeriodStart:   s.PeriodStart,
		CurrentPeriodEnd:     s.PeriodEnd,
		CancelAt:             s.CancelAt,
		TrialEndsAt:          s.TrialEnd,
	}
}

// noteOtherSubscription records an open subscription beside the current one, for
// which the customer pays a second time. An administrator refunds and cancels it.
func (h *WebhookHandler) noteOtherSubscription(ctx context.Context, stored Subscription, other StripeSubscription) error {
	slog.InfoContext(ctx, "the event is not for the workspace's current subscription",
		"workspace", stored.WorkspaceID, "subscription", other.ID, "status", other.Status, "current", stored.StripeSubscriptionID)
	if !other.Open() || stored.StripeSubscriptionID == "" {
		return nil
	}
	slog.ErrorContext(ctx, "the workspace has two open subscriptions in Stripe",
		"workspace", stored.WorkspaceID, "current", stored.StripeSubscriptionID, "other", other.ID)
	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: stored.WorkspaceID,
		EventType:   "second_subscription",
		Detail:      fmt.Sprintf("Subscription %s (%s) is open beside the current one %s", other.ID, other.Status, stored.StripeSubscriptionID),
	})
}

// planFromMetadata reads the plan the checkout handler stamped on the session.
// An absent or unrecognized value is Team, the only plan that is sold through
// Stripe. The subscription event that follows has the plan from the price's
// metadata.
func planFromMetadata(md map[string]string) Plan {
	plan := Plan(md["plan"])
	if ValidPlans[plan] && plan != PlanNone {
		return plan
	}
	return PlanTeam
}

// seatsFromMetadata reads the seat count the checkout handler stamped (the
// Stripe subscription quantity it requested). Seats are re-derived from the
// subscription item quantity on every subsequent subscription event.
func seatsFromMetadata(md map[string]string) int {
	n, err := strconv.Atoi(md["seats"])
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func (h *WebhookHandler) handleSubscriptionUpdated(ctx context.Context, event stripe.Event) error {
	state, err := subscriptionOf(event)
	if err != nil {
		return err
	}
	if state.WorkspaceID == "" {
		slog.InfoContext(ctx, "a subscription event without workspace_id in the metadata", "type", event.Type, "subscription", state.ID)
		return nil
	}
	if ignored, err := h.ignores(ctx, state.WorkspaceID); err != nil || ignored {
		return err
	}
	change, err := h.applySubscription(ctx, state.WorkspaceID, state, fromUpdate)
	if err != nil || change.after == nil {
		return err
	}
	after := change.after
	if after.Status == "canceled" {
		return h.recordEnd(ctx, change)
	}
	if err := h.addLatestCredits(ctx, state.WorkspaceID, change); err != nil {
		return err
	}
	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: after.WorkspaceID,
		EventType:   "subscription_updated",
		Detail:      fmt.Sprintf("Plan=%s, status=%s, seats=%d", after.Plan, after.Status, after.SeatCount),
	})
}

func (h *WebhookHandler) handleSubscriptionDeleted(ctx context.Context, event stripe.Event) error {
	state, err := subscriptionOf(event)
	if err != nil {
		return err
	}
	if state.WorkspaceID == "" {
		slog.InfoContext(ctx, "a subscription event without workspace_id in the metadata", "type", event.Type, "subscription", state.ID)
		return nil
	}
	if ignored, err := h.ignores(ctx, state.WorkspaceID); err != nil || ignored {
		return err
	}
	state.Status = stripe.SubscriptionStatusCanceled
	change, err := h.applySubscription(ctx, state.WorkspaceID, state, fromDelete)
	if err != nil || change.after == nil {
		return err
	}
	if after := change.after; after.Status != "canceled" {
		return h.store.RecordBillingEvent(ctx, &BillingEvent{
			WorkspaceID: after.WorkspaceID,
			EventType:   "subscription_updated",
			Detail: fmt.Sprintf("Subscription %s ended, and %s takes its place. Plan=%s, status=%s, seats=%d",
				state.ID, after.StripeSubscriptionID, after.Plan, after.Status, after.SeatCount),
		})
	}
	return h.recordEnd(ctx, change)
}

// subscriptionOf reads the subscription in an event.
func subscriptionOf(event stripe.Event) (StripeSubscription, error) {
	var sub stripe.Subscription
	if err := json.Unmarshal(event.Data.Raw, &sub); err != nil {
		return StripeSubscription{}, fmt.Errorf("unmarshal subscription: %w", err)
	}
	return stripeSubscription(&sub), nil
}

// recordEnd records that the workspace's subscription ended. The workspace then has
// no plan and is read-only (WriteGate).
func (h *WebhookHandler) recordEnd(ctx context.Context, change recordChange) error {
	ended := PlanNone
	if change.before != nil {
		ended = change.before.Plan
	}
	workspaceID := change.after.WorkspaceID
	h.track(workspaceID, analytics.EventSubscriptionCancelled, map[string]any{
		"workspace_id": workspaceID,
		"plan":         string(ended),
	})
	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: workspaceID,
		EventType:   "subscription_deleted",
		Detail:      "The subscription ended. The workspace is read-only until its owner subscribes",
	})
}

func (h *WebhookHandler) handleInvoicePaid(ctx context.Context, event stripe.Event) error {
	var inv stripe.Invoice
	if err := json.Unmarshal(event.Data.Raw, &inv); err != nil {
		return fmt.Errorf("unmarshal invoice: %w", err)
	}

	// Skip non-subscription invoices.
	if inv.Parent == nil || inv.Parent.SubscriptionDetails == nil {
		return nil
	}

	workspaceID := inv.Metadata["workspace_id"]
	if workspaceID == "" {
		// Try subscription metadata.
		if inv.Parent.SubscriptionDetails.Metadata != nil {
			workspaceID = inv.Parent.SubscriptionDetails.Metadata["workspace_id"]
		}
	}
	if workspaceID == "" {
		slog.Info("invoice.paid: no workspace_id for invoice", "value", inv.ID)
		return nil
	}
	if ignored, err := h.ignores(ctx, workspaceID); err != nil || ignored {
		return err
	}

	var paid PaidCredits
	var err error
	if h.subs != nil {
		paid, err = h.subs.PaidCredits(ctx, inv.ID)
	} else {
		paid, err = paidCreditsOf(&inv)
	}
	if err != nil {
		return err
	}
	granted, err := h.addPaidCredits(ctx, workspaceID, paid)
	if err != nil {
		return err
	}
	if granted && h.creditsAdded != nil {
		h.creditsAdded(ctx, workspaceID)
	}
	h.notifier.NotifyPurchases(ctx, workspaceID)

	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: workspaceID,
		EventType:   "invoice_paid",
		Detail:      fmt.Sprintf("Amount=%d %s", inv.AmountPaid, inv.Currency),
	})
}

func (h *WebhookHandler) handlePaymentFailed(ctx context.Context, event stripe.Event) error {
	inv, workspaceID, err := h.applyUnpaidInvoice(ctx, event)
	if err != nil || workspaceID == "" {
		return err
	}

	h.track(workspaceID, analytics.EventPaymentFailed, map[string]any{
		"workspace_id": workspaceID,
	})

	return h.store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: workspaceID,
		EventType:   "payment_failed",
		Detail:      fmt.Sprintf("Invoice %s, amount=%d %s", inv.ID, inv.AmountDue, inv.Currency),
	})
}

// handlePaymentActionRequired sends the email about the confirmation. The payment is
// recorded with invoice.payment_failed, which Stripe sends for it as well.
func (h *WebhookHandler) handlePaymentActionRequired(ctx context.Context, event stripe.Event) error {
	_, _, err := h.applyUnpaidInvoice(ctx, event)
	return err
}

// applyUnpaidInvoice applies an event about an unpaid invoice to its workspace, and
// writes to the buyer when the workspace's subscription is past due because of it. The
// id of the workspace is empty when the invoice has none, and when the workspace was
// deleted.
func (h *WebhookHandler) applyUnpaidInvoice(ctx context.Context, event stripe.Event) (inv stripe.Invoice, workspaceID string, err error) {
	if err := json.Unmarshal(event.Data.Raw, &inv); err != nil {
		return inv, "", fmt.Errorf("unmarshal invoice: %w", err)
	}
	workspaceID = inv.Metadata["workspace_id"]
	var state StripeSubscription
	if inv.Parent != nil && inv.Parent.SubscriptionDetails != nil {
		if workspaceID == "" {
			workspaceID = inv.Parent.SubscriptionDetails.Metadata["workspace_id"]
		}
		if inv.Parent.SubscriptionDetails.Subscription != nil {
			state.ID = inv.Parent.SubscriptionDetails.Subscription.ID
		}
	}
	if workspaceID == "" {
		slog.Info("no workspace_id for an unpaid invoice", "event", event.Type, "invoice", inv.ID)
		return inv, "", nil
	}
	if ignored, err := h.ignores(ctx, workspaceID); err != nil || ignored {
		return inv, "", err
	}
	pastDue, err := h.applyPaymentFailure(ctx, workspaceID, state)
	if err != nil {
		return inv, workspaceID, err
	}

	// The email gives the buyer time to pay before the plan ends. It is for a payment
	// of the current subscription only: a declined first payment, or a declined change
	// of the plan, was on the owner's own screen.
	if !pastDue || h.notifier == nil || inv.CustomerEmail == "" {
		return inv, workspaceID, nil
	}
	confirm := event.Type == "invoice.payment_action_required"
	if h.subs != nil {
		// Both events read the same state, so the buyer gets one email.
		if confirm, err = h.subs.NeedsConfirmation(ctx, inv.ID); err != nil {
			return inv, workspaceID, err
		}
	}
	if confirm {
		h.notifier.NotifyPaymentConfirm(ctx, inv.CustomerEmail, workspaceID, inv.ID)
	} else {
		h.notifier.NotifyPaymentDue(ctx, inv.CustomerEmail, workspaceID, inv.ID)
	}
	return inv, workspaceID, nil
}

// applyPaymentFailure applies a failed payment to the workspace's current
// subscription and reports whether that subscription is now past due.
func (h *WebhookHandler) applyPaymentFailure(ctx context.Context, workspaceID string, state StripeSubscription) (pastDue bool, err error) {
	if h.subs != nil {
		if state.ID == "" {
			return false, nil
		}
		change, err := h.applySubscription(ctx, workspaceID, state, fromPaymentFailure)
		if err != nil || change.after == nil {
			return false, err
		}
		status := stripe.SubscriptionStatus(change.after.Status)
		return status == stripe.SubscriptionStatusPastDue || status == stripe.SubscriptionStatusUnpaid, nil
	}

	unlock, err := h.store.LockBilling(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	defer unlock()
	existing, err := h.store.GetSubscription(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && existing == nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the workspace's subscription: %w", err)
	}
	if existing.Status == "trialing" || !appliesFromEvent(*existing, state, fromPaymentFailure) {
		return false, nil
	}
	existing.Status = string(stripe.SubscriptionStatusPastDue)
	if err := h.store.UpsertSubscription(ctx, existing); err != nil {
		return false, fmt.Errorf("upsert subscription: %w", err)
	}
	return true, nil
}

// planFromSubscription determines the plan from the metadata of the price of a
// Stripe subscription. A price without a known plan is Team, the only plan that is
// sold through Stripe.
func planFromSubscription(sub *stripe.Subscription) Plan {
	if sub.Items == nil || len(sub.Items.Data) == 0 {
		return PlanNone
	}

	item := sub.Items.Data[0]
	if item.Price != nil && item.Price.Metadata != nil {
		if p, ok := item.Price.Metadata["bowrain_plan"]; ok {
			plan := Plan(p)
			if ValidPlans[plan] {
				return plan
			}
		}
	}
	return PlanTeam
}

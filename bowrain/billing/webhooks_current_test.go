package billing

import (
	"encoding/json"
	"iter"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

func subscriptionEvent(t *testing.T, eventType stripe.EventType, id, plan string, quantity int64, status stripe.SubscriptionStatus) stripe.Event {
	t.Helper()
	raw, err := json.Marshal(stripe.Subscription{
		ID:       id,
		Customer: &stripe.Customer{ID: "cus_1"},
		Status:   status,
		Metadata: map[string]string{"workspace_id": "ws-1"},
		Items: &stripe.SubscriptionItemList{Data: []*stripe.SubscriptionItem{{
			Quantity: quantity,
			Price:    &stripe.Price{Metadata: map[string]string{"bowrain_plan": plan}},
		}}},
	})
	require.NoError(t, err)
	return stripe.Event{Type: eventType, Data: &stripe.EventData{Raw: raw}}
}

func storedOn(sub Subscription) *recordingStore {
	sub.WorkspaceID = "ws-1"
	sub.StripeCustomerID = "cus_1"
	return &recordingStore{upsertedSubs: []*Subscription{&sub}}
}

func (r *recordingStore) current() Subscription { return *r.upsertedSubs[len(r.upsertedSubs)-1] }

// An event for a subscription that is not the workspace's current one leaves the
// workspace as it is.
func TestWebhook_AnotherSubscriptionChangesNothing(t *testing.T) {
	team := Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_team", SeatCount: 4}

	for name, event := range map[string]stripe.Event{
		"its end":       subscriptionEvent(t, "customer.subscription.deleted", "sub_old", "team", 1, stripe.SubscriptionStatusCanceled),
		"its renewal":   subscriptionEvent(t, "customer.subscription.updated", "sub_old", "team", 1, stripe.SubscriptionStatusActive),
		"its creation":  subscriptionEvent(t, "customer.subscription.created", "sub_old", "team", 1, stripe.SubscriptionStatusActive),
		"a failed bill": failedInvoice(t, "sub_old"),
	} {
		t.Run(name, func(t *testing.T) {
			store := storedOn(team)
			tracker := &funnelTracker{}
			handler := NewWebhookHandler(store, "whsec_test")
			handler.SetEventTracker(tracker)

			require.NoError(t, handler.dispatch(t.Context(), event))

			assert.Len(t, store.upsertedSubs, 1, "the workspace's subscription must not be written")
			assert.NotContains(t, tracker.names(), analytics.EventSubscriptionCancelled)
		})
	}
}

func failedInvoice(t *testing.T, subscriptionID string) stripe.Event {
	t.Helper()
	raw, err := json.Marshal(stripe.Invoice{
		ID:            "in_1",
		CustomerEmail: "owner@example.com",
		Parent: &stripe.InvoiceParent{SubscriptionDetails: &stripe.InvoiceParentSubscriptionDetails{
			Metadata:     map[string]string{"workspace_id": "ws-1"},
			Subscription: &stripe.Subscription{ID: subscriptionID},
		}},
	})
	require.NoError(t, err)
	return stripe.Event{Type: "invoice.payment_failed", Data: &stripe.EventData{Raw: raw}}
}

// account is a workspace with a Stripe account in memory, whose webhooks read
// the state of a subscription from Stripe.
type account struct {
	*stripetest.Server
	store   *recordingStore
	handler *WebhookHandler
	tracker *funnelTracker
	mails   *sentEmails
}

func newAccount(t *testing.T, stored Subscription) *account {
	t.Helper()
	srv := stripetest.New()
	t.Cleanup(srv.Close)
	srv.Create("customers", stripetest.Object{"id": "cus_1"})
	srv.Create("invoices", stripetest.Object{"id": "in_1", "object": "invoice", "customer": "cus_1", "status": "open"})
	a := &account{Server: srv, store: storedOn(stored), tracker: &funnelTracker{}, mails: &sentEmails{}}
	a.handler = NewWebhookHandler(a.store, "whsec_test")
	a.handler.SetSubscriptionReader(NewStripeClient("sk_test_1", WithStripeAPI(srv.URL)))
	a.handler.SetEventTracker(a.tracker)
	a.handler.SetNotifier(notifierOf(a.mails))
	return a
}

// subscribe adds a subscription to the customer in Stripe.
func (a *account) subscribe(id, plan string, seats int, status string) {
	sub := stripetest.Subscription("cus_1", "ws-1", "price_"+plan, plan, seats, status)
	sub["id"] = id
	a.Create("subscriptions", sub)
}

func (a *account) deliver(t *testing.T, events ...stripe.Event) {
	t.Helper()
	for _, e := range events {
		require.NoError(t, a.handler.dispatch(t.Context(), e))
	}
}

// For a renewal that the bank wants confirmed, Stripe sends two events, in any order. The
// buyer gets one email, and it is about the confirmation.
func TestPaymentThatNeedsAConfirmation_SendsOneEmail(t *testing.T) {
	failed := failedInvoice(t, "sub_1")
	action := failed
	action.Type = "invoice.payment_action_required"
	for name, tc := range map[string]struct {
		intent string
		events []stripe.Event
		want   string
	}{
		"failed first":                   {"requires_action", []stripe.Event{failed, action, failed, action}, "confirm ws-1 owner@example.com"},
		"action first":                   {"requires_action", []stripe.Event{action, failed}, "confirm ws-1 owner@example.com"},
		"a declined card":                {"requires_payment_method", []stripe.Event{failed, failed}, "payment ws-1 owner@example.com"},
		"declined after the action":      {"requires_payment_method", []stripe.Event{action, failed}, "payment ws-1 owner@example.com"},
		"paid before the events arrived": {"succeeded", []stripe.Event{action, failed}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAccount(t, Subscription{WorkspaceID: "ws-1", Plan: PlanTeam, Status: "active", StripeCustomerID: "cus_1", StripeSubscriptionID: "sub_1"})
			status := "past_due"
			if tc.intent == "succeeded" {
				status = "active"
			}
			a.subscribe("sub_1", "team", 1, status)
			intent := a.Create("payment_intents", stripetest.Object{"object": "payment_intent", "status": tc.intent})
			a.Update("in_1", stripetest.Object{"payments": stripetest.Object{"object": "list", "data": []any{stripetest.Object{
				"object": "invoice_payment", "is_default": true, "payment": stripetest.Object{"type": "payment_intent", "payment_intent": intent},
			}}}})

			// Without the state of the payment there is no email, and Stripe sends the event again.
			if tc.want != "" {
				a.Fail("GET /v1/invoices/in_1", stripetest.Failure{Status: http.StatusInternalServerError, Type: "api_error", Message: "try again"})
				require.Error(t, a.handler.dispatch(t.Context(), tc.events[0]))
				require.Empty(t, a.mails.sent)
				a.Fail("GET /v1/invoices/in_1", stripetest.Failure{})
			}

			a.deliver(t, tc.events...)
			assert.Equal(t, tc.want, strings.Join(a.mails.sent, ", "))
		})
	}
}

func checkoutCompleted(t *testing.T, subscriptionID, plan, seats string) stripe.Event {
	t.Helper()
	raw, err := json.Marshal(stripe.CheckoutSession{
		ID:           "cs_1",
		Customer:     &stripe.Customer{ID: "cus_1"},
		Subscription: &stripe.Subscription{ID: subscriptionID},
		Metadata:     map[string]string{"workspace_id": "ws-1", "plan": plan, "seats": seats},
	})
	require.NoError(t, err)
	return stripe.Event{Type: "checkout.session.completed", Data: &stripe.EventData{Raw: raw}}
}

// The workspace had Team, canceled it and bought it again. Stripe's events arrive in
// any order, with states that are out of date, and each of them twice. The
// workspace has the second subscription every time.
func TestWebhook_EveryOrderOfEventsGivesTheSameSubscription(t *testing.T) {
	const active, incomplete = stripe.SubscriptionStatusActive, stripe.SubscriptionStatusIncomplete
	events := []stripe.Event{
		subscriptionEvent(t, "customer.subscription.updated", "sub_old", "team", 1, active),
		subscriptionEvent(t, "customer.subscription.deleted", "sub_old", "team", 1, stripe.SubscriptionStatusCanceled),
		subscriptionEvent(t, "customer.subscription.created", "sub_team", "team", 2, incomplete),
		checkoutCompleted(t, "sub_team", "team", "2"),
		subscriptionEvent(t, "customer.subscription.updated", "sub_team", "team", 3, active),
	}
	for order := range permutations(len(events)) {
		a := newAccount(t, Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_old", SeatCount: 1})
		a.subscribe("sub_old", "team", 1, "canceled")
		a.subscribe("sub_team", "team", 3, "active")
		for _, i := range order {
			a.deliver(t, events[i], events[i])
		}
		got := a.store.current()
		assert.Equal(t, PlanTeam, got.Plan, "order %v", order)
		assert.Equal(t, "sub_team", got.StripeSubscriptionID, "order %v", order)
		assert.Equal(t, "active", got.Status, "order %v", order)
		assert.Equal(t, 3, got.SeatCount, "order %v", order)
		assert.False(t, got.CurrentPeriodEnd.IsZero(), "order %v", order)
		a.Close()
	}
}

func permutations(n int) iter.Seq[[]int] {
	return func(yield func([]int) bool) {
		order := make([]int, 0, n)
		used := make([]bool, n)
		var walk func() bool
		walk = func() bool {
			if len(order) == n {
				return yield(slices.Clone(order))
			}
			for i := range n {
				if used[i] {
					continue
				}
				used[i], order = true, append(order, i)
				if !walk() {
					return false
				}
				used[i], order = false, order[:len(order)-1]
			}
			return true
		}
		walk()
	}
}

// What each status of the current subscription means for the workspace.
func TestWebhook_StatusOfTheCurrentSubscription(t *testing.T) {
	for _, tc := range []struct {
		status string
		plan   Plan
		id     string
	}{
		{"active", PlanTeam, "sub_team"},
		{"trialing", PlanTeam, "sub_team"},
		{"past_due", PlanTeam, "sub_team"},
		{"unpaid", PlanNone, "sub_team"},
		{"paused", PlanNone, "sub_team"},
		{"canceled", PlanNone, ""},
	} {
		t.Run(tc.status, func(t *testing.T) {
			a := newAccount(t, Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_team", SeatCount: 2})
			a.subscribe("sub_team", "team", 2, tc.status)

			a.deliver(t, subscriptionEvent(t, "customer.subscription.updated", "sub_team", "team", 2, "active"))

			got := a.store.current()
			assert.Equal(t, tc.plan, got.Plan)
			assert.Equal(t, tc.status, got.Status)
			assert.Equal(t, tc.id, got.StripeSubscriptionID)
			assert.Equal(t, "cus_1", got.StripeCustomerID)
		})
	}
}

// A subscription whose first payment is not complete gives no plan, and one that
// never got a payment does not end the plan the workspace has.
func TestWebhook_FirstPaymentNotComplete(t *testing.T) {
	for _, status := range []stripe.SubscriptionStatus{"incomplete", "incomplete_expired"} {
		a := newAccount(t, Subscription{Plan: PlanTeam, Status: "trialing"})
		a.subscribe("sub_team", "team", 2, string(status))

		a.deliver(t,
			subscriptionEvent(t, "customer.subscription.created", "sub_team", "team", 2, "active"),
			subscriptionEvent(t, "customer.subscription.updated", "sub_team", "team", 2, status),
			failedInvoice(t, "sub_team"),
		)

		assert.Len(t, a.store.upsertedSubs, 1, "%s: the trial stays", status)
		assert.Empty(t, a.mails.sent, "%s: the declined payment was on the owner's screen", status)
	}
}

// The end of the current subscription makes another one that has started the
// current one, because the customer pays for it.
func TestWebhook_EndOfTheCurrentSubscriptionMovesToTheOther(t *testing.T) {
	a := newAccount(t, Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_old", SeatCount: 1})
	a.subscribe("sub_old", "team", 1, "canceled")
	a.subscribe("sub_team", "team", 4, "active")

	a.deliver(t, subscriptionEvent(t, "customer.subscription.deleted", "sub_old", "team", 1, "canceled"))

	assert.Equal(t, "sub_team", a.store.current().StripeSubscriptionID)
	assert.Equal(t, PlanTeam, a.store.current().Plan)
	assert.NotContains(t, a.tracker.names(), analytics.EventSubscriptionCancelled)
}

// A second open subscription changes nothing in the workspace and is recorded for
// the administrators, because the customer pays twice.
func TestWebhook_SecondOpenSubscriptionIsRecorded(t *testing.T) {
	a := newAccount(t, Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_old", SeatCount: 1})
	a.subscribe("sub_old", "team", 1, "active")
	a.subscribe("sub_team", "team", 4, "active")

	a.deliver(t, checkoutCompleted(t, "sub_team", "team", "4"))

	assert.Len(t, a.store.upsertedSubs, 1)
	require.Len(t, a.store.recordedEvts, 1)
	assert.Equal(t, "second_subscription", a.store.recordedEvts[0].EventType)
	assert.Contains(t, a.store.recordedEvts[0].Detail, "sub_team")
}

// A failed renewal sets the subscription past due and tells the owner. A failed
// payment for a change of the plan leaves the subscription active, and the owner
// saw it on the screen.
func TestWebhook_FailedPayment(t *testing.T) {
	for status, mails := range map[string]int{"past_due": 1, "active": 0} {
		a := newAccount(t, Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_old", SeatCount: 1})
		a.subscribe("sub_old", "team", 1, status)

		a.deliver(t, failedInvoice(t, "sub_old"))

		assert.Equal(t, status, a.store.current().Status)
		assert.Equal(t, PlanTeam, a.store.current().Plan)
		assert.Len(t, a.mails.sent, mails, status)
	}
}

// A plan an administrator gave stays when an event for an old subscription
// arrives late.
func TestWebhook_GivenPlanStaysAfterALateEvent(t *testing.T) {
	a := newAccount(t, Subscription{Plan: PlanEnterprise, Status: "active"})
	a.subscribe("sub_old", "team", 1, "canceled")

	a.deliver(t,
		subscriptionEvent(t, "customer.subscription.updated", "sub_old", "team", 1, "active"),
		subscriptionEvent(t, "customer.subscription.deleted", "sub_old", "team", 1, "canceled"),
	)

	assert.Len(t, a.store.upsertedSubs, 1)
}

// A failed read from Stripe fails the event, so that Stripe sends it again.
func TestWebhook_UnreadableSubscriptionIsAnError(t *testing.T) {
	a := newAccount(t, Subscription{Plan: PlanTeam, Status: "active", StripeSubscriptionID: "sub_old"})
	a.Fail("GET /v1/subscriptions/sub_old", stripetest.Failure{Status: 500, Type: "api_error", Message: "try later"})

	err := a.handler.dispatch(t.Context(), subscriptionEvent(t, "customer.subscription.updated", "sub_old", "team", 2, "active"))

	require.Error(t, err)
	assert.Len(t, a.store.upsertedSubs, 1)
}

// A cancellation for the end of the period is stored with its date, in either of
// the two forms Stripe has for it.
func TestStripeSubscription_CancelAt(t *testing.T) {
	end := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)
	items := &stripe.SubscriptionItemList{Data: []*stripe.SubscriptionItem{{Quantity: 1, CurrentPeriodEnd: end.Unix()}}}
	for name, sub := range map[string]*stripe.Subscription{
		"cancel_at":            {Status: "active", Items: items, CancelAt: end.Unix()},
		"cancel_at_period_end": {Status: "active", Items: items, CancelAtPeriodEnd: true},
	} {
		got := stripeSubscription(sub)
		require.NotNil(t, got.CancelAt, name)
		assert.Equal(t, end, *got.CancelAt, name)
	}
	assert.Nil(t, stripeSubscription(&stripe.Subscription{Status: "active", Items: items}).CancelAt)
}

// A credit pack paid by a method that takes time adds the credits when the money
// arrives, and not when the form is complete.
func TestWebhook_CreditPackWaitsForTheMoney(t *testing.T) {
	store := &recordingStore{}
	handler := NewWebhookHandler(store, "whsec_test")
	session := func(eventType stripe.EventType, paid stripe.CheckoutSessionPaymentStatus) stripe.Event {
		raw, err := json.Marshal(stripe.CheckoutSession{
			ID:            "cs_pack",
			PaymentStatus: paid,
			Metadata:      map[string]string{"workspace_id": "ws-1", "type": "credit_pack"},
		})
		require.NoError(t, err)
		return stripe.Event{Type: eventType, Data: &stripe.EventData{Raw: raw}}
	}

	require.NoError(t, handler.dispatch(t.Context(), session("checkout.session.completed", "unpaid")))
	assert.Zero(t, store.grantedCredits)

	require.NoError(t, handler.dispatch(t.Context(), session("checkout.session.async_payment_succeeded", "paid")))
	assert.Equal(t, int64(CreditPackCredits), store.grantedCredits)
}

// The purchase that ends the trial counts once, whichever event about it arrives
// first.
func TestWebhook_TrialConversionCountsOnce(t *testing.T) {
	created := subscriptionEvent(t, "customer.subscription.created", "sub_team", "team", 2, "incomplete")
	completed := checkoutCompleted(t, "sub_team", "team", "2")
	for _, events := range [][]stripe.Event{{created, completed}, {completed, created}} {
		a := newAccount(t, Subscription{Plan: PlanTeam, Status: "trialing"})
		a.subscribe("sub_team", "team", 2, "active")

		a.deliver(t, events...)

		converted := 0
		for _, name := range a.tracker.names() {
			if name == analytics.EventTrialConverted {
				converted++
			}
		}
		assert.Equal(t, 1, converted)
	}
}

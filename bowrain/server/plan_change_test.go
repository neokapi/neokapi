package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

func (w *stripeWorkspace) change(t *testing.T, p billing.PlanPreview) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, http.MethodPost, "change", changeBody(p))
}

func changeBody(p billing.PlanPreview) string {
	return fmt.Sprintf(`{"plan":%q,"due_now":%d,"start_now":true}`, p.Plan, p.DueNow)
}

// paid delivers the event of the latest invoice of a subscription, which gives its
// credits.
func (w *stripeWorkspace) paid(t *testing.T, sub string) {
	t.Helper()
	invoice := w.stripe.Get(sub)["latest_invoice"].(string)
	w.event(t, "evt_"+invoice, "invoice.paid", w.stripe.Get(invoice))
}

// A higher plan starts when it is paid, with a whole month and its credits. The money for
// the rest of the month before is taken off.
func TestPlanChange_Higher(t *testing.T) {
	w := newStripeWorkspace(t)
	w.stripe.SetVAT(25)
	sub := w.buyPlan(t, "pro", stripetest.CardWorks)
	w.paid(t, sub)
	require.Equal(t, int64(300_000), w.credits(t))

	preview := w.preview(t, "team")
	assert.True(t, preview.AtOnce)
	assert.True(t, preview.VATIncluded)
	assert.WithinDuration(t, time.Now(), preview.StartsAt, time.Minute)
	assert.InDelta(t, 1125/2, preview.Credit, 30, "half of the month is left, with its VAT")
	assert.InDelta(t, 6125-preview.Credit, preview.DueNow, 1)
	assert.Equal(t, int64(4900), preview.Amount)
	assert.Equal(t, int64(2_000_000), preview.CreditsNow)
	assert.Equal(t, int64(2_000_000), preview.MonthlyCredits)
	assert.Nil(t, preview.TrialEndsAt)

	w.rejected(t, w.call(t, http.MethodPost, "change", fmt.Sprintf(`{"plan":"team","due_now":%d}`, preview.DueNow)), http.StatusBadRequest, "start_now")
	assert.Equal(t, billing.PaymentDone, read[billing.PaymentOutcome](t, w.change(t, preview)).Status)

	stored := w.subscription(t)
	assert.Equal(t, billing.PlanTeam, stored.Plan)
	assert.Equal(t, sub, stored.StripeSubscriptionID, "the subscription stays")
	account := w.account(t)
	assert.Equal(t, int64(4900), account.Subscription.Amount)
	assert.WithinDuration(t, time.Now().AddDate(0, 1, 0), account.Subscription.PeriodEnd, 4*24*time.Hour)
	assert.Equal(t, preview.DueNow, w.invoices(t)[0].Total)

	w.paid(t, sub)
	assert.Equal(t, int64(2_000_000), w.credits(t))
}

// The server compares the amount again before the payment. The owner never pays more than
// the page showed.
func TestPlanChange_TheAmountWentUp(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buyPlan(t, "pro", stripetest.CardWorks)
	preview := w.preview(t, "team")

	outdated := preview
	outdated.DueNow--
	w.rejected(t, w.change(t, outdated), http.StatusConflict, `"error":"preview_outdated"`)
	w.rejected(t, w.call(t, http.MethodPost, "change", `{"plan":"team"}`), http.StatusConflict, `"error":"preview_outdated"`)
	assert.Equal(t, billing.PlanPro, w.subscription(t).Plan)
	assert.Len(t, w.invoices(t), 1)

	more := preview
	more.DueNow += 100
	read[billing.PaymentOutcome](t, w.change(t, more))
	assert.Equal(t, preview.DueNow, w.invoices(t)[0].Total, "a confirmed amount is the most that is paid")
}

// Two confirmations of the same change, such as a double click, are paid once.
func TestPlanChange_Twice(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buyPlan(t, "pro", stripetest.CardWorks)
	body := changeBody(w.preview(t, "team"))

	recs := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i := range recs {
		wg.Go(func() {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/"+w.slug+"/billing/change", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+w.token)
			recs[i] = httptest.NewRecorder()
			w.GetEcho().ServeHTTP(recs[i], req)
		})
	}
	wg.Wait()

	for _, rec := range recs {
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	assert.Len(t, w.invoices(t), 2, "the first payment and one change")
}

// After a declined payment the plan is as it was, and nothing is left to pay.
func TestPlanChange_Declined(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buyPlan(t, "pro", stripetest.CardDeclined)

	w.rejected(t, w.change(t, w.preview(t, "team")), http.StatusPaymentRequired, `"error":"card_declined"`)

	assert.Equal(t, billing.PlanPro, w.subscription(t).Plan)
	account := w.account(t)
	assert.Equal(t, billing.PlanPro, account.Subscription.Plan)
	assert.Nil(t, account.Subscription.Waiting)
	assert.Nil(t, account.Subscription.OpenInvoice)
	assert.Nil(t, w.stripe.Get(sub)["pending_update"])
	assert.Len(t, w.invoices(t), 1, "the void invoice of the change is not listed")
}

// Stripe can have a card of which it returns no details. A declined payment is then
// still a declined card, and a subscription without any card has a message of its own.
func TestPlanChange_ACardOnlyStripeHas(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buyPlan(t, "pro", stripetest.CardWorks)
	customer := w.stripe.Get(sub)["customer"].(string)
	w.stripe.Update(sub, stripetest.Object{"default_payment_method": nil})
	w.stripe.Update(customer, stripetest.Object{"invoice_settings": nil})
	require.Nil(t, w.account(t).Card)
	team := w.preview(t, "team")

	w.rejected(t, w.change(t, team), http.StatusConflict, "the workspace has no card")

	w.stripe.Fail("POST /v1/subscriptions/"+sub, stripetest.Failure{
		Status: http.StatusPaymentRequired, Type: "card_error", Code: "card_declined", Message: "Your card was declined.",
	})
	w.rejected(t, w.change(t, team), http.StatusPaymentRequired, `"error":"card_declined"`)
}

// A change waits while the bank of the card asks for a confirmation.
func TestPlanChange_ConfirmationOfTheBank(t *testing.T) {
	start := func(t *testing.T) (*stripeWorkspace, billing.PaymentOutcome) {
		t.Helper()
		w := newStripeWorkspace(t)
		w.buyPlan(t, "pro", stripetest.CardConfirm)
		preview := w.preview(t, "team")
		outcome := read[billing.PaymentOutcome](t, w.change(t, preview))
		assert.Equal(t, billing.PaymentConfirm, outcome.Status)
		assert.NotEmpty(t, outcome.ClientSecret)
		account := w.account(t)
		assert.Equal(t, billing.PlanPro, account.Subscription.Plan)
		require.NotNil(t, account.Subscription.Waiting)
		assert.Equal(t, billing.PlanTeam, account.Subscription.Waiting.Plan)
		assert.Equal(t, preview.DueNow, account.Subscription.Waiting.Due)
		assert.True(t, account.Subscription.Waiting.Confirm)
		assert.Nil(t, account.Subscription.OpenInvoice)
		return w, outcome
	}
	t.Run("confirmed", func(t *testing.T) {
		w, outcome := start(t)
		w.stripe.Confirm(outcome.ClientSecret, true)
		account := w.account(t)
		assert.Nil(t, account.Subscription.Waiting)
		assert.Equal(t, billing.PlanTeam, account.Subscription.Plan)
		assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan, "reading the account updates the workspace")
	})
	t.Run("refused and undone", func(t *testing.T) {
		w, outcome := start(t)
		w.stripe.Confirm(outcome.ClientSecret, false)
		w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team"}`), http.StatusConflict, "waits for its payment")
		read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
		account := w.account(t)
		assert.Nil(t, account.Subscription.Waiting)
		assert.Equal(t, billing.PlanPro, account.Subscription.Plan)
	})
	t.Run("paid later", func(t *testing.T) {
		w, outcome := start(t)
		again := read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "pay", ""))
		assert.Equal(t, outcome, again, "the same payment is confirmed")
	})
}

// A lower plan starts at the end of the paid period, and can be undone until then.
func TestPlanChange_Lower(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, stripetest.CardWorks)
	w.paid(t, sub)
	end := w.account(t).Subscription.PeriodEnd

	preview := w.preview(t, "pro")
	assert.False(t, preview.AtOnce)
	assert.True(t, end.Equal(preview.StartsAt))
	assert.Zero(t, preview.DueNow)
	assert.Zero(t, preview.Credit)
	assert.Zero(t, preview.CreditsNow)
	assert.Equal(t, int64(900), preview.Amount)
	assert.Equal(t, int64(300_000), preview.MonthlyCredits)
	for range 2 {
		read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "change", `{"plan":"pro"}`))
	}

	account := w.account(t)
	assert.Equal(t, billing.PlanTeam, account.Subscription.Plan)
	require.NotNil(t, account.Subscription.Scheduled)
	assert.Equal(t, billing.PlanPro, account.Subscription.Scheduled.Plan)
	assert.Equal(t, int64(900), account.Subscription.Scheduled.Amount)
	assert.True(t, end.Equal(account.Subscription.Scheduled.At))
	assert.Equal(t, int64(900), account.Subscription.NextPayment.Amount)
	assert.Equal(t, billing.PlanTeam, w.subscription(t).Plan)
	assert.Equal(t, billing.PlanPro, w.subscription(t).PlannedPlan)
	assert.Equal(t, int64(2_000_000), w.credits(t), "the credits of Team last until then")

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
	assert.Nil(t, w.account(t).Subscription.Scheduled)
	assert.Empty(t, w.subscription(t).PlannedPlan)
	assert.Equal(t, int64(4900), w.account(t).Subscription.NextPayment.Amount)

	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "pro")))
	w.stripe.Renew(sub, stripetest.CardWorks)
	w.event(t, "evt_renewal", "customer.subscription.updated", w.stripe.Get(sub))
	w.paid(t, sub)
	assert.Equal(t, billing.PlanPro, w.subscription(t).Plan)
	assert.Empty(t, w.subscription(t).PlannedPlan, "the change has started")
	assert.Nil(t, w.account(t).Subscription.Scheduled)
	assert.Equal(t, int64(900), w.invoices(t)[0].Total)

	// The schedule of the change is still there, and another change is possible.
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team")))
	assert.Equal(t, billing.PlanTeam, w.account(t).Subscription.Plan)
}

// A cancellation takes the place of a planned change.
func TestPlanChange_ThenCancel(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, stripetest.CardWorks)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "pro")))

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "cancel", ""))

	account := w.account(t)
	assert.Nil(t, account.Subscription.Scheduled)
	assert.NotNil(t, account.Subscription.CancelAt)
	assert.Empty(t, w.subscription(t).PlannedPlan)
	w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"pro"}`), http.StatusConflict, "is cancelled")
}

// A plan can have room for fewer people than the workspace has. Nobody loses access, so
// the owner cannot choose it.
func TestPlanChange_TooManyMembers(t *testing.T) {
	w := newStripeWorkspace(t)
	require.Equal(t, http.StatusCreated, w.member(t, "ada").Code)
	const refused = "Pro is for one person, and this workspace has 2 members. Remove members first."
	pro := strings.ReplaceAll(teamForm, `"plan":"team"`, `"plan":"pro"`)
	w.rejected(t, w.call(t, http.MethodPost, "payments", pro), http.StatusConflict, refused)
	w.rejected(t, w.checkout(t, "pro"), http.StatusConflict, refused)

	w.buy(t, stripetest.CardWorks)
	sent := len(w.stripe.Requests())
	for _, route := range []string{"preview", "change"} {
		rec := w.call(t, http.MethodPost, route, `{"plan":"pro"}`)
		w.rejected(t, rec, http.StatusConflict, refused)
		assert.Contains(t, rec.Body.String(), `"code":"member_limit"`)
	}
	assert.Empty(t, w.changesSince(sent), "nothing changes in Stripe")
}

// member adds a person to the workspace.
func (w *stripeWorkspace) member(t *testing.T, name string) *httptest.ResponseRecorder {
	t.Helper()
	u := &platauth.User{Email: name + "@fernwell.test", Name: name}
	require.NoError(t, w.AuthStore.CreateUser(t.Context(), u))
	return membersRequest(t, w.Server, http.MethodPost, "/api/v1/"+w.slug+"/members", w.token, map[string]any{"user_id": u.ID, "role": "member"})
}

// admit is the check of a person who accepts an invitation.
func (w *stripeWorkspace) admit(t *testing.T) error {
	t.Helper()
	joined, err := w.admitMember(t.Context(), w.id)
	if err == nil {
		joined()
	}
	return err
}

func (w *stripeWorkspace) invite(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return membersRequest(t, w.Server, http.MethodPost, "/api/v1/"+w.slug+"/invites", w.token, map[string]any{"role": "member"})
}

// On a plan for one person nobody can be added or invited, until the workspace has a
// higher plan.
func TestMemberLimit(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buyPlan(t, "pro", stripetest.CardWorks)
	const full = "Pro is for one person. More people can join after the owner moves the workspace to a higher plan on the Billing page."
	w.rejected(t, w.member(t, "ada"), http.StatusConflict, full)
	w.rejected(t, w.invite(t), http.StatusConflict, full)

	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team")))
	assert.Equal(t, http.StatusCreated, w.member(t, "tove").Code)
	assert.Equal(t, http.StatusCreated, w.invite(t).Code)
}

// A lower plan that is planned counts already, and an invitation from before gives no
// way around it.
func TestMemberLimit_OfAPlannedPlan(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, stripetest.CardWorks)
	rec := w.invite(t)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "pro")))

	day := w.account(t).Subscription.PeriodEnd.UTC().Format("January 2, 2006")
	w.rejected(t, w.member(t, "ada"), http.StatusConflict, "Pro is for one person, and this workspace moves to it on "+day)
	var limit *billing.MemberLimitError
	require.ErrorAs(t, w.admit(t), &limit)
	assert.Equal(t, billing.PlanPro, limit.Plan)

	read[billing.PaymentOutcome](t, w.call(t, http.MethodPost, "keep", ""))
	require.NoError(t, w.admit(t))
	assert.Equal(t, http.StatusCreated, w.member(t, "tove").Code)
}

// meanwhile is a billing store where something else happens just before a request gets the
// lock on the billing of a workspace.
type meanwhile struct {
	*billing.PgBillingStore
	do func()
}

func (m *meanwhile) LockBilling(ctx context.Context, workspaceID string) (func(), error) {
	if do := m.do; do != nil {
		m.do = nil
		do()
	}
	return m.PgBillingStore.LockBilling(ctx, workspaceID)
}

// beforeLock makes do happen just before the next request of the server gets the lock.
func (w *stripeWorkspace) beforeLock(t *testing.T, do func()) {
	t.Helper()
	store, ok := w.BillingStore.(*billing.PgBillingStore)
	require.True(t, ok)
	w.BillingStore = &meanwhile{PgBillingStore: store, do: do}
	t.Cleanup(func() { w.BillingStore = store })
}

// Somebody joins after the first check of a change to a plan for one person. The change is
// rejected, and the workspace keeps its plan.
func TestMemberLimit_JoiningDuringAChange(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, stripetest.CardWorks)
	preview := w.preview(t, "pro")
	ada := &platauth.User{Email: "ada@fernwell.test", Name: "Ada"}
	require.NoError(t, w.AuthStore.CreateUser(t.Context(), ada))
	w.beforeLock(t, func() {
		require.NoError(t, w.AuthStore.AddMember(t.Context(), w.id, ada.ID, platauth.RoleMember))
	})

	w.rejected(t, w.change(t, preview), http.StatusConflict, "Pro is for one person, and this workspace has 2 members.")
	sub, err := w.BillingStore.GetSubscription(t.Context(), w.id)
	require.NoError(t, err)
	assert.Equal(t, billing.PlanTeam, sub.Plan)
	assert.Empty(t, sub.PlannedPlan)
}

// The owner moves to a plan for one person while somebody joins.
func TestMemberLimit_ChangeDuringJoining(t *testing.T) {
	for name, join := range map[string]func(w *stripeWorkspace) error{
		"added": func(w *stripeWorkspace) error {
			if rec := w.member(t, "ada"); rec.Code != http.StatusConflict {
				return fmt.Errorf("status %d: %s", rec.Code, rec.Body)
			}
			return nil
		},
		"invited": func(w *stripeWorkspace) error {
			err := w.admit(t)
			if _, full := errors.AsType[*billing.MemberLimitError](err); !full {
				return fmt.Errorf("not the member limit: %v", err)
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newStripeWorkspace(t)
			w.buy(t, stripetest.CardWorks)
			preview := w.preview(t, "pro")
			w.beforeLock(t, func() { read[billing.PaymentOutcome](t, w.change(t, preview)) })

			require.NoError(t, join(w))
			members, err := w.AuthStore.ListMembers(t.Context(), w.id)
			require.NoError(t, err)
			assert.Len(t, members, 1)
		})
	}
}

// The smaller plan counts for joining as soon as Stripe has it, before the update from
// Stripe.
func TestMemberLimit_BeforeTheUpdateFromStripe(t *testing.T) {
	w := newStripeWorkspace(t)
	w.buy(t, stripetest.CardWorks)
	preview := w.preview(t, "pro")
	w.WebhookHandler.SetSubscriptionReader(noReader{w.StripeClient})

	read[billing.PaymentOutcome](t, w.change(t, preview))
	var limit *billing.MemberLimitError
	require.ErrorAs(t, w.admit(t), &limit)
	assert.Equal(t, billing.PlanPro, limit.Plan)
}

// noReader reads no subscription, as when Stripe does not respond.
type noReader struct{ *billing.StripeClient }

func (noReader) Subscription(context.Context, string) (billing.StripeSubscription, error) {
	return billing.StripeSubscription{}, errors.New("no answer")
}

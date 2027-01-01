package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
)

const proForm = `{"kind":"plan","plan":"pro","start_now":true,"return_url":"https://app.test/billing"}`

// newProBuyer subscribes to Pro, some days ago.
func newProBuyer(t *testing.T, daysAgo int) (b buyer, invoice string) {
	t.Helper()
	b = newCustomer(t)
	b.w = b.onboard(t, b.admin, "fernwell")
	b.openPayment(t)
	b.endTrials(t)
	b.live.SetClock(func() time.Time { return time.Now().AddDate(0, 0, -daysAgo) })
	b.sub = b.live.Get(b.pay(t, b.w, b.live, proForm))["subscription"].(string)
	b.live.SetClock(time.Now)
	return b, b.live.Get(b.sub)["latest_invoice"].(string)
}

// change moves the workspace to another plan, and delivers the events about it. It
// returns the latest invoice.
func (b buyer) change(t *testing.T, plan string) string {
	t.Helper()
	code, preview := b.billing(t, b.w, http.MethodPost, "/preview", `{"plan":"`+plan+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", preview)
	code, got := b.billing(t, b.w, http.MethodPost, "/change", fmt.Sprintf(`{"plan":%q,"due_now":%.0f,"start_now":true}`, plan, preview["due_now"]))
	require.Equal(t, http.StatusOK, code, "%v", got)
	require.Equal(t, "done", got["status"])
	invoice := b.live.Get(b.sub)["latest_invoice"].(string)
	b.liveEvent(t, "customer.subscription.updated", b.sub)
	b.liveEvent(t, "invoice.paid", invoice)
	return invoice
}

// The payment for a higher plan is a purchase with days of its own. A withdrawal from it
// ends the subscription, so what was paid for the plan before comes back with it.
func TestWithdraw_AHigherPlan(t *testing.T) {
	b, pro := newProBuyer(t, 3)
	assert.Equal(t, []string{"Your Pro subscription has started"}, b.mailed(t))
	team := b.change(t, "team")
	assert.Equal(t, []string{"Your Team subscription has started"}, b.mailed(t))

	list := b.purchases(t)
	require.Len(t, list, 1, "the plan before is no purchase of its own any more")
	assert.Equal(t, team, list[0]["id"])
	assert.Equal(t, "team", list[0]["plan"])
	assert.InDelta(t, b.paid(pro)+b.paid(team), list[0]["amount"], 0)

	b.withdraw(t, list[0])
	assert.Equal(t, b.paid(pro)+b.paid(team), b.refunded())
	assert.Equal(t, "canceled", b.live.Get(b.sub)["status"])
	b.assertReadOnly(t, b.w, billing.ReadOnlySubscriptionEnded)
	assert.Empty(t, b.purchases(t))
}

// The month of the higher plan was paid with two payments, and the credits of each plan
// count for the money that paid for it.
func TestWithdraw_UsedCreditsOfAHigherPlan(t *testing.T) {
	b, pro := newProBuyer(t, 3)
	b.use(t, billing.FreeTrialGrantCredits) // all of the credits of Pro
	team := b.change(t, "team")
	b.use(t, billing.FreeTrialGrantCredits+billing.TeamMonthlyCredits/2)

	forTeam := billing.PlanTeam.Spec().PriceCents
	forPro := b.paid(pro) + b.paid(team) - forTeam
	assert.Positive(t, forPro, "the days on Pro")
	plan := b.purchases(t)[0]
	assert.InDelta(t, forPro+forTeam, plan["paid"], 0)
	assert.InDelta(t, forTeam/2, plan["amount"], 2, "nothing for Pro, and half for Team")
	assert.InDelta(t, billing.CreditsForPlan(billing.PlanPro)+billing.TeamMonthlyCredits/2, plan["used_credits"], 0)

	b.withdraw(t, plan)
	assert.InDelta(t, forTeam/2, b.refunded(), 2)
	assert.EqualValues(t, billing.FreeTrialGrantCredits, b.credits(t, b.w))
}

// After the 14 days for the first plan, its days that were used stay paid. What was left of
// its month paid for the higher plan, and comes back.
func TestWithdraw_AHigherPlanAfterTheDaysOfTheFirst(t *testing.T) {
	b, pro := newProBuyer(t, 20)
	assert.Empty(t, b.purchases(t))
	team := b.change(t, "team")

	list := b.purchases(t)
	require.Len(t, list, 1)
	price := billing.PlanTeam.Spec().PriceCents
	assert.Less(t, b.paid(team), price)
	assert.InDelta(t, price, list[0]["amount"], 0)
	b.withdraw(t, list[0])
	assert.Equal(t, price, b.refunded())
	assert.Less(t, price, b.paid(pro)+b.paid(team))
}

// A lower plan starts with a renewal. That is no purchase.
func TestWithdraw_ALowerPlan(t *testing.T) {
	b := newBuyer(t)
	b.mailed(t)
	code, got := b.billing(t, b.w, http.MethodPost, "/change", `{"plan":"pro"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	team := b.purchases(t)[0]

	b.renew(t, 24*time.Hour)
	assert.Empty(t, b.mailed(t))
	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.Equal(t, team["id"], list[0]["id"])
}

// In a trial, another plan costs nothing. The withdrawal is from the trial, and the first
// payment is for the plan that the workspace has then.
func TestWithdraw_AnotherPlanInATrial(t *testing.T) {
	b := newCustomer(t)
	b.openPayment(t)
	b.w = b.onboard(t, b.admin, "fernwell")
	b.sub = b.startTrial(t, b.w)
	b.mailed(t)

	code, preview := b.billing(t, b.w, http.MethodPost, "/preview", `{"plan":"pro"}`)
	require.Equal(t, http.StatusOK, code, "%v", preview)
	assert.Equal(t, true, preview["at_once"])
	assert.Zero(t, preview["due_now"])
	assert.NotEmpty(t, preview["trial_ends_at"])
	code, got := b.billing(t, b.w, http.MethodPost, "/change", `{"plan":"pro"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	b.liveEvent(t, "customer.subscription.updated", b.sub)
	assert.Equal(t, billing.PlanPro, b.subscription(t, b.w).Plan)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), b.credits(t, b.w), "a trial has its credits once")

	list := b.purchases(t)
	require.Len(t, list, 1)
	assert.Equal(t, "trial", list[0]["kind"])
	assert.Equal(t, "pro", list[0]["plan"])

	invoice := b.renew(t, 0)
	assert.Equal(t, []string{"Your Pro subscription has started"}, b.mailed(t))
	assert.Equal(t, billing.PlanPro.Spec().PriceCents, b.paid(invoice))
	assert.Equal(t, int64(billing.FreeTrialGrantCredits)+billing.CreditsForPlan(billing.PlanPro), b.credits(t, b.w))
}

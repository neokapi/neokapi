package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

// remind looks for the emails that a subscription runs, some months from now, and returns
// the ones that the owner got.
func (b buyer) remind(t *testing.T, months int) []sentMessage {
	t.Helper()
	loop := b.billingEmailLoop()
	require.NotNil(t, loop)
	before := len(b.mails.messages())
	loop.Notifier.NotifyRunning(t.Context(), time.Now().AddDate(0, months, 1))
	return b.mails.messages()[before:]
}

// periodEnd is the day of the next payment, as an email in English has it.
func (b buyer) periodEnd(t *testing.T) string {
	t.Helper()
	code, got := b.billing(t, b.w, http.MethodGet, "/account", "")
	require.Equal(t, http.StatusOK, code, "%v", got)
	at, err := time.Parse(time.RFC3339, got["subscription"].(map[string]any)["period_end"].(string))
	require.NoError(t, err)
	return mailDate("en", at)
}

// The email has what the customer pays, and how to cancel, without a link to follow.
func TestSubscriptionRunningEmail(t *testing.T) {
	b := newBuyer(t)
	// The price for new customers is higher now. This one pays the old price.
	b.live.AddPrice("price_live_new", "team", 5900)

	assert.Empty(t, b.remind(t, 4))
	sent := b.remind(t, 5)
	require.Len(t, sent, 1)
	mail := sent[0]
	assert.Equal(t, "admin@fernwell.test", mail.to, "the owner gets it")
	assert.Equal(t, "Your Team subscription is running (admin)", mail.subject)
	assert.Contains(t, mail.body, ">"+b.periodEnd(t)+"<")
	assert.Contains(t, mail.body, ">$49<")
	assert.Contains(t, mail.body, "plus VAT")
	assert.Contains(t, mail.body, "Cancel plan")
	assert.Contains(t, mail.body, `href="https://app.example.test/fernwell/settings/billing"`)
	assert.Contains(t, mail.body, "933 568 326", "the seller")
	assert.NotContains(t, mail.body, "{{")

	assert.Empty(t, b.remind(t, 5), "once for five months")
	assert.Len(t, b.remind(t, 10), 1)
}

// A planned change has another price from the next payment on.
func TestSubscriptionRunningEmail_WithAPlannedChange(t *testing.T) {
	b := newBuyer(t)
	b.change(t, "pro")
	sent := b.remind(t, 5)
	require.Len(t, sent, 1)
	assert.Equal(t, "Your Team subscription is running (admin)", sent[0].subject)
	assert.Contains(t, sent[0].body, ">$49<")
	assert.Contains(t, sent[0].body, ">"+b.periodEnd(t)+" (Pro, $9)<")
}

func TestSubscriptionRunningEmail_NotAfterACancellation(t *testing.T) {
	b := newBuyer(t)

	// The event about the cancellation is not here yet.
	b.live.Update(b.sub, stripetest.Object{"cancel_at_period_end": true})
	assert.Empty(t, b.remind(t, 5))
	b.liveEvent(t, "customer.subscription.updated", b.sub)
	assert.Empty(t, b.remind(t, 5))

	code, got := b.billing(t, b.w, http.MethodPost, "/keep", "")
	require.Equal(t, http.StatusOK, code, "%v", got)
	assert.Len(t, b.remind(t, 5), 1, "the subscription runs again")
}

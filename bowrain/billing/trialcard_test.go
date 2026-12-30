package billing

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

func offerAndTake(t *testing.T, store *PgBillingStore, ws, card string) bool {
	t.Helper()
	seedWorkspace(t, store, ws, "free")
	OfferTrial(t.Context(), store, "owner of "+ws, ws)
	credited, err := store.TakeTrialOffer(t.Context(), ws, card, FreeTrialGrantCredits)
	require.NoError(t, err)
	return credited
}

func TestTakeTrialOffer_OneGrantForACard(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	assert.True(t, offerAndTake(t, store, "first", "a card"))
	assert.True(t, offerAndTake(t, store, "other card", "another card"))
	assert.False(t, offerAndTake(t, store, "second", "a card"))
	assert.Zero(t, credits(t, store, "second"))
	assert.False(t, offerAndTake(t, store, "no card", ""), "a payment method without a number")
	assert.Zero(t, credits(t, store, "no card"))

	// Stripe sends the event again.
	for ws, want := range map[string]bool{"first": true, "second": false} {
		credited, err := store.TakeTrialOffer(ctx, ws, "a card", FreeTrialGrantCredits)
		require.NoError(t, err)
		assert.Equal(t, want, credited, ws)
	}
	assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "first"))
	assert.Zero(t, credits(t, store, "second"))

	// The card still counts when its workspace is gone, and no longer after a year.
	_, err := store.db.ExecContext(ctx, `DELETE FROM workspaces WHERE id = 'first'`)
	require.NoError(t, err)
	require.NoError(t, store.ForgetTrialCards(ctx, time.Now().AddDate(1, 0, -1)))
	assert.False(t, offerAndTake(t, store, "in a year", "a card"))
	require.NoError(t, store.ForgetTrialCards(ctx, time.Now().AddDate(1, 0, 1)))
	assert.True(t, offerAndTake(t, store, "after a year", "a card"))
}

func TestTakeTrialOffer_OneCardAtTheSameTime(t *testing.T) {
	store := newClosedStore(t)
	const n = 6
	for i := range n {
		ws := strconv.Itoa(i)
		seedWorkspace(t, store, ws, "free")
		OfferTrial(t.Context(), store, "owner of "+ws, ws)
	}
	var grants atomic.Int32
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			credited, err := store.TakeTrialOffer(t.Context(), strconv.Itoa(i), "a card", FreeTrialGrantCredits)
			if assert.NoError(t, err) && credited {
				grants.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), grants.Load())
}

// A card is the same one for every customer, also behind Link. Another payment method has
// nothing that stands for one person, not even the address of an account.
func TestTrialCard(t *testing.T) {
	srv, client := planPageAccount(t)
	cardOf := func(customer string, pay func(customer string)) string {
		t.Helper()
		srv.Create("customers", stripetest.Object{"id": customer})
		pay(customer)
		sub := srv.Create("subscriptions", stripetest.Object{"object": "subscription", "customer": customer, "status": "trialing"})
		card, err := client.TrialCard(t.Context(), sub)
		require.NoError(t, err)
		return card
	}
	number := func(last4 string) func(string) {
		return func(customer string) { srv.AddCard(customer, "visa", last4, stripetest.CardWorks) }
	}
	method := func(kind string, details stripetest.Object) func(string) {
		return func(customer string) {
			id := srv.Create("payment_methods", stripetest.Object{
				"object": "payment_method", "type": kind, "customer": customer, kind: details,
			})
			srv.Update(customer, stripetest.Object{"invoice_settings": stripetest.Object{"default_payment_method": id}})
		}
	}

	visa := cardOf("cus_a", number("4242"))
	assert.Len(t, visa, 64, "a hash")
	assert.Equal(t, visa, cardOf("cus_b", number("4242")))
	assert.NotEqual(t, visa, cardOf("cus_c", number("1881")))

	assert.Equal(t, visa, cardOf("cus_d", method("card", stripetest.Object{
		"brand": "visa", "last4": "4242", "fingerprint": "visa4242", "wallet": stripetest.Object{"type": "link"},
	})))
	assert.Empty(t, cardOf("cus_e", method("link", stripetest.Object{"email": "kari@example.com"})))
	assert.Empty(t, cardOf("cus_f", method("cashapp", stripetest.Object{"buyer_id": "one"})))
	assert.Empty(t, cardOf("cus_g", method("card", stripetest.Object{"brand": "visa", "last4": "4242"})))
	assert.Empty(t, cardOf("cus_h", func(string) {}))
}

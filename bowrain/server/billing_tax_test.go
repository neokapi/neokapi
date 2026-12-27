package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
)

// addVAT turns on VAT for the server and its Stripe account.
func (w *stripeWorkspace) addVAT() {
	w.stripe.EnableTax()
	w.useStripe(billing.WithTax())
}

func newTaxWorkspace(t *testing.T) *stripeWorkspace {
	t.Helper()
	w := newStripeWorkspace(t)
	w.addVAT()
	return w
}

func (w *stripeWorkspace) saveDetails(t *testing.T, body string) (status int, answer string) {
	t.Helper()
	rec := w.call(t, http.MethodPut, "details", body)
	return rec.Code, rec.Body.String()
}

const (
	inNorway  = `{"name":"Fjord AS","address":{"line1":"Bryggen 2","postal_code":"5003","city":"Bergen","country":"NO"},"tax_number":"987 654 321 MVA"}`
	inGermany = `{"name":"Fluss GmbH","address":{"line1":"Am Kai 3","postal_code":"20457","city":"Hamburg","country":"DE"},"tax_number":"DE123456789"}`
)

// Every request to Stripe for an amount has VAT when the server adds it, and no
// request has a setting for VAT when it does not. The requests are those of
// everything the owner can do.
func TestBillingTax_EveryRequest(t *testing.T) {
	for name, addsVAT := range map[string]bool{"VAT on": true, "VAT off": false} {
		t.Run(name, func(t *testing.T) {
			w := newStripeWorkspace(t)
			if addsVAT {
				w.addVAT()
			}
			w.preview(t, "team", 2)
			sub := w.buy(t, "team", 2, stripetest.CardWorks)
			w.preview(t, "team", 3)
			read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 3)))
			read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "pro", 1)))
			w.account(t)
			w.stripe.Renew(sub, stripetest.CardWorks)
			w.halfPeriod(sub)
			answerOf(t, w.checkout(t, "team"))
			for _, body := range []string{`{"kind":"credit_pack","return_url":"https://app.test/"}`, `{"kind":"card","return_url":"https://app.test/"}`} {
				w.openForm(t, body)
			}
			answerOf(t, w.call(t, http.MethodPost, "buy-credits", `{"success_url":"https://app.test/ok"}`))
			w.stripe.Update(sub, stripetest.Object{"status": "canceled"})
			answerOf(t, w.checkout(t, "pro"))

			seen := map[string]int{}
			for _, r := range w.stripe.Requests() {
				raw, err := json.Marshal(r.Form)
				require.NoError(t, err)
				kind := amountIn(r)
				if !addsVAT || kind == "" {
					for _, setting := range []string{"tax", "customer_update", "billing_address_collection", "invoice_creation"} {
						assert.NotContains(t, string(raw), setting, "%s %s", r.Method, r.Path)
					}
					if kind == "" {
						continue
					}
				}
				seen[kind]++
				if !addsVAT {
					continue
				}
				on := stripetest.Object{"enabled": true}
				if kind == "phases" {
					for _, phase := range r.Form["phases"].([]any) {
						assert.Equal(t, on, phase.(stripetest.Object)["automatic_tax"], raw)
					}
					continue
				}
				assert.Equal(t, on, r.Form["automatic_tax"], "%s: %s", kind, raw)
				if strings.HasPrefix(kind, "checkout") {
					assert.Equal(t, on, r.Form["tax_id_collection"])
					assert.Equal(t, "required", r.Form["billing_address_collection"])
					assert.Equal(t, stripetest.Object{"address": "auto", "name": "auto"}, r.Form["customer_update"])
				}
				if kind == "checkout payment" {
					assert.Equal(t, on, r.Form["invoice_creation"])
				}
			}
			for _, kind := range []string{"checkout subscription", "checkout payment", "preview", "phases"} {
				assert.Positive(t, seen[kind], "%s: %v", kind, seen)
			}
			automatic, _ := w.stripe.Get(sub)["automatic_tax"].(stripetest.Object)
			assert.Equal(t, addsVAT, automatic["enabled"], "the changes keep the setting of the subscription")
		})
	}
}

// amountIn returns the kind of a request that makes Stripe calculate an amount,
// or "". A change of the subscription is not one: it uses the setting that the
// subscription has.
func amountIn(r stripetest.Request) string {
	switch {
	case r.Path == "/v1/checkout/sessions" && r.Form["mode"] != "setup":
		return "checkout " + r.Form["mode"].(string)
	case r.Path == "/v1/invoices/create_preview":
		return "preview"
	case strings.HasPrefix(r.Path, "/v1/subscription_schedules/") && r.Form["phases"] != nil:
		return "phases"
	}
	return ""
}

// A company in Norway pays VAT, also with a tax number. The preview has the
// amounts of the invoice.
func TestBillingTax_InNorway(t *testing.T) {
	w := newTaxWorkspace(t)
	first := w.preview(t, "team", 2)
	assert.Equal(t, &billing.ChangeTax{}, first.Tax, "the address is not known before the payment form")
	assert.Equal(t, int64(4000), first.DueNow)

	sub := w.buy(t, "team", 2, stripetest.CardWorks)
	assert.Equal(t, int64(5000), w.invoices(t)[0].Total)
	account := w.account(t)
	assert.Equal(t, int64(4000), account.Subscription.Amount, "the price is without VAT")
	assert.Equal(t, int64(5000), account.Subscription.NextPayment.Amount)
	assert.Equal(t, int64(1000), account.Subscription.NextPayment.Tax)
	assert.Equal(t, &billing.BillingDetails{
		Name: "Acme AS", TaxNumber: "123456789MVA",
		Address: billing.BillingAddress{Line1: "Storgata 1", PostalCode: "0155", City: "Oslo", Country: "NO"},
	}, account.BillingDetails)

	more := w.preview(t, "team", 4)
	assert.Equal(t, int64(8000), more.Amount)
	assert.True(t, more.Tax.Known)
	assert.Equal(t, int64(2000), more.Tax.Monthly)
	assert.Equal(t, more.DueNow, 5*more.Tax.Due, "a fifth of the total is VAT")
	assert.Zero(t, more.CreditUsed)
	read[billing.PaymentOutcome](t, w.change(t, more))
	assert.Equal(t, more.DueNow, w.invoices(t)[0].Total)
	assert.Equal(t, 4, w.account(t).Subscription.Seats)

	fewer := w.preview(t, "team", 2)
	assert.Equal(t, int64(1000), fewer.Tax.Monthly)
	assert.Zero(t, fewer.DueNow)
	read[billing.PaymentOutcome](t, w.change(t, fewer))
	next := w.account(t).Subscription.NextPayment.Amount
	assert.Equal(t, int64(5000), next)
	w.stripe.Renew(sub, stripetest.CardWorks)
	assert.Equal(t, next, w.invoices(t)[0].Total, "the planned change has VAT")

	w.stripe.Update(sub, stripetest.Object{"status": "canceled"})
	w.event(t, "evt_1", "customer.subscription.deleted", w.stripe.Get(sub))
	again := w.preview(t, "team", 2)
	assert.Equal(t, &billing.ChangeTax{Known: true, Due: 1000, Monthly: 1000}, again.Tax, "Stripe has the address")
	assert.Equal(t, int64(5000), again.DueNow)
	assert.Equal(t, "Acme AS", w.account(t).BillingDetails.Name)
}

// A customer in another country pays no VAT.
func TestBillingTax_Abroad(t *testing.T) {
	w := newTaxWorkspace(t)
	w.stripe.SetBuyer(stripetest.Buyer{Name: "Fluss GmbH", Address: stripetest.Object{"line1": "Am Kai 3", "country": "DE"}})
	w.buy(t, "pro", 1, stripetest.CardWorks)

	account := w.account(t)
	assert.Equal(t, &billing.NextPayment{At: account.Subscription.PeriodEnd, Amount: 2500}, account.Subscription.NextPayment)
	assert.False(t, account.BillingDetails.AddressNeeded, "an address without a postal code is enough")
	preview := w.preview(t, "team", 3)
	assert.Equal(t, &billing.ChangeTax{Known: true}, preview.Tax)
}

// A credit has its VAT, and pays a later change.
func TestBillingTax_Credit(t *testing.T) {
	w := newTaxWorkspace(t)
	w.stripe.AddPrice("price_pro", "pro", 5000)
	w.buy(t, "pro", 1, stripetest.CardWorks)

	team := w.preview(t, "team", 2)
	assert.Zero(t, team.DueNow)
	assert.Zero(t, team.Tax.Due)
	assert.InDelta(t, 625, team.Credit, 80)
	assert.Equal(t, int64(1000), team.Tax.Monthly)
	read[billing.PaymentOutcome](t, w.change(t, team))

	more := w.preview(t, "team", 3)
	assert.Equal(t, team.Credit, more.CreditUsed)
	assert.InDelta(t, 5*more.Tax.Due, more.DueNow+more.CreditUsed, 3)
}

// A subscription from before the server added VAT gets it at its next change.
// Without an address the owner is asked for the billing details first.
func TestBillingTax_SubscriptionWithoutVAT(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 2, stripetest.CardWorks)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 3)))
	assert.Nil(t, w.account(t).BillingDetails)
	w.addVAT()

	account := w.account(t)
	assert.Zero(t, account.Subscription.NextPayment.Tax, "the next invoice has no VAT")
	assert.Equal(t, int64(6000), account.Subscription.NextPayment.Amount)
	assert.True(t, account.BillingDetails.AddressNeeded)
	for _, seats := range []string{"2", "4"} {
		w.rejected(t, w.call(t, http.MethodPost, "preview", `{"plan":"team","seats":`+seats+`}`), http.StatusConflict, `"error":"address_needed"`)
	}
	w.rejected(t, w.checkout(t, "pro"), http.StatusConflict, `"error":"address_needed"`)
	w.rejected(t, w.call(t, http.MethodPost, "change", `{"plan":"team","seats":2}`), http.StatusConflict, `"error":"address_needed"`)
	assert.Nil(t, w.account(t).Subscription.Scheduled)

	w.stripe.Update(w.stripe.All("customers")[0]["id"].(string), stripetest.Object{"address": stripetest.Object{"country": "NO"}})
	assert.False(t, w.account(t).BillingDetails.AddressNeeded)
	preview := w.preview(t, "team", 4)
	assert.Equal(t, int64(2000), preview.Tax.Monthly)
	read[billing.PaymentOutcome](t, w.change(t, preview))
	assert.Equal(t, preview.DueNow, w.invoices(t)[0].Total)
	assert.Equal(t, true, w.stripe.Get(sub)["automatic_tax"].(stripetest.Object)["enabled"])
	assert.Equal(t, int64(10000), w.account(t).Subscription.NextPayment.Amount)
}

// The customer portal changes the subscription with the settings it has, so the
// VAT is on before the page opens.
func TestBillingTax_ChangeInThePortal(t *testing.T) {
	w := newStripeWorkspace(t)
	sub := w.buy(t, "team", 2, stripetest.CardWorks)
	w.addVAT()
	w.stripe.Update(w.stripe.All("customers")[0]["id"].(string), stripetest.Object{"address": stripetest.Object{"country": "NO"}})

	assert.Equal(t, "change", answerOf(t, w.checkout(t, "pro"))["kind"])

	assert.Equal(t, stripetest.Object{"enabled": true}, w.stripe.Get(sub)["automatic_tax"])
}

// Stripe renews a subscription without VAT when the customer has no usable
// address. The saved details turn the VAT on again, also for a planned change.
func TestBillingTax_AddressIsLost(t *testing.T) {
	w := newTaxWorkspace(t)
	sub := w.buy(t, "team", 3, stripetest.CardWorks)
	customer := w.stripe.All("customers")[0]["id"].(string)
	w.stripe.Update(customer, stripetest.Object{"address": nil})
	w.stripe.Renew(sub, stripetest.CardWorks)
	assert.Equal(t, int64(6000), w.invoices(t)[0].Total)
	account := w.account(t)
	assert.True(t, account.BillingDetails.AddressNeeded)
	assert.Equal(t, &billing.NextPayment{At: account.Subscription.PeriodEnd, Amount: 6000}, account.Subscription.NextPayment)

	status, answer := w.saveDetails(t, inNorway)
	require.Equal(t, http.StatusNoContent, status, answer)

	account = w.account(t)
	assert.Equal(t, &billing.BillingDetails{
		Name: "Fjord AS", TaxNumber: "987654321MVA",
		Address: billing.BillingAddress{Line1: "Bryggen 2", PostalCode: "5003", City: "Bergen", Country: "NO"},
	}, account.BillingDetails)
	assert.Equal(t, int64(7500), account.Subscription.NextPayment.Amount)

	w.halfPeriod(sub)
	read[billing.PaymentOutcome](t, w.change(t, w.preview(t, "team", 2)))
	w.stripe.Update(sub, stripetest.Object{"automatic_tax": stripetest.Object{"enabled": false}})
	status, answer = w.saveDetails(t, inNorway)
	require.Equal(t, http.StatusNoContent, status, answer)
	schedule := w.stripe.Get(w.stripe.Get(sub)["schedule"].(string))
	assert.Equal(t, stripetest.Object{"enabled": true}, schedule["default_settings"].(stripetest.Object)["automatic_tax"])
	assert.Equal(t, int64(5000), w.account(t).Subscription.NextPayment.Amount)
}

// The details replace those of before. Rejected ones change nothing.
func TestBillingTax_SaveDetails(t *testing.T) {
	w := newTaxWorkspace(t)
	w.buy(t, "pro", 1, stripetest.CardWorks)
	before := w.account(t).BillingDetails

	for body, reason := range map[string]string{
		strings.Replace(inNorway, "987 654 321 MVA", "987654321", 1):           "A number in this country is like 123456789MVA",
		strings.Replace(inNorway, `"NO"`, `"XX1"`, 1):                          "cannot be saved for this country",
		`{"name":"A","address":{"line1":"B","country":"US"}}`:                  "Check the country, the postal code",
		`{"name":"A","address":{"line1":"B"}}`:                                 "are required",
		`{"address":{"line1":"B","country":"NO"},"tax_number":""}`:             "are required",
		strings.Replace(inNorway, `"line1":"Bryggen 2"`, `"line1":""`, 1):      "are required",
		`{"name":"A","address":{"line1":"B","country":"NOR"}}`:                 "Check the country, the postal code",
		`{"name":"A","address":{"line1":"B","country":"DE"},"tax_number":"1"}`: "is like DE123456789",
	} {
		status, answer := w.saveDetails(t, body)
		assert.Equal(t, http.StatusBadRequest, status, answer)
		assert.Contains(t, answer, reason, body)
		assert.Equal(t, before, w.account(t).BillingDetails, body)
		assert.Len(t, w.stripe.All("tax_ids"), 1)
	}

	for range 2 {
		status, answer := w.saveDetails(t, inGermany)
		require.Equal(t, http.StatusNoContent, status, answer)
		assert.Equal(t, "DE123456789", w.account(t).BillingDetails.TaxNumber)
		assert.Len(t, w.stripe.All("tax_ids"), 1)
	}
	assert.Zero(t, w.account(t).Subscription.NextPayment.Tax, "the new address has no VAT")

	status, answer := w.saveDetails(t, `{"name":"Fluss GmbH","address":{"line1":"Am Kai 3","country":"DE"}}`)
	require.Equal(t, http.StatusNoContent, status, answer)
	assert.Empty(t, w.account(t).BillingDetails.TaxNumber)
	assert.Empty(t, w.stripe.All("tax_ids"))
}

// A workspace without a paid plan can save its details before it buys one.
func TestBillingTax_SaveDetailsBeforeTheFirstPayment(t *testing.T) {
	w := newTaxWorkspace(t)
	assert.Nil(t, w.account(t).BillingDetails)

	status, answer := w.saveDetails(t, inNorway)

	require.Equal(t, http.StatusNoContent, status, answer)
	assert.Equal(t, "Fjord AS", w.account(t).BillingDetails.Name)
	assert.Equal(t, int64(3125), w.preview(t, "pro", 1).DueNow)
}

func TestBillingTax_DetailsWithoutVAT(t *testing.T) {
	w := newStripeWorkspace(t)
	status, answer := w.saveDetails(t, inNorway)
	assert.Equal(t, http.StatusServiceUnavailable, status, answer)
	assert.Nil(t, w.preview(t, "pro", 1).Tax)
}

// The invoice of a credit pack has the VAT, and the credits are the same.
func TestBillingTax_CreditPack(t *testing.T) {
	w := newTaxWorkspace(t)
	form := w.openForm(t, `{"kind":"credit_pack","return_url":"https://app.test/billing"}`)
	require.True(t, w.stripe.Pay(form.ID, "visa", "4242", stripetest.CardWorks))
	read[billing.PaymentOutcome](t, w.finish(t, form.ID))

	assert.Equal(t, int64(625), w.invoices(t)[0].Total)
	assert.Equal(t, "paid", w.invoices(t)[0].Status)
	credits, err := w.BillingStore.CheckCredits(t.Context(), w.id)
	require.NoError(t, err)
	assert.Equal(t, int64(billing.CreditPackCredits), credits)
}

// The page has the flag for its texts, and the smallest number of seats.
func TestBillingTax_Plans(t *testing.T) {
	w := newStripeWorkspace(t)
	for _, addsVAT := range []bool{false, true} {
		if addsVAT {
			w.addVAT()
		}
		plans := answerOf(t, w.call(t, http.MethodGet, "plans", ""))
		assert.Equal(t, addsVAT, plans["adds_vat"])
		for _, p := range plans["plans"].([]any) {
			plan := p.(map[string]any)
			if plan["per_seat"] == true {
				assert.InDelta(t, billing.MinSeats, plan["min_seats"], 0)
			} else {
				assert.Nil(t, plan["min_seats"])
			}
		}
	}
}

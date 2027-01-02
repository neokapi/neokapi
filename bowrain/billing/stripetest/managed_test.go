package stripetest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// session opens a Checkout session for a plan in the page, with changed fields. An
// empty value removes a field. It returns the answer of the server.
func session(t *testing.T, s *Server, change url.Values) (int, string) {
	t.Helper()
	form := url.Values{
		"managed_payments[enabled]": {"true"},
		"mode":                      {"subscription"},
		"ui_mode":                   {"embedded_page"},
		"return_url":                {"https://app.example/billing"},
		"customer":                  {s.Create("customers", Object{"object": "customer"})},
		"line_items[0][price]":      {"price_team"},
		"line_items[0][quantity]":   {"1"},
	}
	for field, value := range change {
		form[field] = value
		if value[0] == "" {
			form.Del(field)
		}
	}
	res, err := http.PostForm(s.URL+"/v1/checkout/sessions", form)
	require.NoError(t, err)
	defer res.Body.Close()
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	return res.StatusCode, body.Error.Message
}

func newAccount(t *testing.T) *Server {
	t.Helper()
	s := New()
	t.Cleanup(s.Close)
	s.AddPrice("price_team", "team", 2000)
	return s
}

func TestSession_WithStripeAsTheSeller(t *testing.T) {
	s := newAccount(t)
	for name, change := range map[string]url.Values{
		"a plan in the page":        nil,
		"a credit pack in the page": {"mode": {"payment"}},
		"on Stripe's page": {
			"ui_mode": {""}, "return_url": {""}, "success_url": {"https://app.example/ok"}, "cancel_url": {"https://app.example/no"},
		},
		"without a way back": {"return_url": {""}, "redirect_on_completion": {"never"}},
		"with the tax and the address": {
			"automatic_tax[enabled]": {"true"}, "tax_id_collection[enabled]": {"true"}, "customer_update[address]": {"auto"}, "customer_update[name]": {"auto"},
			"billing_address_collection": {"required"}, "consent_collection[promotions]": {"auto"},
		},
		"with the look of the page":     {"locale": {"nb"}, "branding_settings[background_color]": {"#0f1117"}},
		"a credit pack with an invoice": {"mode": {"payment"}, "invoice_creation[enabled]": {"true"}},
		"the values of Stripe":          {"wallet_options[link][display]": {"auto"}, "adaptive_pricing[enabled]": {"true"}},
		"a card without a seller":       {"managed_payments[enabled]": {""}, "mode": {"setup"}, "allowed_payment_method_types[0]": {"card"}},
		"a card in the page's own form": {"managed_payments[enabled]": {""}, "mode": {"setup"}, "allowed_payment_method_types[0]": {"card"}, "ui_mode": {"elements"}},
	} {
		status, message := session(t, s, change)
		assert.Equal(t, http.StatusOK, status, "%s: %s", name, message)
	}
}

// The account takes no session that Stripe rejects as the seller, so a test of the
// server fails for the same request.
func TestSession_RejectsWhatTheSellerSets(t *testing.T) {
	s := newAccount(t)
	s.Create("prices", Object{"id": "price_untaxed", "product": s.Create("products", Object{"active": true})})
	for _, r := range refusedInSession {
		status, message := session(t, s, url.Values{r.param: {"x"}})
		assert.Equal(t, http.StatusBadRequest, status, r.param)
		assert.NotEmpty(t, message, r.param)
	}
	// The texts are those of Stripe's sandbox.
	for name, tc := range map[string]struct {
		change url.Values
		want   string
	}{
		"without a seller":           {url.Values{"managed_payments[enabled]": {""}}, "nobody adds the VAT"},
		"a form of its own":          {url.Values{"ui_mode": {"form"}}, "Invalid ui_mode: form. "},
		"fields of its own":          {url.Values{"ui_mode": {"elements"}}, "Invalid ui_mode: elements. Managed Payments currently only supports ui_mode: hosted_page and ui_mode: embedded_page."},
		"a card without a payment":   {url.Values{"mode": {"setup"}}, "Invalid mode: setup. Managed Payments currently only supports mode: subscription or mode: payment."},
		"a card of any kind":         {url.Values{"managed_payments[enabled]": {""}, "mode": {"setup"}}, "Missing required param: currency."},
		"a list of payment methods":  {url.Values{"payment_method_types[0]": {"card"}}, "The `payment_method_types` parameter is no longer supported"},
		"settings of the invoice":    {url.Values{"subscription_data[invoice_settings][issuer][type]": {"self"}}, "You cannot use subscription_data.invoice_settings with Managed Payments."},
		"a text of its own":          {url.Values{"custom_text[submit][message]": {"Hi"}}, "You cannot use custom_text with Managed Payments."},
		"an address for parcels":     {url.Values{"shipping_address_collection[allowed_countries][0]": {"NO"}}, "Unsupported parameter: shipping_address_collection. You cannot use shipping parameters with Managed Payments."},
		"a share for the platform":   {url.Values{"subscription_data[application_fee_percent]": {"1"}}, "Unsupported parameter: subscription_data.application_fee_percent. Managed Payments cannot be used with Connect."},
		"a form without Link":        {url.Values{"wallet_options[link][display]": {"never"}}, "wallet_options[link][display] must be set to `auto` when Managed Payments is enabled."},
		"a price in one currency":    {url.Values{"adaptive_pricing[enabled]": {"false"}}, "adaptive_pricing[enabled] must be `true` when Managed Payments is enabled."},
		"a product without tax code": {url.Values{"line_items[0][price]": {"price_untaxed"}}, "Invalid line_items[0]: the product tax code is missing."},
		"another address in the end": {url.Values{"success_url": {"https://app.example/ok"}}, "`success_url` is not supported with `ui_mode: embedded_page`."},
		"no address in the end":      {url.Values{"return_url": {""}}, "Please specify `return_url` or disable redirects"},
	} {
		status, message := session(t, s, tc.change)
		assert.Equal(t, http.StatusBadRequest, status, name)
		assert.Contains(t, message, tc.want, name)
	}
}

func TestSession_RejectsAnotherLookForFields(t *testing.T) {
	s := newAccount(t)
	for _, param := range refusedInFields {
		status, message := session(t, s, url.Values{
			"managed_payments[enabled]": {""}, "mode": {"setup"}, "allowed_payment_method_types[0]": {"card"}, "ui_mode": {"elements"},
			param: {"x"},
		})
		assert.Equal(t, http.StatusBadRequest, status, param)
		assert.Contains(t, message, "`"+param+"` is not supported", param)
	}
}

// The card of a subscription of which Stripe is the seller pays until it is
// detached from the customer. Another default card of the customer changes nothing
// before that.
func TestSubscription_CardThatPays(t *testing.T) {
	s := newAccount(t)
	customer := s.Create("customers", Object{"object": "customer"})
	old := s.AddCard(customer, "visa", "4242", CardWorks)
	id := s.Create("subscriptions", Object{"object": "subscription", "customer": customer, "default_payment_method": old})
	paysWith := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.cardOf(s.objects[id])
	}
	post := func(path string, form url.Values) int {
		res, err := http.PostForm(s.URL+"/v1/"+path, form)
		require.NoError(t, err)
		defer res.Body.Close()
		return res.StatusCode
	}

	next := s.AddCard(customer, "mastercard", "4444", CardWorks)
	assert.Equal(t, old, paysWith())
	for _, card := range []string{next, ""} {
		assert.Equal(t, http.StatusBadRequest, post("subscriptions/"+id, url.Values{"default_payment_method": {card}}), "the seller sets the card")
	}

	assert.Equal(t, http.StatusOK, post("payment_methods/"+old+"/detach", nil))
	assert.Equal(t, next, paysWith())
	assert.Equal(t, old, s.Get(id)["default_payment_method"], "the subscription still has the id of the detached card")
	assert.Equal(t, http.StatusBadRequest, post("payment_methods/"+old+"/detach", nil))
}

// The texts are those of Stripe's sandbox.
func TestMissingObject(t *testing.T) {
	s := newAccount(t)
	for path, want := range map[string]string{
		"customers/cus_nope":                  "No such customer: 'cus_nope'",
		"subscriptions/sub_nope":              "No such subscription: 'sub_nope'",
		"payment_methods/pm_nope":             "No such PaymentMethod: 'pm_nope'",
		"payment_intents/pi_nope":             "No such payment_intent: 'pi_nope'",
		"setup_intents/seti_nope":             "No such setupintent: 'seti_nope'",
		"checkout/sessions/cs_test_nope":      "No such checkout.session: cs_test_nope",
		"billing_portal/configurations/bpc_x": "No such configuration: 'bpc_x'",
	} {
		res, err := http.Get(s.URL + "/v1/" + path)
		require.NoError(t, err)
		var body struct {
			Error struct{ Code, Message string }
		}
		require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
		require.NoError(t, res.Body.Close())
		assert.Equal(t, http.StatusNotFound, res.StatusCode, path)
		assert.Equal(t, "resource_missing", body.Error.Code, path)
		assert.Equal(t, want, body.Error.Message)
	}
}

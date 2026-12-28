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
			"automatic_tax[enabled]": {"true"}, "tax_id_collection[enabled]": {"true"}, "customer_update[address]": {"auto"},
			"billing_address_collection": {"required"}, "consent_collection[promotions]": {"auto"}, "locale": {"nb"},
		},
		"a credit pack with an invoice": {"mode": {"payment"}, "invoice_creation[enabled]": {"true"}},
		"the values of Stripe":          {"wallet_options[link][display]": {"auto"}, "adaptive_pricing[enabled]": {"true"}},
		"a card without a seller":       {"managed_payments[enabled]": {""}, "mode": {"setup"}, "allowed_payment_method_types[0]": {"card"}},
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
	for _, param := range refusedInSession {
		status, message := session(t, s, url.Values{param: {"x"}})
		assert.Equal(t, http.StatusBadRequest, status, param)
		assert.Equal(t, "You cannot use "+param+" with Managed Payments.", message)
	}
	for name, change := range map[string]url.Values{
		"without a seller":           {"managed_payments[enabled]": {""}},
		"a form of its own":          {"ui_mode": {"form"}},
		"fields of its own":          {"ui_mode": {"elements"}},
		"a card without a payment":   {"mode": {"setup"}},
		"a card of any kind":         {"managed_payments[enabled]": {""}, "mode": {"setup"}},
		"a list of payment methods":  {"payment_method_types[0]": {"card"}},
		"a form without Link":        {"wallet_options[link][display]": {"never"}},
		"a price in one currency":    {"adaptive_pricing[enabled]": {"false"}},
		"a product without tax code": {"line_items[0][price]": {"price_untaxed"}},
		"another address in the end": {"success_url": {"https://app.example/ok"}},
		"no address in the end":      {"return_url": {""}},
	} {
		status, message := session(t, s, change)
		assert.Equal(t, http.StatusBadRequest, status, name)
		assert.NotEmpty(t, message, name)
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

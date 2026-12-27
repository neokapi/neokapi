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
	} {
		status, message := session(t, s, change)
		assert.Equal(t, http.StatusOK, status, "%s: %s", name, message)
	}
}

// The account takes no session that Stripe rejects as the seller, so a test of the
// server fails for the same request.
func TestSession_RejectsWhatTheSellerSets(t *testing.T) {
	s := newAccount(t)
	for _, param := range refusedInSession {
		status, message := session(t, s, url.Values{param: {"x"}})
		assert.Equal(t, http.StatusBadRequest, status, param)
		assert.Contains(t, message, "`"+param+"`")
	}
	for name, change := range map[string]url.Values{
		"without a seller":           {"managed_payments[enabled]": {""}},
		"a form of its own":          {"ui_mode": {"form"}},
		"fields of its own":          {"ui_mode": {"elements"}},
		"a card without a payment":   {"mode": {"setup"}},
		"another address in the end": {"success_url": {"https://app.example/ok"}},
		"no address in the end":      {"return_url": {""}},
	} {
		status, message := session(t, s, change)
		assert.Equal(t, http.StatusBadRequest, status, name)
		assert.NotEmpty(t, message, name)
	}
}

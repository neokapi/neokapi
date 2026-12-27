package stripetest

import (
	"net/http"
	"strings"
)

// This file has what Stripe does as the seller (Managed Payments): it takes some
// settings of a Checkout session out of the hands of the account, and adds the
// VAT for the address that the person enters in the payment form.

// refusedInSession has the parameters of a Checkout session that Stripe rejects
// when it is the seller. The list is from
// https://docs.stripe.com/payments/managed-payments/update-checkout.
var refusedInSession = []string{
	"adaptive_pricing",
	"automatic_tax",
	"tax_id_collection",
	"payment_method_configuration",
	"payment_method_types",
	"customer_update[name]",
	"customer_update[address]",
	"shipping_address_collection",
	"shipping_options",
	"custom_text[submit][message]",
	"invoice_creation",
	"subscription_data[default_tax_rates]",
	"subscription_data[application_fee_percent]",
	"subscription_data[on_behalf_of]",
	"subscription_data[transfer_data]",
	"subscription_data[invoice_settings]",
	"excluded_payment_method_types",
	"payment_intent_data[shipping]",
	"payment_intent_data[application_fee_amount]",
	"payment_intent_data[on_behalf_of]",
	"payment_intent_data[transfer_data]",
	"payment_intent_data[transfer_group]",
	"payment_intent_data[statement_descriptor]",
	"payment_intent_data[statement_descriptor_suffix]",
	"payment_intent_data[receipt_email]",
	// These two limit the payment methods as well.
	"allowed_payment_method_types",
	"wallet_options",
}

// SetVAT sets the VAT in percent for the address that the next payment forms get.
// Without it the person is in a country without VAT.
func (s *Server) SetVAT(percent int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vat = percent
}

// checkSession rejects a Checkout session that Stripe rejects as the seller, and
// one in which it is not the seller: nobody would then add the VAT.
func (s *Server) checkSession(form Object) *Failure {
	managed, _ := form["managed_payments"].(Object)
	if managed["enabled"] != true {
		return invalid("the session has no managed_payments[enabled], so nobody adds the VAT")
	}
	if mode := form["mode"]; mode != "subscription" && mode != "payment" {
		return invalid("Managed Payments is not supported in `" + str(mode) + "` mode.")
	}
	if ui := form["ui_mode"]; ui != nil && ui != "embedded_page" && ui != "hosted_page" {
		return invalid("Managed Payments is not supported with `ui_mode: " + str(ui) + "`.")
	}
	for _, param := range refusedInSession {
		if has(form, param) {
			return &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Param: param, Message: "You cannot use `" + param + "` with Managed Payments."}
		}
	}
	if form["ui_mode"] != "embedded_page" {
		return nil
	}
	if form["success_url"] != nil || form["cancel_url"] != nil {
		return invalid("`success_url` and `cancel_url` cannot be used with `ui_mode: embedded_page`. Use `return_url` instead.")
	}
	if form["return_url"] == nil && form["redirect_on_completion"] != "never" {
		return invalid("You must provide a `return_url` with `ui_mode: embedded_page`.")
	}
	return nil
}

// has reports whether a form has a field, such as a[b][c].
func has(form Object, field string) bool {
	path := strings.FieldsFunc(field, func(r rune) bool { return r == '[' || r == ']' })
	for _, p := range path[:len(path)-1] {
		next, ok := form[p].(Object)
		if !ok {
			return false
		}
		form = next
	}
	return form[path[len(path)-1]] != nil
}

// managedOnly rejects a setting that Stripe controls as the seller, in a request
// to change a subscription or a schedule.
func managedOnly(form Object) *Failure {
	for _, param := range []string{"automatic_tax", "default_payment_method", "default_tax_rates", "payment_settings"} {
		if form[param] != nil {
			return invalid("You cannot update `" + param + "` on a subscription with Managed Payments.")
		}
	}
	return nil
}

// withVAT returns the fields of an invoice for an amount without VAT.
func withVAT(amount, percent int64) Object {
	tax := share(amount, percent, 100)
	taxes := []any{}
	if percent > 0 {
		taxes = append(taxes, Object{"amount": tax, "tax_behavior": "exclusive", "taxable_amount": amount, "type": "tax_rate_details"})
	}
	return Object{
		"total": amount + tax, "total_excluding_tax": amount, "total_taxes": taxes,
		"automatic_tax": Object{"enabled": true, "status": "complete", "liability": Object{"type": "stripe"}},
	}
}

// share returns part/whole of an amount, rounded. The amount can be negative.
func share(amount, part, whole int64) int64 {
	if amount < 0 {
		return -share(-amount, part, whole)
	}
	return (amount*part + whole/2) / whole
}

// vatOf returns the VAT in percent for the invoices of a subscription.
func vatOf(sub Object) int64 { return whole(sub["test_vat"]) }

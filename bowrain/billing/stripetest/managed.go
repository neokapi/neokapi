package stripetest

import (
	"fmt"
	"strings"
)

// This file has what Stripe does as the seller (Managed Payments): it takes some
// settings of a Checkout session out of the hands of the account, and adds the
// VAT for the address that the person enters in the payment form.

const (
	docsUnsupported = "https://docs.stripe.com/payments/managed-payments/update-checkout#remove-unsupported-parameters"
	docsTaxCode     = "https://docs.stripe.com/payments/managed-payments/eligibility#product-tax-code-requirements"
)

// refusedInSession has the parameters of a Checkout session that Stripe rejects
// when it is the seller. The list is from
// https://docs.stripe.com/payments/managed-payments/update-checkout, without the
// parameters that the API accepts, such as automatic_tax and tax_id_collection.
var refusedInSession = []string{
	"allowed_payment_method_types",
	"excluded_payment_method_types",
	"payment_method_configuration",
	"customer_update[name]",
	"shipping_address_collection",
	"shipping_options",
	"custom_text[submit][message]",
	"subscription_data[default_tax_rates]",
	"subscription_data[application_fee_percent]",
	"subscription_data[on_behalf_of]",
	"subscription_data[transfer_data]",
	"subscription_data[invoice_settings]",
	"payment_intent_data[shipping]",
	"payment_intent_data[application_fee_amount]",
	"payment_intent_data[on_behalf_of]",
	"payment_intent_data[transfer_data]",
	"payment_intent_data[transfer_group]",
	"payment_intent_data[statement_descriptor]",
	"payment_intent_data[statement_descriptor_suffix]",
	"payment_intent_data[receipt_email]",
}

// fixedInSession has the parameters that Stripe accepts as the seller with one
// value only.
var fixedInSession = map[string]any{
	"wallet_options[link][display]": "auto",
	"adaptive_pricing[enabled]":     true,
}

// SetVAT sets the VAT in percent for the address that the next payment forms get.
// Without it the person is in a country without VAT.
func (s *Server) SetVAT(percent int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vat = percent
}

// checkSession rejects a Checkout session that Stripe rejects, and a payment of
// which it is not the seller: nobody would then add the VAT.
func (s *Server) checkSession(form Object) *Failure {
	if form["payment_method_types"] != nil {
		return refusedParam("payment_method_types", "The `payment_method_types` parameter is no longer supported when creating a Checkout Session.")
	}
	mode := str(form["mode"])
	managed, _ := form["managed_payments"].(Object)
	switch {
	case managed["enabled"] == true:
		if f := s.checkManaged(form, mode); f != nil {
			return f
		}
	case mode != "setup":
		return invalid("the session has no managed_payments[enabled], so nobody adds the VAT")
	case form["currency"] == nil && form["allowed_payment_method_types"] == nil:
		return refusedParam("currency", "a session in setup mode needs a currency or allowed_payment_method_types")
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

// checkManaged rejects what Stripe rejects in a session of which it is the seller.
func (s *Server) checkManaged(form Object, mode string) *Failure {
	if mode != "subscription" && mode != "payment" {
		return refusedParam("mode", "Invalid mode: "+mode+". Managed Payments currently only supports mode: subscription or mode: payment.")
	}
	if ui := form["ui_mode"]; ui != nil && ui != "embedded_page" && ui != "hosted_page" {
		return refusedParam("ui_mode", "Invalid ui_mode: "+str(ui)+". Managed Payments currently only supports ui_mode: hosted_page and ui_mode: embedded_page.")
	}
	for _, param := range refusedInSession {
		if fieldOf(form, param) != nil {
			return refusedParam(param, "You cannot use "+param+" with Managed Payments.")
		}
	}
	for param, only := range fixedInSession {
		if value := fieldOf(form, param); value != nil && value != only {
			return refusedParam(param, fmt.Sprintf("%s must be `%v` when Managed Payments is enabled. Omit this parameter or pass %s=%v. See %s for more details.", param, only, param, only, docsUnsupported))
		}
	}
	lines, _ := form["line_items"].([]any)
	for i, line := range lines {
		if s.taxCode(line.(Object)["price"]) == "" {
			return refusedParam(fmt.Sprintf("line_items[%d]", i), fmt.Sprintf("Invalid line_items[%d]: the product tax code is missing. Set the product's tax_code field to an eligible product tax code. See %s for more details.", i, docsTaxCode))
		}
	}
	return nil
}

func refusedParam(param, message string) *Failure {
	f := invalid(message)
	f.Param = param
	return f
}

// taxCode returns the tax code of the product of a price.
func (s *Server) taxCode(priceID any) string {
	price := s.objects[str(priceID)]
	return str(s.objects[str(price["product"])]["tax_code"])
}

// fieldOf returns the value of a field of a form, such as a[b][c], or nil.
func fieldOf(form Object, field string) any {
	path := strings.FieldsFunc(field, func(r rune) bool { return r == '[' || r == ']' })
	for _, p := range path[:len(path)-1] {
		next, ok := form[p].(Object)
		if !ok {
			return nil
		}
		form = next
	}
	return form[path[len(path)-1]]
}

// managedOnly rejects a setting that Stripe controls as the seller, in a request
// to change a subscription or a schedule. An empty value, which clears a field, is
// rejected too.
func managedOnly(form Object) *Failure {
	for _, param := range []string{"automatic_tax", "default_payment_method", "default_tax_rates", "payment_settings"} {
		if form[param] != nil {
			return refusedParam(param, param+" cannot be updated for Subscriptions created by Checkout Sessions with Managed Payments enabled.")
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
		"issuer":        Object{"type": "stripe"},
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

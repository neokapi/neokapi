package stripetest

import (
	"fmt"
	"net/http"
	"strings"
)

// This file has what Stripe does as the seller (Managed Payments): it takes some
// settings of a Checkout session out of the hands of the account, and adds the
// VAT for the address that the person enters in the payment form.

const (
	docsUnsupported = "https://docs.stripe.com/payments/managed-payments/update-checkout#remove-unsupported-parameters"
	docsTaxCode     = "https://docs.stripe.com/payments/managed-payments/eligibility#product-tax-code-requirements"
)

// The texts below are those of Stripe's sandbox with version 2026-12-16.endive.
const (
	notWithManaged  = "You cannot use %s with Managed Payments."
	notWithShipping = "Unsupported parameter: %s. You cannot use shipping parameters with Managed Payments."
	notWithConnect  = "Unsupported parameter: %s. Managed Payments cannot be used with Connect."
	receiptIsSent   = "Unsupported parameter: %s. A receipt is always sent to the customer’s email address when Managed Payments is enabled."
)

// refusedInSession has the parameters of a Checkout session that Stripe rejects
// when it is the seller, with the text for each. The list is from
// https://docs.stripe.com/payments/managed-payments/update-checkout, without the
// parameters that the API accepts, such as automatic_tax, tax_id_collection and
// customer_update.
var refusedInSession = []struct{ param, message string }{
	{"allowed_payment_method_types", notWithManaged},
	{"excluded_payment_method_types", notWithManaged},
	{"payment_method_configuration", notWithManaged},
	{"custom_text", notWithManaged},
	{"shipping_address_collection", notWithShipping},
	{"shipping_options", notWithShipping},
	{"subscription_data[default_tax_rates]", notWithManaged},
	{"subscription_data[invoice_settings]", notWithManaged},
	{"subscription_data[application_fee_percent]", notWithConnect},
	{"subscription_data[on_behalf_of]", notWithConnect},
	{"subscription_data[transfer_data]", notWithConnect},
	{"payment_intent_data[statement_descriptor]", notWithManaged},
	{"payment_intent_data[statement_descriptor_suffix]", notWithManaged},
	{"payment_intent_data[shipping]", notWithShipping},
	{"payment_intent_data[application_fee_amount]", notWithConnect},
	{"payment_intent_data[on_behalf_of]", notWithConnect},
	{"payment_intent_data[transfer_data]", notWithConnect},
	{"payment_intent_data[transfer_group]", notWithConnect},
	{"payment_intent_data[receipt_email]", receiptIsSent},
}

// fixedInSession has the parameters that Stripe accepts as the seller with one
// value only, and the words before that value.
var fixedInSession = []struct {
	param, must string
	only        any
}{
	{"wallet_options[link][display]", "must be set to", "auto"},
	{"adaptive_pricing[enabled]", "must be", true},
}

// refusedInFields has the parameters of a Checkout session that Stripe does not allow
// with ui_mode elements, from
// https://docs.stripe.com/api/checkout/sessions/create. The text for them follows the one
// for embedded_page, and is not read from the sandbox.
var refusedInFields = []string{
	"after_expiration", "branding_settings", "cancel_url", "custom_fields", "custom_text",
	"optional_items", "origin_context", "submit_type", "success_url",
}

// SetVAT sets the VAT in percent for the address that the next payment forms get.
// Without it the person is in a country without VAT.
func (s *Server) SetVAT(percent int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vat = percent
}

// SetCountry sets the country of the address that the next payment forms get. Without it
// the purchases have no address.
func (s *Server) SetCountry(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.country = code
}

// setAddress keeps the address of a completed payment form at the customer. The invoices
// of the customer get it from there.
func (s *Server) setAddress(sess Object) {
	if s.country == "" {
		return
	}
	address := Object{"country": s.country}
	sess["customer_details"] = Object{"address": address}
	s.objects[str(sess["customer"])]["address"] = address
}

// checkSession rejects a Checkout session that Stripe rejects, and a payment of
// which it is not the seller: nobody would then add the VAT.
func (s *Server) checkSession(form Object) *Failure {
	if form["payment_method_types"] != nil {
		f := invalid("The `payment_method_types` parameter is no longer supported when creating a Checkout Session. To limit this session to specific payment methods (for example, card only), use `allowed_payment_method_types`.")
		f.Param = "payment_method_types"
		return f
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
		return &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "parameter_missing", Param: "currency", Message: "Missing required param: currency."}
	}
	switch form["ui_mode"] {
	case "embedded_page":
	case "elements":
		for _, param := range refusedInFields {
			if form[param] != nil {
				return invalid("`" + param + "` is not supported with `ui_mode: elements`.")
			}
		}
		return nil
	default:
		return nil
	}
	for _, param := range []string{"success_url", "cancel_url"} {
		if form[param] != nil {
			return invalid("`" + param + "` is not supported with `ui_mode: embedded_page`.")
		}
	}
	if form["return_url"] == nil && form["redirect_on_completion"] != "never" {
		return invalid("Sessions with `ui_mode: embedded_page` utilize redirects and require a `return_url`. Please specify `return_url` or disable redirects by passing `redirect_on_completion: never`.")
	}
	return nil
}

// checkManaged rejects what Stripe rejects in a session of which it is the seller.
func (s *Server) checkManaged(form Object, mode string) *Failure {
	if mode != "subscription" && mode != "payment" {
		return invalid("Invalid mode: " + mode + ". Managed Payments currently only supports mode: subscription or mode: payment.")
	}
	if ui := form["ui_mode"]; ui != nil && ui != "embedded_page" && ui != "hosted_page" {
		return invalid("Invalid ui_mode: " + str(ui) + ". Managed Payments currently only supports ui_mode: hosted_page and ui_mode: embedded_page.")
	}
	for _, r := range refusedInSession {
		if fieldOf(form, r.param) != nil {
			return invalid(fmt.Sprintf(r.message, strings.NewReplacer("[", ".", "]", "").Replace(r.param)))
		}
	}
	for _, f := range fixedInSession {
		if value := fieldOf(form, f.param); value != nil && value != f.only {
			return invalid(fmt.Sprintf("%s %s `%v` when Managed Payments is enabled. Omit this parameter or pass %s=%v. See %s for more details.", f.param, f.must, f.only, f.param, f.only, docsUnsupported))
		}
	}
	lines, _ := form["line_items"].([]any)
	for i, line := range lines {
		if s.taxCode(line.(Object)["price"]) == "" {
			return invalid(fmt.Sprintf("Invalid line_items[%d]: the product tax code is missing. Set the product's tax_code field to an eligible product tax code. See %s for more details.", i, docsTaxCode))
		}
	}
	return nil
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
	if form["automatic_tax"] != nil && fieldOf(form, "automatic_tax[enabled]") != true {
		return invalid("Managed Payments handles taxes for you. automatic_tax[enabled] must be true when Managed Payments is enabled. Omit this parameter or pass automatic_tax[enabled]=true. See " + docsUnsupported + " for more details.")
	}
	for _, param := range []string{"default_payment_method", "default_tax_rates", "payment_settings"} {
		if form[param] != nil {
			what := param
			if param == "default_tax_rates" {
				what = "Unsupported parameter: default_tax_rates. Tax parameters"
			}
			return invalid(what + " cannot be updated for Subscriptions created by Checkout Sessions with Managed Payments enabled.")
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

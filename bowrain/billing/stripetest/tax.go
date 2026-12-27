package stripetest

import (
	"net/http"
	"regexp"
	"slices"
)

// This file has what Stripe Tax does for an account that is registered for VAT in
// Norway and nowhere else: customers in Norway pay VAT, and others pay none.

// VATPercent is the rate for a customer in Norway on this server.
const VATPercent = 25

// EnableTax activates Stripe Tax. From then on the server rejects a request for
// an amount without a setting for VAT. Stripe itself would accept it and leave
// the VAT out, which no test would notice.
func (s *Server) EnableTax() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tax = true
	s.buyer = Buyer{Name: "Acme AS", TaxNumber: "123456789MVA", Address: Object{"line1": "Storgata 1", "postal_code": "0155", "city": "Oslo", "country": "NO"}}
}

// Buyer is what a person enters in a payment form that asks for the company.
type Buyer struct {
	Name      string
	TaxNumber string
	Address   Object
}

// SetBuyer sets what the next payment forms get. EnableTax sets a company in
// Norway.
func (s *Server) SetBuyer(b Buyer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buyer = b
}

// percentFor returns the rate for a customer. known is false without a usable
// address.
func (s *Server) percentFor(customerID string) (percent int64, known bool) {
	address, _ := s.objects[customerID]["address"].(Object)
	switch country := str(address["country"]); {
	case len(country) != 2, country == "US" && str(address["postal_code"]) == "":
		return 0, false
	case country == "NO":
		return VATPercent, true
	}
	return 0, true
}

// vat returns the VAT for an amount, which can be negative.
func vat(amount, percent int64) int64 {
	if amount < 0 {
		return -vat(-amount, percent)
	}
	return (amount*percent + 50) / 100
}

var (
	taxInactive     = Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "stripe_tax_inactive", Message: "Stripe Tax has not been activated on your account."}
	locationInvalid = Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "customer_tax_location_invalid", Message: "The customer's location isn't recognized. Set a valid customer address in order to automatically calculate tax."}
	taxIDInvalid    = Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "tax_id_invalid", Message: "Invalid value for the tax ID."}
)

func enabled(o Object) bool {
	setting, _ := o["automatic_tax"].(Object)
	return setting["enabled"] == true
}

// taxSetting checks the setting for VAT of a request for an amount.
func (s *Server) taxSetting(form Object) *Failure {
	if s.tax && form["automatic_tax"] == nil {
		return invalid("the request has no automatic_tax, so the amount would have no VAT")
	}
	if !s.tax && enabled(form) {
		return &taxInactive
	}
	return nil
}

// checkSession rejects a Checkout session whose settings for VAT are missing or
// do not fit together.
func (s *Server) checkSession(form Object) *Failure {
	if form["mode"] == "setup" {
		if form["automatic_tax"] != nil || form["tax_id_collection"] != nil {
			return invalid("a session in setup mode has no automatic_tax and no tax_id_collection")
		}
		return nil
	}
	if f := s.taxSetting(form); f != nil {
		return f
	}
	update, _ := form["customer_update"].(Object)
	if collection, _ := form["tax_id_collection"].(Object); collection["enabled"] == true && update["name"] != "auto" {
		return invalid("Tax ID collection requires updating business name on the customer. To enable tax ID collection for an existing customer, please set `customer_update[name]` to `auto`.")
	}
	if _, known := s.percentFor(str(form["customer"])); enabled(form) && !known && update["address"] != "auto" {
		return &locationInvalid
	}
	return nil
}

// saveBuyer saves what a person entered in a payment form.
func (s *Server) saveBuyer(sess Object) {
	customer := s.objects[str(sess["customer"])]
	update, _ := sess["customer_update"].(Object)
	if update["address"] == "auto" {
		customer["address"] = clone(s.buyer.Address)
	}
	if update["name"] == "auto" {
		customer["name"] = s.buyer.Name
	}
	if collection, _ := sess["tax_id_collection"].(Object); collection["enabled"] == true && s.buyer.TaxNumber != "" && len(s.taxNumbers(str(customer["id"]))) == 0 {
		s.create("tax_ids", Object{"object": "tax_id", "customer": customer["id"], "type": "no_vat", "value": s.buyer.TaxNumber})
	}
}

// taxed returns the fields of an invoice for an amount without VAT.
func (s *Server) taxed(customerID string, amount int64, withTax bool) Object {
	out := Object{"total": amount, "total_excluding_tax": amount, "total_taxes": []any{}, "automatic_tax": Object{"enabled": withTax, "status": nil}}
	if !withTax {
		return out
	}
	percent, _ := s.percentFor(customerID)
	tax := vat(amount, percent)
	out["total"] = amount + tax
	out["total_taxes"] = []any{Object{"amount": tax, "tax_behavior": "exclusive", "taxable_amount": amount, "type": "tax_rate_details"}}
	out["automatic_tax"] = Object{"enabled": true, "status": "complete"}
	return out
}

// taxOfCustomer is the field tax of a customer.
func (s *Server) taxOfCustomer(id string) Object {
	switch percent, known := s.percentFor(id); {
	case !known:
		return Object{"automatic_tax": "unrecognized_location"}
	case percent == 0:
		return Object{"automatic_tax": "not_collecting"}
	}
	return Object{"automatic_tax": "supported"}
}

// taxNumbers returns the tax numbers of a customer.
func (s *Server) taxNumbers(customerID string) []any {
	out := []any{}
	for _, id := range slices.Backward(s.kinds["tax_ids"]) {
		if o := s.objects[id]; o != nil && o["customer"] == customerID {
			out = append(out, o)
		}
	}
	return out
}

// taxNumberForms has the form of the values that the tests use.
var taxNumberForms = map[string]*regexp.Regexp{
	"no_vat": regexp.MustCompile(`^\d{9}MVA$`),
	"eu_vat": regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{6,13}$`),
}

// changeTaxNumbers serves customers/{id}/tax_ids and customers/{id}/tax_ids/{id}.
func (s *Server) changeTaxNumbers(method, customerID, id string, form Object) (Object, *Failure) {
	if s.objects[customerID] == nil {
		return nil, missing(customerID)
	}
	switch method {
	case http.MethodPost:
		want := taxNumberForms[str(form["type"])]
		if want == nil {
			return nil, invalid("the type " + str(form["type"]) + " has no answer here")
		}
		if !want.MatchString(str(form["value"])) {
			return nil, &taxIDInvalid
		}
		return s.create("tax_ids", Object{"object": "tax_id", "customer": customerID, "type": form["type"], "value": form["value"]}), nil
	case http.MethodDelete:
		if s.objects[id] == nil {
			return nil, missing(id)
		}
		delete(s.objects, id)
		return Object{"id": id, "object": "tax_id", "deleted": true}, nil
	}
	return nil, invalid(method + " of a tax number has no answer here")
}

// changeCustomer serves POST customers/{id}.
func (s *Server) changeCustomer(customer, form Object) (Object, *Failure) {
	setting, _ := form["tax"].(Object)
	delete(form, "tax")
	delete(form, "expand")
	before := clone(customer)
	merge(customer, form)
	if _, known := s.percentFor(str(customer["id"])); setting["validate_location"] == "immediately" && !known {
		s.objects[str(customer["id"])] = before
		return nil, &locationInvalid
	}
	return customer, nil
}

// taxSubscription sets the VAT of a subscription.
func (s *Server) taxSubscription(sub, form Object) *Failure {
	if form["automatic_tax"] == nil {
		return nil
	}
	if form["payment_behavior"] == "pending_if_incomplete" {
		return invalid("When payment_behavior is set to pending_if_incomplete, you cannot pass `automatic_tax`.")
	}
	if f := s.taxSetting(form); f != nil {
		return f
	}
	if _, known := s.percentFor(str(sub["customer"])); enabled(form) && !known {
		return &locationInvalid
	}
	return nil
}

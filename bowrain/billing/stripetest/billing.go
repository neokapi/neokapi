package stripetest

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// This file has what Stripe does with a subscription and its payments: a
// proration, a change that waits for its payment, a schedule, and a payment
// form. The amounts follow Stripe's rules for a monthly price without discounts.

// CardResult is what a payment with a card does.
type CardResult string

const (
	// CardWorks pays.
	CardWorks CardResult = ""
	// CardDeclined is a card whose bank declines each payment.
	CardDeclined CardResult = "declined"
	// CardConfirm is a card whose bank asks for a confirmation of each payment.
	CardConfirm CardResult = "confirm"
)

// AddPrice creates a monthly price of a plan, or with an empty plan a one-time
// price.
func (s *Server) AddPrice(id, plan string, amount int) {
	price := Object{"id": id, "object": "price", "active": true, "unit_amount": amount, "currency": "usd", "type": "one_time", "tax_behavior": "exclusive"}
	if plan != "" {
		price["metadata"] = Object{"bowrain_plan": plan}
		price["type"], price["recurring"] = "recurring", Object{"interval": "month", "interval_count": 1}
	}
	s.Create("prices", price)
}

// AddCard creates a card of a customer and makes it the default for the
// customer's invoices.
func (s *Server) AddCard(customerID, brand, last4 string, result CardResult) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	card := s.addCard(customerID, brand, last4, result)
	s.objects[customerID]["invoice_settings"] = Object{"default_payment_method": card}
	return card
}

func (s *Server) addCard(customerID, brand, last4 string, result CardResult) string {
	return s.create("payment_methods", Object{
		"object": "payment_method", "type": "card", "customer": customerID, "test_result": string(result),
		"card": Object{"brand": brand, "last4": last4, "exp_month": 4, "exp_year": 2030},
	})["id"].(string)
}

// Pay completes a payment form or page as a person does who enters a card. A
// declined card leaves the session open, and Pay returns false.
func (s *Server) Pay(sessionID, brand, last4 string, result CardResult) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.objects[sessionID]
	if sess["status"] != "open" {
		panic("the checkout session is " + str(sess["status"]))
	}
	if result == CardDeclined {
		return false
	}
	customer := str(sess["customer"])
	if enabled(sess) {
		s.saveBuyer(sess)
	}
	card := s.addCard(customer, brand, last4, result)
	switch sess["mode"] {
	case "setup":
		sess["setup_intent"] = s.create("setup_intents", Object{
			"object": "setup_intent", "status": "succeeded", "customer": customer, "payment_method": card,
		})["id"]
		sess["payment_status"] = "no_payment_required"
	case "payment":
		sess["payment_status"] = "paid"
		amounts := s.taxed(customer, s.lineTotal(sess), enabled(sess))
		sess["amount_total"] = amounts["total"]
		if creation, _ := sess["invoice_creation"].(Object); creation["enabled"] == true {
			inv := s.newInvoice(customer, amounts, whole(amounts["total"]), "manual")
			inv["status"], inv["amount_paid"], inv["amount_remaining"] = "paid", inv["amount_due"], int64(0)
			sess["invoice"] = inv["id"]
		}
	case "subscription":
		line := sess["line_items"].([]any)[0].(Object)
		metadata := Object{}
		if data, ok := sess["subscription_data"].(Object); ok {
			metadata, _ = data["metadata"].(Object)
		}
		now := s.now()
		sub := s.create("subscriptions", Object{
			"object": "subscription", "customer": customer, "status": "active", "metadata": metadata,
			"default_payment_method": card,
			"automatic_tax":          Object{"enabled": enabled(sess)},
			"items": Object{"object": "list", "data": []any{Object{
				"id": "si_" + sessionID, "object": "subscription_item", "quantity": whole(line["quantity"]),
				"price":                Object{"id": line["price"], "object": "price"},
				"current_period_start": now.Unix(), "current_period_end": now.AddDate(0, 1, 0).Unix(),
			}}},
		})
		inv := s.invoice(sub, s.lineTotal(sess), "subscription_create")
		s.paid(inv)
		sess["subscription"], sess["payment_status"] = sub["id"], "paid"
	}
	sess["status"] = "complete"
	return true
}

func (s *Server) lineTotal(sess Object) int64 {
	line := sess["line_items"].([]any)[0].(Object)
	return s.amount(line["price"]) * whole(line["quantity"])
}

// Confirm completes the payment that waits for the confirmation of a bank, by
// the client secret of its intent. A refused confirmation leaves it unpaid.
func (s *Server) Confirm(clientSecret string, accepted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent := s.objects[strings.TrimSuffix(clientSecret, "_secret_test")]
	if !accepted {
		intent["status"] = "requires_payment_method"
		intent["last_payment_error"] = Object{"type": "card_error", "message": "We are unable to authenticate your payment method."}
		return
	}
	intent["status"] = "succeeded"
	s.paid(s.objects[str(intent["invoice"])])
}

// Renew ends the period of a subscription: a schedule starts its next phase, a
// cancellation ends the subscription, and otherwise the next period is billed.
func (s *Server) Renew(subscriptionID string, result CardResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.objects[subscriptionID]
	item := firstItem(sub)
	if sub["cancel_at_period_end"] == true {
		sub["status"] = "canceled"
		return
	}
	start := time.Unix(whole(item["current_period_end"]), 0)
	if sched := s.objects[str(sub["schedule"])]; sched != nil {
		s.nextPhase(sub, sched, start)
	}
	item["current_period_start"], item["current_period_end"] = start.Unix(), start.AddDate(0, 1, 0).Unix()
	if _, known := s.percentFor(str(sub["customer"])); enabled(sub) && !known {
		sub["automatic_tax"] = Object{"enabled": false, "disabled_reason": "requires_location_inputs"}
	}
	inv := s.invoice(sub, s.monthly(sub), "subscription_cycle")
	if card := s.objects[s.cardOf(sub)]; card != nil {
		card["test_result"] = string(result)
	}
	if s.attempt(sub, inv) != nil || inv["status"] != "paid" {
		sub["status"] = "past_due"
	}
}

func (s *Server) nextPhase(sub, sched Object, start time.Time) {
	phases := sched["phases"].([]any)
	for _, p := range phases {
		phase := p.(Object)
		if whole(phase["start_date"]) != start.Unix() {
			continue
		}
		want := phase["items"].([]any)[0].(Object)
		item := firstItem(sub)
		item["price"], item["quantity"] = Object{"id": want["price"], "object": "price"}, whole(want["quantity"])
		sched["current_phase"] = Object{"start_date": phase["start_date"], "end_date": phase["end_date"]}
		settings := sched["default_settings"].(Object)
		sub["default_payment_method"], sub["automatic_tax"] = settings["default_payment_method"], settings["automatic_tax"]
		if phase["automatic_tax"] != nil {
			sub["automatic_tax"] = phase["automatic_tax"]
		}
		return
	}
	if len(phases) > 0 {
		sched["status"], sub["schedule"] = "released", nil
	}
}

func firstItem(sub Object) Object {
	return sub["items"].(Object)["data"].([]any)[0].(Object)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func whole(v any) int64 {
	switch v := v.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}

func priceID(v any) string {
	if o, ok := v.(Object); ok {
		return str(o["id"])
	}
	return str(v)
}

func (s *Server) amount(price any) int64 {
	return whole(s.objects[priceID(price)]["unit_amount"])
}

func (s *Server) monthly(sub Object) int64 {
	item := firstItem(sub)
	return s.amount(item["price"]) * whole(item["quantity"])
}

// cardOf returns the payment method that pays the invoices of a subscription.
func (s *Server) cardOf(sub Object) string {
	if card := str(sub["default_payment_method"]); card != "" {
		return card
	}
	settings, _ := s.objects[str(sub["customer"])]["invoice_settings"].(Object)
	return str(settings["default_payment_method"])
}

// invoice creates an open invoice of a subscription for an amount without VAT, and
// makes it the latest. A credit of the customer pays a part of it.
func (s *Server) invoice(sub Object, amount int64, reason string) Object {
	customer := s.objects[str(sub["customer"])]
	amounts := s.taxed(str(sub["customer"]), amount, enabled(sub))
	balance := whole(customer["balance"]) + whole(amounts["total"])
	customer["balance"] = min(balance, 0)
	inv := s.newInvoice(str(sub["customer"]), amounts, max(balance, 0), reason)
	inv["parent"] = Object{"type": "subscription_details", "subscription_details": Object{"subscription": sub["id"], "metadata": sub["metadata"]}}
	sub["latest_invoice"] = inv["id"]
	return inv
}

// newInvoice creates an open invoice with the amounts of taxed.
func (s *Server) newInvoice(customerID string, amounts Object, due int64, reason string) Object {
	inv := s.create("invoices", Object{
		"object": "invoice", "customer": customerID, "status": "open", "billing_reason": reason,
		"amount_due": due, "amount_remaining": due, "amount_paid": 0, "currency": "usd",
	})
	maps.Copy(inv, amounts)
	id := str(inv["id"])
	inv["number"] = "TEST-" + strings.TrimPrefix(id, "in_test")
	inv["invoice_pdf"] = "https://pay.stripe.com/invoice/" + id + "/pdf"
	inv["hosted_invoice_url"] = "https://invoice.stripe.com/i/" + id
	return inv
}

// attempt pays an invoice with the card of its subscription.
func (s *Server) attempt(sub, inv Object) *Failure {
	if whole(inv["amount_due"]) == 0 {
		s.paid(inv)
		return nil
	}
	card := s.objects[s.cardOf(sub)]
	if card == nil {
		return invalid("This customer has no attached payment source or default payment method.")
	}
	intent := s.objects[str(inv["test_intent"])]
	if intent == nil {
		intent = s.create("payment_intents", Object{"object": "payment_intent", "invoice": inv["id"], "amount": inv["amount_due"], "currency": "usd"})
		id := str(intent["id"])
		intent["client_secret"] = id + "_secret_test"
		inv["test_intent"] = id
		inv["payments"] = Object{"object": "list", "data": []any{Object{
			"object": "invoice_payment", "is_default": true, "status": "open",
			"payment": Object{"type": "payment_intent", "payment_intent": id},
		}}}
	}
	switch CardResult(str(card["test_result"])) {
	case CardDeclined:
		intent["status"] = "requires_payment_method"
		intent["last_payment_error"] = Object{"type": "card_error", "code": "card_declined", "message": "Your card was declined."}
		return &Failure{Status: http.StatusPaymentRequired, Type: "card_error", Code: "card_declined", Decline: "generic_decline", Message: "Your card was declined."}
	case CardConfirm:
		intent["status"] = "requires_action"
		return &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "invoice_payment_intent_requires_action", Message: "This payment requires additional user action before it can be completed successfully."}
	}
	intent["status"] = "succeeded"
	s.paid(inv)
	return nil
}

// paid marks an invoice as paid, applies the change that waited for it, and
// ends the failure of its subscription.
func (s *Server) paid(inv Object) {
	inv["status"], inv["amount_paid"], inv["amount_remaining"] = "paid", inv["amount_due"], int64(0)
	sub := s.objects[str(inv["parent"].(Object)["subscription_details"].(Object)["subscription"])]
	if sub == nil || sub["latest_invoice"] != inv["id"] {
		return
	}
	if pending, ok := sub["pending_update"].(Object); ok {
		want := pending["subscription_items"].([]any)[0].(Object)
		item := firstItem(sub)
		item["price"], item["quantity"] = want["price"], want["quantity"]
		sub["pending_update"] = nil
	}
	if sub["status"] == "past_due" || sub["status"] == "unpaid" {
		sub["status"] = "active"
	}
}

// proration returns the amount without VAT of the invoice for a change of the first item.
func (s *Server) proration(sub, want Object, at int64) int64 {
	item := firstItem(sub)
	start, end := whole(item["current_period_start"]), whole(item["current_period_end"])
	share := func(amount int64) int64 {
		return (amount*(end-at) + (end-start)/2) / (end - start)
	}
	before := s.amount(item["price"]) * whole(item["quantity"])
	after := s.amount(wantedPrice(item, want)) * wantedQuantity(item, want)
	return share(after) - share(before)
}

// outsidePeriod returns the failure for a proration date that is not in the
// current period of a subscription.
func outsidePeriod(sub Object, at int64) *Failure {
	item := firstItem(sub)
	if at < whole(item["current_period_start"]) || at > whole(item["current_period_end"]) {
		return invalid("the proration date is outside the current period")
	}
	return nil
}

func wantedPrice(item, want Object) string {
	if id := priceID(want["price"]); id != "" {
		return id
	}
	return priceID(item["price"])
}

func wantedQuantity(item, want Object) int64 {
	if want["quantity"] != nil {
		return whole(want["quantity"])
	}
	return whole(item["quantity"])
}

// preview serves invoices/create_preview.
func (s *Server) preview(form Object) (Object, *Failure) {
	if f := s.taxSetting(form); f != nil {
		return nil, f
	}
	sub := s.objects[str(form["subscription"])]
	total := int64(0)
	switch details, _ := form["subscription_details"].(Object); {
	case form["customer"] != nil:
		// The first invoice of a new subscription.
		customer := str(form["customer"])
		if s.objects[customer] == nil {
			return nil, &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "resource_missing", Param: "customer", Message: "No such customer: '" + customer + "'"}
		}
		if _, known := s.percentFor(customer); enabled(form) && !known {
			return Object{"object": "invoice", "currency": "usd", "automatic_tax": Object{"enabled": true, "status": "requires_location_inputs"}}, nil
		}
		item := details["items"].([]any)[0].(Object)
		return s.previewed(customer, s.amount(item["price"])*whole(item["quantity"]), enabled(form)), nil
	case form["schedule"] != nil:
		sched := s.objects[str(form["schedule"])]
		if sched == nil {
			return nil, missing(str(form["schedule"]))
		}
		sub = s.objects[str(sched["subscription"])]
		total = s.monthly(sub)
		for _, p := range sched["phases"].([]any) {
			phase := p.(Object)
			if whole(phase["start_date"]) == whole(firstItem(sub)["current_period_end"]) {
				item := phase["items"].([]any)[0].(Object)
				total = s.amount(item["price"]) * whole(item["quantity"])
			}
		}
	case sub == nil:
		return nil, missing(str(form["subscription"]))
	case details != nil:
		if details["proration_behavior"] != "always_invoice" {
			return nil, invalid("only a preview with proration_behavior=always_invoice has an answer here")
		}
		if f := outsidePeriod(sub, whole(details["proration_date"])); f != nil {
			return nil, f
		}
		total = s.proration(sub, details["items"].([]any)[0].(Object), whole(details["proration_date"]))
	case sub["cancel_at_period_end"] == true:
		return nil, &Failure{Status: http.StatusNotFound, Type: "invalid_request_error", Code: "invoice_upcoming_none", Message: "No upcoming invoices for customer"}
	default:
		total = s.monthly(sub)
	}
	if _, known := s.percentFor(str(sub["customer"])); enabled(form) && !known {
		return nil, &locationInvalid
	}
	return s.previewed(str(sub["customer"]), total, enabled(form)), nil
}

// previewed returns the invoice of a preview, for an amount without VAT.
func (s *Server) previewed(customerID string, amount int64, withTax bool) Object {
	inv := s.taxed(customerID, amount, withTax)
	balance := whole(s.objects[customerID]["balance"])
	inv["object"], inv["currency"], inv["amount_due"] = "invoice", "usd", max(whole(inv["total"])+balance, 0)
	return inv
}

// changeSubscription serves POST subscriptions/{id}.
func (s *Server) changeSubscription(sub, form Object) (Object, *Failure) {
	form = maps.Clone(form)
	if f := s.taxSubscription(sub, form); f != nil {
		return nil, f
	}
	items, hasItems := form["items"].([]any)
	if hasItems && s.tax && !enabled(sub) {
		return nil, invalid("the subscription has no automatic_tax, so the change would have no VAT")
	}
	at := whole(form["proration_date"])
	behavior, payment := form["proration_behavior"], form["payment_behavior"]
	for _, field := range []string{"items", "expand", "proration_date", "proration_behavior", "payment_behavior"} {
		delete(form, field)
	}
	if hasItems {
		item := firstItem(sub)
		want := items[0].(Object)
		if want["id"] != item["id"] {
			return nil, invalid("the subscription has no item " + str(want["id"]))
		}
		if behavior != "always_invoice" || payment != "pending_if_incomplete" {
			return nil, invalid("only a change with always_invoice and pending_if_incomplete has an answer here")
		}
		if f := outsidePeriod(sub, at); f != nil {
			return nil, f
		}
		total := s.proration(sub, want, at)
		change := Object{"id": item["id"], "object": "subscription_item", "price": Object{"id": wantedPrice(item, want), "object": "price"}, "quantity": wantedQuantity(item, want)}
		sub["pending_update"] = Object{"expires_at": s.now().Add(23 * time.Hour).Unix(), "subscription_items": []any{change}}
		inv := s.invoice(sub, total, "subscription_update")
		if f := s.attempt(sub, inv); f != nil && f.Code == "" {
			sub["pending_update"] = nil
			return nil, f
		}
	}
	for k, v := range form {
		if v == "" {
			v = nil
		}
		sub[k] = v
	}
	return sub, nil
}

// act serves a request for an action on an object, such as invoices/{id}/pay.
func (s *Server) act(kind, action string, o Object) (Object, *Failure) {
	switch kind + "/" + action {
	case "checkout/sessions/expire":
		if o["status"] != "open" {
			return nil, invalid("Only Checkout Sessions with a status in [\"open\"] can be expired.")
		}
		o["status"] = "expired"
		return o, nil
	case "invoices/pay":
		if o["status"] != "open" {
			return nil, invalid("Invoice is already " + str(o["status"]))
		}
		sub := s.objects[str(o["parent"].(Object)["subscription_details"].(Object)["subscription"])]
		if f := s.attempt(sub, o); f != nil {
			return nil, f
		}
		return o, nil
	case "invoices/void":
		if o["status"] != "open" {
			return nil, invalid("You can only void an open invoice.")
		}
		o["status"] = "void"
		sub := s.objects[str(o["parent"].(Object)["subscription_details"].(Object)["subscription"])]
		if sub != nil && sub["latest_invoice"] == o["id"] {
			sub["pending_update"] = nil
		}
		return o, nil
	case "subscription_schedules/release":
		if sub := s.objects[str(o["subscription"])]; sub != nil {
			sub["schedule"] = nil
		}
		o["released_subscription"], o["subscription"], o["status"] = o["subscription"], nil, "released"
		return o, nil
	}
	return nil, invalid(kind + "/" + action + " has no answer here")
}

// createSchedule serves POST subscription_schedules with from_subscription.
func (s *Server) createSchedule(form Object) (Object, *Failure) {
	sub := s.objects[str(form["from_subscription"])]
	if sub == nil {
		return nil, missing(str(form["from_subscription"]))
	}
	if s.objects[str(sub["schedule"])] != nil {
		return nil, invalid("You cannot migrate a subscription that is already attached to a schedule")
	}
	item := firstItem(sub)
	sched := s.create("subscription_schedules", Object{
		"object": "subscription_schedule", "customer": sub["customer"], "subscription": sub["id"], "status": "active", "end_behavior": "release",
		"current_phase":    Object{"start_date": item["current_period_start"], "end_date": item["current_period_end"]},
		"default_settings": Object{"default_payment_method": sub["default_payment_method"], "automatic_tax": sub["automatic_tax"]},
		"phases": []any{Object{
			"start_date": item["current_period_start"], "end_date": item["current_period_end"],
			"items": []any{Object{"price": priceID(item["price"]), "quantity": item["quantity"]}},
		}},
	})
	sub["schedule"] = sched["id"]
	return sched, nil
}

// changeSchedule serves POST subscription_schedules/{id}.
func (s *Server) changeSchedule(sched, form Object) (Object, *Failure) {
	if settings, ok := form["default_settings"].(Object); ok {
		maps.Copy(sched["default_settings"].(Object), settings)
	}
	phases, _ := form["phases"].([]any)
	if len(phases) == 0 {
		return sched, nil
	}
	at := int64(0)
	for _, p := range phases {
		phase := p.(Object)
		if f := s.taxSetting(phase); f != nil {
			return nil, f
		}
		if phase["start_date"] == nil {
			phase["start_date"] = at
		}
		if d, ok := phase["duration"].(Object); ok {
			phase["end_date"] = time.Unix(whole(phase["start_date"]), 0).AddDate(0, int(whole(d["interval_count"])), 0).Unix()
			delete(phase, "duration")
		}
		if phase["end_date"] == nil {
			return nil, invalid("a phase needs an end_date or a duration")
		}
		at = whole(phase["end_date"])
	}
	sched["phases"], sched["end_behavior"] = phases, form["end_behavior"]
	return sched, nil
}

// withPrices returns a copy of an object in which each price is complete.
func (s *Server) withPrices(v any) any {
	switch v := v.(type) {
	case Object:
		out := make(Object, len(v))
		for k, field := range v {
			if p, ok := field.(Object); ok && k == "price" {
				if full := s.objects[str(p["id"])]; full != nil {
					out[k] = full
					continue
				}
			}
			out[k] = s.withPrices(field)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = s.withPrices(item)
		}
		return out
	}
	return v
}

// expand replaces the id at a path such as latest_invoice.payments with its
// object. o is a copy.
func (s *Server) expand(o any, path []string) {
	switch o := o.(type) {
	case []any:
		for _, item := range o {
			s.expand(item, path)
		}
	case Object:
		field := path[0]
		switch field {
		case "tax":
			o[field] = s.taxOfCustomer(str(o["id"]))
		case "tax_ids":
			o[field] = Object{"object": "list", "data": s.taxNumbers(str(o["id"]))}
		}
		if id, ok := o[field].(string); ok && s.objects[id] != nil {
			o[field] = s.withPrices(clone(s.objects[id]))
		}
		if len(path) > 1 {
			s.expand(o[field], path[1:])
		}
	}
}

func (s *Server) expanded(o Object, form Object) Object {
	out := s.withPrices(clone(o)).(Object)
	paths, _ := form["expand"].([]any)
	for _, p := range slices.Sorted(eachString(paths)) {
		s.expand(out, strings.Split(p, "."))
	}
	return out
}

func eachString(list []any) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for _, v := range list {
			if s, ok := v.(string); ok && !yield(s) {
				return
			}
		}
	}
}

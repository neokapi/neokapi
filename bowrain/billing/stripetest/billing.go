package stripetest

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// This file has what Stripe does with a subscription and its payments: another price, a
// change that waits for its payment, a schedule, and a payment form. The amounts follow
// Stripe's rules for a monthly price without discounts.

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

// AddPrice creates a monthly price of a plan, or with an empty plan the one-time price of
// a credit pack, and its product. They have the lookup keys of cmd/stripe-provision, and
// as at Stripe, a new price takes the key over from the one before.
func (s *Server) AddPrice(id, plan string, amount int) {
	product := s.Create("products", Object{"object": "product", "active": true, "tax_code": "txcd_10103001"})
	price := Object{"id": id, "object": "price", "active": true, "unit_amount": amount, "currency": "usd", "type": "one_time", "tax_behavior": "exclusive", "product": product, "lookup_key": "bowrain_credits_1m"}
	if plan != "" {
		price["lookup_key"] = "bowrain_" + plan + "_monthly"
		price["metadata"] = Object{"bowrain_plan": plan}
		price["type"], price["recurring"] = "recurring", Object{"interval": "month", "interval_count": 1}
	}
	for _, before := range s.All("prices") {
		if before["lookup_key"] == price["lookup_key"] {
			s.Update(before["id"].(string), Object{"lookup_key": nil})
		}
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
		"card": Object{
			"brand": brand, "last4": last4, "exp_month": 4, "exp_year": 2030, "fingerprint": brand + last4,
		},
	})["id"].(string)
}

// Pay completes a payment form or page as a person does who enters a card. A declined
// card leaves the session open, and Pay returns false. So does a card that the form
// stores after a confirmation of its bank: Confirm completes that session.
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
	card := s.addCard(customer, brand, last4, result)
	switch sess["mode"] {
	case "setup":
		intent := s.create("setup_intents", Object{
			"object": "setup_intent", "status": "succeeded", "customer": customer, "payment_method": card, "test_session": sessionID,
		})
		intent["client_secret"] = str(intent["id"]) + "_secret_test"
		sess["setup_intent"] = intent["id"]
		sess["payment_status"] = "no_payment_required"
		if result == CardConfirm {
			// The customer gets the card when the bank has the confirmation.
			intent["status"], s.objects[card]["customer"] = "requires_action", nil
			return false
		}
	case "payment":
		s.setAddress(sess)
		sess["payment_status"] = "paid"
		amounts := withVAT(s.lineTotal(sess), s.vat)
		sess["amount_total"] = amounts["total"]
		inv := s.newInvoice(customer, amounts, whole(amounts["total"]), "manual")
		inv["status"], inv["amount_paid"], inv["amount_remaining"] = "paid", inv["amount_due"], int64(0)
		sess["invoice"], sess["currency"] = inv["id"], "usd"
		intent := s.intentOf(inv)
		intent["status"], sess["payment_intent"] = "succeeded", intent["id"]
	case "subscription":
		s.setAddress(sess)
		line := sess["line_items"].([]any)[0].(Object)
		metadata, trialDays := Object{}, int64(0)
		if data, ok := sess["subscription_data"].(Object); ok {
			metadata, _ = data["metadata"].(Object)
			trialDays = whole(data["trial_period_days"])
		}
		now := s.startOf(customer)
		sub := s.create("subscriptions", Object{
			"object": "subscription", "customer": customer, "status": "active", "metadata": metadata, "currency": "usd",
			"default_payment_method": card, "test_vat": s.vat,
			"billing_cycle_anchor": now.Unix(),
			"managed_payments":     Object{"enabled": true},
			"automatic_tax":        Object{"enabled": true, "liability": Object{"type": "stripe"}},
			"items": Object{"object": "list", "data": []any{Object{
				"id": "si_" + sessionID, "object": "subscription_item", "quantity": whole(line["quantity"]),
				"price":                Object{"id": line["price"], "object": "price"},
				"current_period_start": now.Unix(), "current_period_end": MonthAfter(now, now).Unix(),
			}}},
		})
		total := s.lineTotal(sess)
		if trialDays > 0 {
			// The period is the trial, and the months count from its end.
			end := now.AddDate(0, 0, int(trialDays)).Unix()
			sub["status"], sub["trial_start"], sub["trial_end"], sub["billing_cycle_anchor"] = "trialing", now.Unix(), end, end
			firstItem(sub)["current_period_end"] = end
			total = 0
		}
		inv := s.invoice(sub, total, "subscription_create", s.fullLines(sub))
		if total > 0 {
			s.intentOf(inv)["status"] = "succeeded"
		}
		s.paid(inv)
		sess["subscription"], sess["payment_status"] = sub["id"], "paid"
		if trialDays > 0 {
			sess["payment_status"] = "no_payment_required"
		}
	}
	sess["status"] = "complete"
	return true
}

// startOf returns the start of a new subscription. A test pays twice in one second,
// and a person doesn't, so each subscription of a customer starts in a second of its own.
func (s *Server) startOf(customer string) time.Time {
	now := s.now()
	for _, id := range s.kinds["subscriptions"] {
		sub := s.objects[id]
		if sub["customer"] == customer && whole(sub["billing_cycle_anchor"]) == now.Unix() {
			now = now.Add(time.Second)
		}
	}
	return now
}

func (s *Server) lineTotal(sess Object) int64 {
	line := sess["line_items"].([]any)[0].(Object)
	return s.amount(line["price"]) * whole(line["quantity"])
}

// Confirm completes the payment or the new card that waits for the confirmation of a
// bank, by the client secret of its intent. A refused confirmation leaves the payment
// unpaid, or the form for the card open.
func (s *Server) Confirm(clientSecret string, accepted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent := s.objects[strings.TrimSuffix(clientSecret, "_secret_test")]
	failure := "last_payment_error"
	if intent["object"] == "setup_intent" {
		failure = "last_setup_error"
	}
	if !accepted {
		intent["status"] = "requires_payment_method"
		intent[failure] = Object{"type": "card_error", "message": "We are unable to authenticate your payment method."}
		return
	}
	intent["status"] = "succeeded"
	if sess := s.objects[str(intent["test_session"])]; sess != nil {
		s.objects[str(intent["payment_method"])]["customer"] = intent["customer"]
		sess["status"] = "complete"
		return
	}
	s.paid(s.objects[str(intent["invoice"])])
}

// Renew ends the period of a subscription, or its trial: a schedule starts its next phase,
// a cancellation ends the subscription, and otherwise the next period is billed.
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
	anchor := start
	if at := whole(sub["billing_cycle_anchor"]); at != 0 {
		anchor = time.Unix(at, 0)
	}
	if sub["status"] == "trialing" {
		sub["status"] = "active"
	}
	if sched := s.objects[str(sub["schedule"])]; sched != nil {
		s.nextPhase(sub, sched, start)
	}
	item["current_period_start"], item["current_period_end"] = start.Unix(), MonthAfter(start, anchor).Unix()
	inv := s.invoice(sub, s.monthly(sub), "subscription_cycle", s.fullLines(sub))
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
		return
	}
	if len(phases) > 0 {
		sched["status"], sub["schedule"] = "released", nil
	}
}

// MonthAfter returns the end of a period that starts at a renewal. A subscription renews
// on the day of the month of its anchor, and on the last day of a month that is too short.
func MonthAfter(start, anchor time.Time) time.Time {
	start = start.UTC()
	first := start.AddDate(0, 0, 1-start.Day()).AddDate(0, 1, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(anchor.UTC().Day(), last)-1)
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

// cardOf returns the payment method that pays the invoices of a subscription: its
// own while the customer has it, and otherwise the default of the customer.
func (s *Server) cardOf(sub Object) string {
	if card := str(sub["default_payment_method"]); str(s.objects[card]["customer"]) != "" {
		return card
	}
	settings, _ := s.objects[str(sub["customer"])]["invoice_settings"].(Object)
	return str(settings["default_payment_method"])
}

// invoice creates an open invoice of a subscription for an amount without VAT, and
// makes it the latest. A credit of the customer pays a part of it.
func (s *Server) invoice(sub Object, amount int64, reason string, lines []any) Object {
	customer := s.objects[str(sub["customer"])]
	amounts := withVAT(amount, vatOf(sub))
	balance := whole(customer["balance"]) + whole(amounts["total"])
	customer["balance"] = min(balance, 0)
	inv := s.newInvoice(str(sub["customer"]), amounts, max(balance, 0), reason)
	inv["parent"] = Object{"type": "subscription_details", "subscription_details": Object{"subscription": sub["id"], "metadata": sub["metadata"]}}
	inv["lines"] = Object{"object": "list", "data": lines}
	sub["latest_invoice"] = inv["id"]
	return inv
}

// line returns a line of an invoice of a subscription.
func line(sub Object, amount, quantity, start, end int64) Object {
	return Object{
		"object": "line_item", "amount": amount, "currency": "usd", "quantity": quantity,
		"period": Object{"start": start, "end": end},
		"parent": Object{"type": "subscription_item_details", "subscription_item_details": Object{
			"subscription": sub["id"], "subscription_item": firstItem(sub)["id"], "proration": false,
		}},
	}
}

// fullLines returns the line for a whole period of a subscription. A trial has one too,
// without an amount.
func (s *Server) fullLines(sub Object) []any {
	item := firstItem(sub)
	amount := s.monthly(sub)
	if sub["status"] == "trialing" {
		amount = 0
	}
	return []any{line(sub, amount, whole(item["quantity"]), whole(item["current_period_start"]), whole(item["current_period_end"]))}
}

// newInvoice creates an open invoice with the amounts of withVAT.
func (s *Server) newInvoice(customerID string, amounts Object, due int64, reason string) Object {
	inv := s.create("invoices", Object{
		"object": "invoice", "customer": customerID, "status": "open", "billing_reason": reason,
		"amount_due": due, "amount_remaining": due, "amount_paid": 0, "currency": "usd",
		"customer_address": s.objects[customerID]["address"],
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
	intent := s.intentOf(inv)
	switch CardResult(str(card["test_result"])) {
	case CardDeclined:
		intent["status"] = "requires_payment_method"
		intent["last_payment_error"] = Object{"type": "card_error", "code": "card_declined", "message": "Your card was declined."}
		return &Failure{Status: http.StatusPaymentRequired, Type: "card_error", Code: "card_declined", Decline: "generic_decline", Message: "Your card was declined."}
	case CardConfirm:
		intent["status"] = "requires_action"
		return &Failure{Status: http.StatusPaymentRequired, Type: "card_error", Code: "invoice_payment_intent_requires_action", Message: "The invoice payment requires additional action. Retrieve the invoice's PaymentIntent, then use `client_secret` and `next_action` to complete it: https://stripe.com/docs/billing/subscriptions/overview#requires-action"}
	}
	intent["status"] = "succeeded"
	s.paid(inv)
	return nil
}

// intentOf returns the payment of an invoice, and creates it the first time.
func (s *Server) intentOf(inv Object) Object {
	if intent := s.objects[str(inv["test_intent"])]; intent != nil {
		return intent
	}
	intent := s.create("payment_intents", Object{"object": "payment_intent", "invoice": inv["id"], "amount": inv["amount_due"], "currency": "usd"})
	id := str(intent["id"])
	intent["client_secret"] = id + "_secret_test"
	inv["test_intent"] = id
	inv["payments"] = Object{"object": "list", "data": []any{Object{
		"object": "invoice_payment", "is_default": true, "status": "open", "amount_paid": int64(0),
		"payment": Object{"type": "payment_intent", "payment_intent": id},
	}}}
	return intent
}

// invoicePayments serves GET invoice_payments for one payment, with the invoice in it.
func (s *Server) invoicePayments(form Object) Object {
	payment, _ := form["payment"].(Object)
	data := []any{}
	if intent := s.objects[str(payment["payment_intent"])]; intent != nil {
		data = append(data, Object{
			"object": "invoice_payment", "status": "paid", "invoice": s.objects[str(intent["invoice"])], "payment": payment,
		})
	}
	return Object{"object": "list", "data": data, "has_more": false, "url": "/v1/invoice_payments"}
}

// refund serves POST refunds. Without an amount, Stripe pays back what is left of the
// payment.
func (s *Server) refund(form Object) (Object, *Failure) {
	id := str(form["payment_intent"])
	intent := s.objects[id]
	if intent == nil {
		return nil, missing("payment_intents", id)
	}
	if intent["status"] != "succeeded" {
		return nil, invalid("This PaymentIntent (" + id + ") does not have a successful charge to refund.")
	}
	left := whole(intent["amount"])
	for _, r := range s.kinds["refunds"] {
		if s.objects[r]["payment_intent"] == id {
			left -= whole(s.objects[r]["amount"])
		}
	}
	amount := left
	if form["amount"] != nil {
		amount = whole(form["amount"])
	}
	if left == 0 {
		return nil, &Failure{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: "charge_already_refunded", Message: "Charge ch_" + id + " has already been refunded."}
	}
	if amount <= 0 || amount > left {
		return nil, invalid("the refund is not from 1 to the rest of the payment")
	}
	return s.create("refunds", Object{
		"object": "refund", "payment_intent": id, "amount": amount, "currency": "usd", "status": "succeeded",
		"reason": form["reason"], "metadata": form["metadata"],
	}), nil
}

// subscriptionOf returns the subscription of an invoice, or nil.
func subscriptionOf(inv Object) any {
	parent, _ := inv["parent"].(Object)
	details, _ := parent["subscription_details"].(Object)
	return details["subscription"]
}

// paid marks an invoice as paid, applies the change that waited for it, and ends the
// failure of its subscription.
func (s *Server) paid(inv Object) {
	inv["status"], inv["amount_paid"], inv["amount_remaining"] = "paid", inv["amount_due"], int64(0)
	inv["status_transitions"] = Object{"paid_at": s.now().Unix()}
	if payments, ok := inv["payments"].(Object); ok {
		payment := payments["data"].([]any)[0].(Object)
		payment["status"], payment["amount_paid"] = "paid", inv["amount_paid"]
	}
	sub := s.objects[str(inv["parent"].(Object)["subscription_details"].(Object)["subscription"])]
	if sub == nil || sub["latest_invoice"] != inv["id"] {
		return
	}
	if pending, ok := sub["pending_update"].(Object); ok {
		s.startPlan(sub, pending["subscription_items"].([]any)[0].(Object)["price"], whole(pending["billing_cycle_anchor"]))
		sub["pending_update"] = nil
	}
	if sub["status"] == "past_due" || sub["status"] == "unpaid" {
		sub["status"] = "active"
	}
}

// startPlan gives a subscription another price, and a new month that starts at a time.
func (s *Server) startPlan(sub Object, price any, at int64) {
	item, now := firstItem(sub), time.Unix(at, 0)
	item["price"] = Object{"id": priceID(price), "object": "price"}
	item["current_period_start"], item["current_period_end"] = at, MonthAfter(now, now).Unix()
	sub["billing_cycle_anchor"] = at
}

// changeLines returns the amount without VAT, and the lines, of the invoice for another
// price that starts a new month: the unused time of the present period, and the month.
func (s *Server) changeLines(sub Object, price any, at int64) (int64, []any) {
	item := firstItem(sub)
	start, end := whole(item["current_period_start"]), whole(item["current_period_end"])
	unused := share(s.amount(item["price"]), end-at, end-start)
	back := line(sub, -unused, 1, at, end)
	back["parent"].(Object)["subscription_item_details"].(Object)["proration"] = true
	back["taxes"] = []any{Object{"amount": -share(unused, vatOf(sub), 100), "tax_behavior": "exclusive"}}
	now := time.Unix(at, 0)
	month := s.amount(price)
	return month - unused, []any{back, line(sub, month, 1, at, MonthAfter(now, now).Unix())}
}

// preview serves invoices/create_preview.
func (s *Server) preview(form Object) (Object, *Failure) {
	if f := managedOnly(form); f != nil {
		return nil, f
	}
	sub, total, lines := s.objects[str(form["subscription"])], int64(0), []any{}
	sched := s.objects[str(form["schedule"])]
	if sched != nil {
		sub = s.objects[str(sched["subscription"])]
	}
	if sub == nil {
		return nil, missing("subscriptions", str(form["subscription"]))
	}
	details, _ := form["subscription_details"].(Object)
	switch {
	case details != nil:
		if details["proration_date"] != nil {
			return nil, invalid("You cannot specify `proration_date` when `billing_cycle_anchor=now`")
		}
		if details["proration_behavior"] != "always_invoice" || fieldOf(details, "billing_cycle_anchor[type]") != "now" {
			return nil, invalid("only a preview of a change that starts a new month has an answer here")
		}
		total, lines = s.changeLines(sub, details["items"].([]any)[0].(Object)["price"], s.now().Unix())
	case sub["cancel_at_period_end"] == true:
		return nil, &Failure{Status: http.StatusNotFound, Type: "invalid_request_error", Code: "invoice_upcoming_none", Message: "No upcoming invoices for customer"}
	default:
		total = s.monthly(sub)
		if phase := phaseAt(sched, whole(firstItem(sub)["current_period_end"])); phase != nil {
			total = s.amount(phase["items"].([]any)[0].(Object)["price"])
		}
	}
	inv := withVAT(total, vatOf(sub))
	balance := whole(s.objects[str(sub["customer"])]["balance"])
	inv["object"], inv["currency"], inv["amount_due"] = "invoice", "usd", max(whole(inv["total"])+balance, 0)
	inv["lines"] = Object{"object": "list", "data": lines}
	return inv, nil
}

// phaseAt returns the phase of a schedule that starts at a time, or nil.
func phaseAt(sched Object, start int64) Object {
	phases, _ := sched["phases"].([]any)
	for _, p := range phases {
		if phase := p.(Object); whole(phase["start_date"]) == start {
			return phase
		}
	}
	return nil
}

// changeSubscription serves POST subscriptions/{id}.
func (s *Server) changeSubscription(sub, form Object) (Object, *Failure) {
	form = maps.Clone(form)
	if f := managedOnly(form); f != nil {
		return nil, f
	}
	items, _ := form["items"].([]any)
	behavior, payment, anchor := form["proration_behavior"], form["payment_behavior"], form["billing_cycle_anchor"]
	for _, field := range []string{"items", "expand", "proration_behavior", "payment_behavior", "billing_cycle_anchor"} {
		delete(form, field)
	}
	if len(items) == 0 {
		return s.setFields(sub, form), nil
	}
	item, want := firstItem(sub), items[0].(Object)
	switch {
	case want["id"] != item["id"]:
		return nil, invalid("the subscription has no item " + str(want["id"]))
	case sub["status"] == "trialing" && behavior == "none" && anchor == nil:
		item["price"] = Object{"id": want["price"], "object": "price"}
		return s.setFields(sub, form), nil
	case behavior != "always_invoice" || payment != "pending_if_incomplete" || anchor != "now":
		return nil, invalid("only a change that starts a new month with its payment, or a change in a trial, has an answer here")
	}
	at := s.now().Unix()
	total, lines := s.changeLines(sub, want["price"], at)
	sub["pending_update"] = Object{
		"expires_at": s.now().Add(23 * time.Hour).Unix(), "billing_cycle_anchor": at,
		"subscription_items": []any{Object{"id": item["id"], "object": "subscription_item", "price": Object{"id": want["price"], "object": "price"}, "quantity": 1}},
	}
	inv := s.invoice(sub, total, "subscription_update", lines)
	if f := s.attempt(sub, inv); f != nil && f.Code == "" {
		sub["pending_update"] = nil
		return nil, f
	}
	return s.setFields(sub, form), nil
}

// setFields sets the fields of a request. Stripe adds metadata to what is there.
func (s *Server) setFields(sub, form Object) Object {
	for k, v := range form {
		if v == "" {
			v = nil
		}
		if added, ok := v.(Object); ok && k == "metadata" {
			had, _ := sub[k].(Object)
			all := Object{}
			maps.Copy(all, had)
			maps.Copy(all, added)
			v = all
		}
		sub[k] = v
	}
	return sub
}

// act serves a request for an action on an object, such as invoices/{id}/pay.
func (s *Server) act(kind, action string, o Object) (Object, *Failure) {
	switch kind + "/" + action {
	case "checkout/sessions/expire":
		if o["status"] != "open" {
			return nil, invalid("Only Checkout Sessions with a status in [\"open\"] can be expired. This Checkout Session has a status of `" + str(o["status"]) + "`.")
		}
		o["status"] = "expired"
		return o, nil
	case "invoices/pay":
		if o["status"] == "void" {
			return nil, invalid("Voided invoices cannot be paid.")
		}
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
			return nil, invalid("You can only pass in open invoices. This invoice isn't open.")
		}
		o["status"] = "void"
		sub := s.objects[str(o["parent"].(Object)["subscription_details"].(Object)["subscription"])]
		if sub != nil && sub["latest_invoice"] == o["id"] {
			sub["pending_update"] = nil
		}
		return o, nil
	case "payment_methods/detach":
		customer := s.objects[str(o["customer"])]
		if customer == nil {
			return nil, invalid("The payment method you provided is not attached to a customer so detachment is impossible.")
		}
		o["customer"] = nil
		if settings, _ := customer["invoice_settings"].(Object); settings["default_payment_method"] == o["id"] {
			customer["invoice_settings"] = nil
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

// createSchedule serves POST subscription_schedules with from_subscription.
func (s *Server) createSchedule(form Object) (Object, *Failure) {
	sub := s.objects[str(form["from_subscription"])]
	if sub == nil {
		return nil, missing("subscriptions", str(form["from_subscription"]))
	}
	if s.objects[str(sub["schedule"])] != nil {
		return nil, invalid("You cannot migrate a subscription that is already attached to a schedule: `" + str(sub["schedule"]) + "`.")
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
		if f := managedOnly(settings); f != nil {
			return nil, f
		}
		maps.Copy(sched["default_settings"].(Object), settings)
	}
	phases, _ := form["phases"].([]any)
	if len(phases) == 0 {
		return sched, nil
	}
	at := int64(0)
	for _, p := range phases {
		phase := p.(Object)
		if f := managedOnly(phase); f != nil {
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
	if metadata, ok := form["metadata"].(Object); ok {
		sched["metadata"] = metadata
	}
	return sched, nil
}

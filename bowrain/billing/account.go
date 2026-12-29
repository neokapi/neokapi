package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// Account is what the owner of a workspace reads about the paid plan. An amount
// is in the smallest unit of its currency, such as cents.
type Account struct {
	// Subscription is nil for a workspace that pays for no plan.
	Subscription *AccountSubscription `json:"subscription"`
	// Card pays the next invoice. It is nil when Stripe has none.
	Card *PaymentCard `json:"card"`
	// Editors is the number of people who take a seat (principal.Editors).
	Editors int `json:"editors"`
}

// AccountSubscription is the paid plan of a workspace, as Stripe has it now.
type AccountSubscription struct {
	Plan   Plan   `json:"plan"`
	Status string `json:"status"`
	Seats  int    `json:"seats"`
	// Amount is the price per month for all seats, without VAT.
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	// PeriodEnd is the end of the paid period, when the next payment is due.
	PeriodEnd time.Time `json:"period_end,omitzero"`
	// NextPayment is nil when no payment follows, or when Stripe could not
	// calculate it.
	NextPayment *NextPayment `json:"next_payment"`
	// CancelAt is the date the plan ends, after a cancellation.
	CancelAt *time.Time `json:"cancel_at"`
	// Scheduled is a change that starts at the end of the paid period.
	Scheduled *PlannedChange `json:"scheduled"`
	// Waiting is a change that starts when its payment is complete.
	Waiting *WaitingChange `json:"waiting"`
	// OpenInvoice is an invoice whose payment failed or waits for a confirmation.
	OpenInvoice *OpenInvoice `json:"open_invoice"`
}

// NextPayment is the payment at the end of the paid period.
type NextPayment struct {
	At time.Time `json:"at"`
	// Amount is the total with its VAT.
	Amount int64 `json:"amount"`
}

// PlannedChange is a change with a date.
type PlannedChange struct {
	Plan   Plan      `json:"plan"`
	Seats  int       `json:"seats"`
	Amount int64     `json:"amount"`
	At     time.Time `json:"at"`
}

// WaitingChange is a change whose payment is not complete.
type WaitingChange struct {
	Plan      Plan      `json:"plan"`
	Seats     int       `json:"seats"`
	Amount    int64     `json:"amount"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OpenInvoice is an invoice that is not paid.
type OpenInvoice struct {
	Amount int64 `json:"amount"`
	// Confirm is true when the bank wants a confirmation of the payment. Only the buyer
	// can give it, so Stripe does not try the payment again.
	Confirm bool `json:"confirm"`
}

// PaymentCard is the payment method for the next invoice. Brand is the name of
// the card's network, or the type of a payment method that is not a card.
type PaymentCard struct {
	Brand    string `json:"brand"`
	Last4    string `json:"last4,omitempty"`
	ExpMonth int64  `json:"exp_month,omitempty"`
	ExpYear  int64  `json:"exp_year,omitempty"`
}

// Price is a price in Stripe.
type Price struct {
	ID       string `json:"-"`
	Plan     Plan   `json:"-"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// priceTTL is how long a price that was read stays in memory. The amount of a
// Stripe price never changes, so only its metadata can be older than Stripe's.
const priceTTL = 10 * time.Minute

// prices has the prices read from Stripe.
type prices struct {
	mu   sync.Mutex
	byID map[string]cachedPrice
}

type cachedPrice struct {
	Price
	readAt time.Time
}

// Price returns a price of the Stripe account.
func (c *StripeClient) Price(ctx context.Context, id string) (Price, error) {
	c.prices.mu.Lock()
	cached, ok := c.prices.byID[id]
	c.prices.mu.Unlock()
	if ok && time.Since(cached.readAt) < priceTTL {
		return cached.Price, nil
	}
	p, err := c.sc.V1Prices.Retrieve(ctx, id, nil)
	if err != nil {
		return Price{}, fmt.Errorf("read price %s: %w", id, err)
	}
	price := priceOf(p)
	c.prices.mu.Lock()
	defer c.prices.mu.Unlock()
	if c.prices.byID == nil {
		c.prices.byID = map[string]cachedPrice{}
	}
	c.prices.byID[id] = cachedPrice{Price: price, readAt: time.Now()}
	return price, nil
}

// CanSell reports whether a plan can be sold: the key reads the price, and the price
// is in use and belongs to the plan. test is true for a key of Stripe's test mode,
// where no payment is real. It always asks Stripe.
func (c *StripeClient) CanSell(ctx context.Context, plan Plan, priceID string) (test bool, err error) {
	p, err := c.sc.V1Prices.Retrieve(ctx, priceID, nil)
	if err != nil {
		return false, fmt.Errorf("read price %s: %w", priceID, err)
	}
	if !p.Active || priceOf(p).Plan != plan {
		return !p.Livemode, fmt.Errorf("price %s is not in use for the plan %s", priceID, plan)
	}
	return !p.Livemode, nil
}

func priceOf(p *stripe.Price) Price {
	price := Price{ID: p.ID, Amount: p.UnitAmount, Currency: string(p.Currency)}
	if plan := Plan(p.Metadata["bowrain_plan"]); ValidPlans[plan] {
		price.Plan = plan
	}
	return price
}

// AccountOf returns the paid plan and the card of a customer. currentID is the
// subscription Bowrain has for the workspace, or "". The second result is the
// subscription behind the answer, for a caller that updates its own record; its
// ID is "" without one.
func (c *StripeClient) AccountOf(ctx context.Context, customerID, currentID string) (Account, StripeSubscription, error) {
	sub, err := c.currentWithDetails(ctx, customerID, currentID)
	if errors.Is(err, ErrNoStripeSubscription) {
		account, err := c.customerAccount(ctx, customerID)
		return account, StripeSubscription{}, err
	}
	if err != nil {
		return Account{}, StripeSubscription{}, err
	}
	state := stripeSubscription(sub)
	account := Account{
		Card: cardOf(chargedCard(sub)),
		Subscription: &AccountSubscription{
			Plan:      state.Plan,
			Status:    string(state.Status),
			Seats:     state.Seats,
			PeriodEnd: state.PeriodEnd,
			CancelAt:  state.CancelAt,
		},
	}
	out := account.Subscription
	if len(sub.Items.Data) > 0 && sub.Items.Data[0].Price != nil {
		price := priceOf(sub.Items.Data[0].Price)
		out.Amount, out.Currency = price.Amount*int64(state.Seats), price.Currency
	}
	if out.Scheduled, err = c.scheduledChange(ctx, sub.Schedule, state); err != nil {
		return Account{}, StripeSubscription{}, err
	}
	if sub.PendingUpdate != nil && len(sub.PendingUpdate.SubscriptionItems) > 0 {
		item := sub.PendingUpdate.SubscriptionItems[0]
		waiting := &WaitingChange{Plan: state.Plan, Seats: max(int(item.Quantity), 1), ExpiresAt: time.Unix(sub.PendingUpdate.ExpiresAt, 0).UTC()}
		if item.Price != nil {
			price := priceOf(item.Price)
			waiting.Plan, waiting.Amount = price.Plan, price.Amount*int64(waiting.Seats)
		}
		out.Waiting = waiting
	}
	if inv := sub.LatestInvoice; out.Waiting == nil && inv != nil && inv.Status == stripe.InvoiceStatusOpen {
		confirm, err := c.NeedsConfirmation(ctx, inv.ID)
		if err != nil {
			return Account{}, StripeSubscription{}, err
		}
		out.OpenInvoice = &OpenInvoice{Amount: inv.AmountRemaining, Confirm: confirm}
	}
	if state.CancelAt == nil && out.OpenInvoice == nil && state.GivesPlan() {
		out.NextPayment = c.nextPayment(ctx, state)
	}
	return account, state, nil
}

// currentWithDetails reads the workspace's subscription with its card, schedule
// and last invoice: the one with currentID, or the customer's open one when that
// has ended. It returns ErrNoStripeSubscription when there is none.
func (c *StripeClient) currentWithDetails(ctx context.Context, customerID, currentID string) (*stripe.Subscription, error) {
	if currentID != "" {
		sub, err := c.subscriptionWithDetails(ctx, currentID)
		if err == nil && stripeSubscription(sub).Open() {
			return sub, nil
		}
		if err != nil && !errors.Is(err, ErrNoStripeSubscription) {
			return nil, err
		}
	}
	subs, err := c.UnfinishedSubscriptions(ctx, customerID)
	if errors.Is(err, ErrNoStripeCustomer) {
		return nil, ErrNoStripeSubscription
	}
	if err != nil {
		return nil, err
	}
	current, ok := currentOf(subs, currentID)
	if !ok {
		return nil, ErrNoStripeSubscription
	}
	return c.subscriptionWithDetails(ctx, current.ID)
}

func (c *StripeClient) subscriptionWithDetails(ctx context.Context, id string) (*stripe.Subscription, error) {
	params := &stripe.SubscriptionRetrieveParams{}
	params.AddExpand("default_payment_method")
	params.AddExpand("customer.invoice_settings.default_payment_method")
	params.AddExpand("latest_invoice")
	params.AddExpand("schedule")
	sub, err := c.sc.V1Subscriptions.Retrieve(ctx, id, params)
	if missingInStripe(err) {
		return nil, ErrNoStripeSubscription
	}
	if err != nil {
		return nil, fmt.Errorf("read stripe subscription: %w", err)
	}
	return sub, nil
}

// customerAccount returns the account of a customer without a paid plan.
func (c *StripeClient) customerAccount(ctx context.Context, customerID string) (Account, error) {
	params := &stripe.CustomerRetrieveParams{}
	params.AddExpand("invoice_settings.default_payment_method")
	cust, err := c.sc.V1Customers.Retrieve(ctx, customerID, params)
	if missingInStripe(err) {
		return Account{}, nil
	}
	if err != nil {
		return Account{}, fmt.Errorf("read stripe customer: %w", err)
	}
	var account Account
	if !cust.Deleted && cust.InvoiceSettings != nil {
		account.Card = cardOf(cust.InvoiceSettings.DefaultPaymentMethod)
	}
	return account, nil
}

// chargedCard returns the payment method that pays the invoices of a subscription.
// After a change of the card the subscription still has the id of the one from
// before, which is detached from the customer, and the default of the customer
// pays.
func chargedCard(sub *stripe.Subscription) *stripe.PaymentMethod {
	own := sub.DefaultPaymentMethod
	if own != nil && own.Customer != nil {
		return own
	}
	if sub.Customer != nil && sub.Customer.InvoiceSettings != nil && sub.Customer.InvoiceSettings.DefaultPaymentMethod != nil {
		return sub.Customer.InvoiceSettings.DefaultPaymentMethod
	}
	return own
}

func cardOf(pm *stripe.PaymentMethod) *PaymentCard {
	switch {
	case pm == nil || pm.Type == "":
		return nil
	case pm.Card != nil:
		return &PaymentCard{Brand: string(pm.Card.Brand), Last4: pm.Card.Last4, ExpMonth: pm.Card.ExpMonth, ExpYear: pm.Card.ExpYear}
	default:
		return &PaymentCard{Brand: string(pm.Type)}
	}
}

// scheduledChange returns the change a schedule makes at the end of the paid
// period, or nil. After that date the schedule stays attached for one more
// period without a change.
func (c *StripeClient) scheduledChange(ctx context.Context, schedule *stripe.SubscriptionSchedule, now StripeSubscription) (*PlannedChange, error) {
	phase := nextPhase(schedule)
	if phase == nil {
		return nil, nil
	}
	price, err := c.Price(ctx, phase.Items[0].Price.ID)
	if err != nil {
		return nil, err
	}
	change := &PlannedChange{Plan: price.Plan, Seats: now.PlannedSeats, At: time.Unix(phase.StartDate, 0).UTC()}
	change.Amount = price.Amount * int64(change.Seats)
	if change.Plan == "" {
		change.Plan = now.Plan
	}
	return change, nil
}

// nextPhase returns the phase of a schedule that has not started, or nil.
func nextPhase(schedule *stripe.SubscriptionSchedule) *stripe.SubscriptionSchedulePhase {
	if schedule == nil || schedule.CurrentPhase == nil {
		return nil
	}
	for _, phase := range schedule.Phases {
		if phase.StartDate >= schedule.CurrentPhase.EndDate && len(phase.Items) > 0 && phase.Items[0].Price != nil {
			return phase
		}
	}
	return nil
}

// nextPayment returns the payment at the end of the paid period. The page is
// complete without it, so a failure is logged.
func (c *StripeClient) nextPayment(ctx context.Context, sub StripeSubscription) *NextPayment {
	params := &stripe.InvoiceCreatePreviewParams{}
	if sub.ScheduleID != "" {
		params.Schedule = stripe.String(sub.ScheduleID)
	} else {
		params.Subscription = stripe.String(sub.ID)
	}
	inv, err := c.sc.V1Invoices.CreatePreview(ctx, params)
	if err != nil {
		slog.WarnContext(ctx, "cannot preview the next invoice", "subscription", sub.ID, "error", err)
		return nil
	}
	return &NextPayment{At: sub.PeriodEnd, Amount: inv.AmountDue}
}

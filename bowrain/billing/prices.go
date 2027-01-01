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

// ErrNoPrice is returned for a plan or a credit pack without a price in the account of
// Stripe. Nobody can buy it there.
var ErrNoPrice = errors.New("no such price in Stripe")

// Price is a price in Stripe.
type Price struct {
	ID       string `json:"-"`
	Plan     Plan   `json:"-"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`

	// live is false for a price of Stripe's test mode.
	live bool
}

// priceTTL is how long the prices that were read stay in memory. A new price has an
// effect after it.
const priceTTL = 10 * time.Minute

// prices has the prices of an account of Stripe, by lookup key.
type prices struct {
	mu     sync.Mutex
	byKey  map[string]Price
	readAt time.Time
}

// PlanPrice returns the price of a plan, or ErrNoPrice.
func (c *StripeClient) PlanPrice(ctx context.Context, plan Plan) (Price, error) {
	if !plan.Spec().SelfServe() {
		return Price{}, ErrNoPrice
	}
	return c.price(ctx, plan.LookupKey())
}

// CreditPackPrice returns the price of a credit pack, or ErrNoPrice.
func (c *StripeClient) CreditPackPrice(ctx context.Context) (Price, error) {
	return c.price(ctx, CreditPackLookupKey)
}

func (c *StripeClient) price(ctx context.Context, key string) (Price, error) {
	c.prices.mu.Lock()
	byKey := c.prices.byKey
	if time.Since(c.prices.readAt) >= priceTTL {
		byKey = nil
	}
	c.prices.mu.Unlock()
	if byKey == nil {
		var err error
		if byKey, err = c.readPrices(ctx); err != nil {
			return Price{}, err
		}
	}
	price, ok := byKey[key]
	if !ok {
		return Price{}, ErrNoPrice
	}
	return price, nil
}

// readPrices reads every price that Bowrain sells for, and stores them for priceTTL.
func (c *StripeClient) readPrices(ctx context.Context) (map[string]Price, error) {
	plans := map[string]Plan{CreditPackLookupKey: ""}
	params := &stripe.PriceListParams{Active: new(true), LookupKeys: []*string{new(CreditPackLookupKey)}}
	for _, p := range SelfServePlans() {
		plans[p.ID.LookupKey()] = p.ID
		params.LookupKeys = append(params.LookupKeys, new(p.ID.LookupKey()))
	}
	byKey := map[string]Price{}
	for p, err := range c.sc.V1Prices.List(ctx, params).All(ctx) {
		if err != nil {
			return nil, fmt.Errorf("read the prices: %w", err)
		}
		price := priceOf(p)
		// The metadata of the price sets the plan of a subscription, so with the one of
		// another plan the customer would get that plan.
		if price.Plan != plans[p.LookupKey] {
			slog.ErrorContext(ctx, "a price in Stripe has the key of one plan and the metadata of another",
				"price", p.ID, "key", p.LookupKey, "metadata", p.Metadata)
			continue
		}
		byKey[p.LookupKey] = price
	}
	c.prices.mu.Lock()
	defer c.prices.mu.Unlock()
	c.prices.byKey, c.prices.readAt = byKey, time.Now()
	return byKey, nil
}

// CanSell returns the self-serve plans without a price in the account. test is true for a
// key of Stripe's test mode, where no payment is real. It always asks Stripe.
func (c *StripeClient) CanSell(ctx context.Context) (test bool, missing []Plan, err error) {
	byKey, err := c.readPrices(ctx)
	if err != nil {
		return false, nil, err
	}
	for _, p := range SelfServePlans() {
		price, ok := byKey[p.ID.LookupKey()]
		if !ok {
			missing = append(missing, p.ID)
			continue
		}
		test = test || !price.live
	}
	return test, missing, nil
}

func priceOf(p *stripe.Price) Price {
	price := Price{ID: p.ID, Amount: p.UnitAmount, Currency: string(p.Currency), live: p.Livemode}
	if plan := Plan(p.Metadata[planKey]); plan.Known() {
		price.Plan = plan
	}
	return price
}

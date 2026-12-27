package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing"
)

// errNoDefaultPortal is returned when the account has no default configuration
// of the customer portal. The API creates only configurations that are not the
// default, and Stripe rejects a portal session without a configuration until the
// default exists. Saving the page in the Dashboard creates it.
var errNoDefaultPortal = errors.New("the account has no default configuration of the customer portal")

// portalSettings are the parts of the portal configuration that Bowrain sets.
// Every field is comparable with reflect.DeepEqual: a set is sorted.
type portalSettings struct {
	CustomerUpdates     []string // the details a customer can change
	Invoices            bool
	PaymentMethod       bool
	Cancel              string // when a cancellation takes effect, or "" without one
	Pause               bool
	SubscriptionUpdates []string // what a customer can change of a subscription
	Proration           string
	ScheduleAtPeriodEnd []string // the changes that wait for the end of the period
	Products            map[string]portalProduct
}

// portalProduct is a product whose subscriptions can be changed in the portal,
// and to which others can change.
type portalProduct struct {
	Price string
	// MinQuantity is the fewest seats a customer can set.
	MinQuantity int64
	// MaxQuantity is the most seats a customer can set, or 0 for a quantity that
	// a customer cannot change.
	MaxQuantity int64
}

// wantedPortal returns the settings of the portal for the two plans.
//
// An increase is charged at once. A decrease takes effect at the end of the
// period that is paid for. Bowrain has no state for a paused subscription that
// the customer controls, so pausing is off.
func wantedPortal(proProduct, proPrice, teamProduct, teamPrice string) portalSettings {
	return portalSettings{
		CustomerUpdates:     []string{"address", "email", "name", "phone", "tax_id"},
		Invoices:            true,
		PaymentMethod:       true,
		Cancel:              string(stripe.BillingPortalConfigurationFeaturesSubscriptionCancelModeAtPeriodEnd),
		SubscriptionUpdates: []string{"price", "quantity"},
		Proration:           string(stripe.BillingPortalConfigurationFeaturesSubscriptionUpdateProrationBehaviorAlwaysInvoice),
		ScheduleAtPeriodEnd: []string{string(stripe.BillingPortalConfigurationFeaturesSubscriptionUpdateScheduleAtPeriodEndConditionTypeDecreasingItemAmount)},
		Products: map[string]portalProduct{
			proProduct: {Price: proPrice},
			teamProduct: {
				Price: teamPrice, MinQuantity: billing.MinSeats,
				MaxQuantity: int64(billing.GetLimit(billing.PlanTeam, billing.LimitMaxCustodians)),
			},
		},
	}
}

// portalOf reads the settings from a configuration.
func portalOf(f *stripe.BillingPortalConfigurationFeatures) portalSettings {
	s := portalSettings{Products: map[string]portalProduct{}}
	if f == nil {
		return s
	}
	if u := f.CustomerUpdate; u != nil && u.Enabled {
		s.CustomerUpdates = sorted(u.AllowedUpdates)
	}
	s.Invoices = f.InvoiceHistory != nil && f.InvoiceHistory.Enabled
	s.PaymentMethod = f.PaymentMethodUpdate != nil && f.PaymentMethodUpdate.Enabled
	if c := f.SubscriptionCancel; c != nil && c.Enabled {
		s.Cancel = string(c.Mode)
	}
	s.Pause = f.SubscriptionPause != nil && f.SubscriptionPause.Enabled
	u := f.SubscriptionUpdate
	if u == nil || !u.Enabled {
		return s
	}
	s.SubscriptionUpdates = sorted(u.DefaultAllowedUpdates)
	s.Proration = string(u.ProrationBehavior)
	if u.ScheduleAtPeriodEnd != nil {
		for _, c := range u.ScheduleAtPeriodEnd.Conditions {
			s.ScheduleAtPeriodEnd = append(s.ScheduleAtPeriodEnd, string(c.Type))
		}
		slices.Sort(s.ScheduleAtPeriodEnd)
	}
	for _, p := range u.Products {
		product := portalProduct{}
		if len(p.Prices) == 1 {
			product.Price = p.Prices[0]
		}
		if q := p.AdjustableQuantity; q != nil && q.Enabled {
			product.MinQuantity, product.MaxQuantity = q.Minimum, q.Maximum
		}
		s.Products[p.Product] = product
	}
	return s
}

func sorted[T ~string](in []T) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = string(v)
	}
	slices.Sort(out)
	return out
}

// differences returns the names of the settings that differ.
func (s portalSettings) differences(want portalSettings) []string {
	var out []string
	have, wanted := reflect.ValueOf(s), reflect.ValueOf(want)
	for i := range have.NumField() {
		if !reflect.DeepEqual(have.Field(i).Interface(), wanted.Field(i).Interface()) {
			out = append(out, have.Type().Field(i).Name)
		}
	}
	return out
}

// params returns the request that sets the settings.
func (s portalSettings) params() *stripe.BillingPortalConfigurationUpdateParams {
	update := &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionUpdateParams{
		Enabled:               new(true),
		DefaultAllowedUpdates: stripe.StringSlice(s.SubscriptionUpdates),
		ProrationBehavior:     stripe.String(s.Proration),
		ScheduleAtPeriodEnd:   &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionUpdateScheduleAtPeriodEndParams{},
	}
	for _, condition := range s.ScheduleAtPeriodEnd {
		update.ScheduleAtPeriodEnd.Conditions = append(update.ScheduleAtPeriodEnd.Conditions,
			&stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionUpdateScheduleAtPeriodEndConditionParams{Type: stripe.String(condition)})
	}
	for id, p := range s.Products {
		quantity := &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionUpdateProductAdjustableQuantityParams{
			Enabled: new(p.MaxQuantity > 0),
		}
		if p.MaxQuantity > 0 {
			quantity.Minimum = new(p.MinQuantity)
			quantity.Maximum = new(p.MaxQuantity)
		}
		update.Products = append(update.Products, &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionUpdateProductParams{
			Product:            stripe.String(id),
			Prices:             []*string{stripe.String(p.Price)},
			AdjustableQuantity: quantity,
		})
	}
	return &stripe.BillingPortalConfigurationUpdateParams{
		Features: &stripe.BillingPortalConfigurationUpdateFeaturesParams{
			CustomerUpdate: &stripe.BillingPortalConfigurationUpdateFeaturesCustomerUpdateParams{
				Enabled:        new(true),
				AllowedUpdates: stripe.StringSlice(s.CustomerUpdates),
			},
			InvoiceHistory:      &stripe.BillingPortalConfigurationUpdateFeaturesInvoiceHistoryParams{Enabled: new(s.Invoices)},
			PaymentMethodUpdate: &stripe.BillingPortalConfigurationUpdateFeaturesPaymentMethodUpdateParams{Enabled: new(s.PaymentMethod)},
			SubscriptionCancel: &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionCancelParams{
				Enabled: new(true),
				Mode:    stripe.String(s.Cancel),
			},
			SubscriptionPause:  &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionPauseParams{Enabled: new(s.Pause)},
			SubscriptionUpdate: update,
		},
	}
}

// ensurePortal sets the default configuration of the customer portal, which the
// server's portal sessions use. A configuration that has the settings is not
// written.
func ensurePortal(ctx context.Context, sc *stripe.Client, want portalSettings) error {
	params := &stripe.BillingPortalConfigurationListParams{
		Active:    new(true),
		IsDefault: new(true),
	}
	// Stripe leaves out the products unless they are requested.
	params.AddExpand("data.features.subscription_update.products")
	for conf, err := range sc.V1BillingPortalConfigurations.List(ctx, params).All(ctx) {
		if err != nil {
			return fmt.Errorf("list portal configurations: %w", err)
		}
		differs := portalOf(conf.Features).differences(want)
		if len(differs) == 0 {
			fmt.Printf("portal   %-20s exists  %s\n", "default", conf.ID)
			return nil
		}
		if _, err := sc.V1BillingPortalConfigurations.Update(ctx, conf.ID, want.params()); err != nil {
			return fmt.Errorf("update portal configuration: %w", err)
		}
		fmt.Printf("portal   %-20s updated %s (%v)\n", "default", conf.ID, differs)
		return nil
	}
	return errNoDefaultPortal
}

// portalPage is the page of the Dashboard that saves the default configuration.
func portalPage(live bool) string {
	if live {
		return "https://dashboard.stripe.com/settings/billing/portal"
	}
	return "https://dashboard.stripe.com/test/settings/billing/portal"
}

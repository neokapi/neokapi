package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/stripe/stripe-go/v87"
)

// errNoDefaultPortal is returned when the account has no default configuration
// of the customer portal. The API creates only configurations that are not the
// default, and Stripe rejects a portal session without a configuration until the
// default exists. Saving the page in the Dashboard creates it.
var errNoDefaultPortal = errors.New("the account has no default configuration of the customer portal")

// portalSettings are the parts of the portal configuration that Bowrain sets.
// Every field is comparable with reflect.DeepEqual: a set is sorted.
type portalSettings struct {
	CustomerUpdates    []string // the details a customer can change
	Invoices           bool
	PaymentMethod      bool
	Cancel             string // when a cancellation takes effect, or "" without one
	Pause              bool
	SubscriptionUpdate bool
}

// wantedPortal returns the settings of the portal.
//
// A subscription cannot be changed there. More seats are a purchase, for which Bowrain
// needs the customer's request for an immediate start, and each editor needs a seat.
// Bowrain has no state for a paused subscription that the customer controls, so pausing
// is off.
func wantedPortal() portalSettings {
	return portalSettings{
		CustomerUpdates: []string{"address", "email", "name", "phone", "tax_id"},
		Invoices:        true,
		PaymentMethod:   true,
		Cancel:          string(stripe.BillingPortalConfigurationFeaturesSubscriptionCancelModeAtPeriodEnd),
	}
}

// portalOf reads the settings from a configuration.
func portalOf(f *stripe.BillingPortalConfigurationFeatures) portalSettings {
	var s portalSettings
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
	s.SubscriptionUpdate = f.SubscriptionUpdate != nil && f.SubscriptionUpdate.Enabled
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
			SubscriptionUpdate: &stripe.BillingPortalConfigurationUpdateFeaturesSubscriptionUpdateParams{Enabled: new(s.SubscriptionUpdate)},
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

// Command stripe-provision creates (or confirms) the Stripe objects the Bowrain
// billing code expects: the Team subscription price, the credit-pack price, the
// AI-token meter, the webhook endpoint, and the settings of the customer portal.
//
// It is idempotent. Every object it owns is addressed by a stable key: prices by
// `lookup_key`, products by metadata, the meter by `event_name`, the webhook by
// URL, and the portal by being the account's default. So a second run changes
// nothing. A Stripe price cannot be deleted, so a run that created another one
// each time would fill the account with prices that look the same.
//
// It is an operator tool, not part of any shipped image: run it once per Stripe
// account (the sandbox first, then live). The two accounts of a server have different
// webhook addresses and settings:
//
//	export STRIPE_SECRET_KEY=sk_test_...
//	go run ./bowrain/cmd/stripe-provision -webhook-url https://app.bowrain.cloud/api/webhooks/stripe/sandbox -env prod
//
//	export STRIPE_SECRET_KEY=sk_live_...
//	go run ./bowrain/cmd/stripe-provision -webhook-url https://app.bowrain.cloud/api/webhooks/stripe -env prod
//
// It prints the resulting IDs, and with -env the exact `aws ssm put-parameter`
// commands that fill the placeholder parameters of the environment. It never writes
// to AWS itself: putting a live secret into an account is a step an operator
// should take deliberately, with the command in front of them.
//
// The contracts it encodes are the ones the runtime reads, and they are not
// cosmetic:
//
//   - The subscription price has metadata `bowrain_plan=team`. It is what
//     billing.planFromSubscription reads to decide which plan a subscription is.
//   - The meter's event_name is `ai_token_usage`, matching billing.UsageHooks
//     exactly. A meter created under any other name silently drops every event
//     (meter events are fire-and-forget).
//   - The prices are without VAT (`tax_behavior=exclusive`), and the products have
//     the tax code of business software. Stripe is the seller (Managed Payments),
//     sells only products with such a code, and adds the VAT to the price.
//   - The webhook subscribes to exactly the events the handler dispatches. A
//     missing customer.subscription.created means a new Team subscription is never
//     reconciled from its price metadata.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/billing"
)

// The lookup keys are this tool's idempotency handles: they are unique per Stripe
// account, so "create if absent" is a single list call, and they survive a price
// being renamed in the dashboard.
const (
	teamLookupKey       = "bowrain_team_monthly_seat"
	creditPackLookupKey = "bowrain_credit_pack"

	meterEventName = "ai_token_usage"

	// taxCode is Stripe's code for software as a service for a business.
	taxCode = "txcd_10103001"
)

// webhookEvents is exactly what billing.WebhookHandler.dispatch handles. A type
// that is missing here never arrives, and a plan or a credit pack then stays
// without effect.
var webhookEvents = []string{
	"checkout.session.completed",
	"checkout.session.async_payment_succeeded",
	"customer.subscription.created",
	"customer.subscription.updated",
	"customer.subscription.deleted",
	"invoice.paid",
	"invoice.payment_failed",
	"invoice.payment_action_required",
	"refund.created",
	"refund.updated",
	"charge.dispute.closed",
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	webhookURL := flag.String("webhook-url", "", "public URL of the Bowrain webhook endpoint (e.g. https://app.bowrain.cloud/api/webhooks/stripe); omit to skip webhook setup")
	env := flag.String("env", "", "environment name (e.g. prod): prints the aws ssm put-parameter commands for /bowrain/<env>/…")
	flag.Parse()

	key := os.Getenv("STRIPE_SECRET_KEY")
	if !billing.IsStripeSecretKey(key) {
		return errors.New("STRIPE_SECRET_KEY must be set to a Stripe secret key (sk_… or rk_…)")
	}
	live := strings.HasPrefix(key, "sk_live_") || strings.HasPrefix(key, "rk_live_")
	mode := "TEST"
	if live {
		mode = "LIVE"
	}
	if err := checkTarget(*webhookURL, *env, live); err != nil {
		return err
	}
	fmt.Printf("Provisioning Bowrain billing in %s mode\n\n", mode)

	return provision(context.Background(), stripe.NewClient(key), *webhookURL, *env, live)
}

// sandboxPath is the end of the webhook address that the server has for its sandbox.
const sandboxPath = "/sandbox"

// liveEnv is the environment that sells. Its parameters without "sandbox" in the name are
// for a live key.
const liveEnv = "prod"

// checkTarget rejects the webhook address and the parameters of the other account. The
// server checks an event against the signing secret of the address, so each event would
// be rejected. With the key of a sandbox in the parameters of the live account, every
// customer would pay with it.
func checkTarget(webhookURL, env string, live bool) error {
	switch {
	case strings.HasSuffix(webhookURL, "/"):
		return errors.New("the webhook address must not end with a slash")
	case live && isSandboxOf(webhookURL):
		return errors.New("the key is live, and the webhook address is the one of the sandbox")
	case !live && env == liveEnv && !isSandboxOf(webhookURL):
		return fmt.Errorf("the key is a test key, and %s takes one only for its sandbox: use the webhook address that ends with %s", liveEnv, sandboxPath)
	}
	return nil
}

// isSandboxOf reports whether the run is for the sandbox of a server that has a live
// account too, which the webhook address tells.
func isSandboxOf(webhookURL string) bool { return strings.HasSuffix(webhookURL, sandboxPath) }

// provision creates what is missing in the account and prints the configuration
// of the server. Without a default portal configuration it does the rest first
// and then returns an error with the step to do by hand.
func provision(ctx context.Context, sc *stripe.Client, webhookURL, env string, live bool) error {
	teamProduct, err := ensureProduct(ctx, sc, "Bowrain Team", "team")
	if err != nil {
		return err
	}
	packProduct, err := ensureProduct(ctx, sc, fmt.Sprintf("Bowrain Credits %dK", billing.CreditPackCredits/1000), "credit_pack")
	if err != nil {
		return err
	}

	// The `bowrain_plan` metadata on the PRICE (not the product) is what the
	// webhook reads — Stripe puts the price on the subscription item, not the
	// product.
	teamPrice, err := ensurePrice(ctx, sc, priceSpec{
		lookupKey: teamLookupKey,
		product:   teamProduct,
		cents:     billing.PriceCents[billing.PlanTeam],
		recurring: true,
		metadata:  map[string]string{"bowrain_plan": string(billing.PlanTeam)},
	})
	if err != nil {
		return err
	}
	packPrice, err := ensurePrice(ctx, sc, priceSpec{
		lookupKey: creditPackLookupKey,
		product:   packProduct,
		cents:     billing.CreditPackPriceCents,
		recurring: false,
		// The pack's credit size is the server's constant (billing.CreditPackCredits);
		// stamping it here keeps the Stripe object self-describing for whoever reads
		// the dashboard later, and makes a mismatch visible.
		metadata: map[string]string{"bowrain_credits": strconv.Itoa(billing.CreditPackCredits)},
	})
	if err != nil {
		return err
	}

	if err := ensureMeter(ctx, sc); err != nil {
		return err
	}

	var webhookSecret string
	if webhookURL != "" {
		webhookSecret, err = ensureWebhook(ctx, sc, webhookURL)
		if err != nil {
			return err
		}
	}

	portalErr := ensurePortal(ctx, sc, wantedPortal())
	if portalErr != nil && !errors.Is(portalErr, errNoDefaultPortal) {
		return portalErr
	}

	prefix := "STRIPE_"
	if isSandboxOf(webhookURL) {
		prefix = "STRIPE_SANDBOX_"
	}
	fmt.Println("\n--- Configuration ---")
	fmt.Printf("%sTEAM_PRICE_ID=%s\n", prefix, teamPrice)
	fmt.Printf("%sCREDIT_PRICE_ID=%s\n", prefix, packPrice)
	if webhookSecret != "" {
		fmt.Printf("%sWEBHOOK_SECRET=%s\n", prefix, webhookSecret)
	} else if webhookURL == "" {
		fmt.Println(prefix + "WEBHOOK_SECRET=  (no -webhook-url given; for local testing use `stripe listen`, which prints its own secret)")
	} else {
		fmt.Println(prefix + "WEBHOOK_SECRET=  (endpoint already existed: Stripe only reveals the signing secret at creation; read it from the dashboard, or delete and re-create the endpoint)")
	}
	fmt.Println(prefix + "PUBLISHABLE_KEY=  (the publishable key, pk_…: in the dashboard under Developers > API keys)")

	if env != "" {
		if isSandboxOf(webhookURL) {
			printSandboxSSM(env, webhookSecret)
		} else {
			printSSM(env, teamPrice, packPrice, webhookSecret)
		}
	}

	fmt.Println("\nSteps to do in the Stripe Dashboard:")
	fmt.Println("  - Billing > Automatic collection: turn on smart retries for two weeks, and")
	fmt.Println("    cancel the subscription after the last retry. A workspace with a failed")
	fmt.Println("    payment keeps its plan until Stripe cancels the subscription. The same")
	fmt.Println("    setting ends a subscription whose payment nobody confirms. The docs state")
	fmt.Println("    these two weeks.")
	fmt.Println("  - Settings > Managed Payments: turn it on. Stripe is then the seller, and adds")
	fmt.Println("    the VAT. Without it, Stripe rejects each payment form.")
	if portalErr != nil {
		return fmt.Errorf("%w. Open %s, press Save, and run this command again", portalErr, portalPage(live))
	}
	return nil
}

// ensureProduct finds the product tagged with the given bowrain_type, or creates
// it. Products are matched on metadata rather than name so an operator can rename
// them in the dashboard without this tool creating a duplicate.
func ensureProduct(ctx context.Context, sc *stripe.Client, name, kind string) (string, error) {
	for p, err := range sc.V1Products.List(ctx, &stripe.ProductListParams{
		Limit: stripe.Int64(100),
	}).All(ctx) {
		if err != nil {
			return "", fmt.Errorf("list products: %w", err)
		}
		if p.Metadata["bowrain_type"] == kind {
			fmt.Printf("product  %-20s exists  %s\n", kind, p.ID)
			return p.ID, repairProduct(ctx, sc, p, name)
		}
	}

	p, err := sc.V1Products.Create(ctx, &stripe.ProductCreateParams{
		Name:     stripe.String(name),
		TaxCode:  stripe.String(taxCode),
		Metadata: map[string]string{"bowrain_type": kind},
	})
	if err != nil {
		return "", fmt.Errorf("create product %s: %w", kind, err)
	}
	fmt.Printf("product  %-20s created %s\n", kind, p.ID)
	return p.ID, nil
}

// repairProduct sets the name and the tax code of a product that has others. A buyer
// sees the name in the payment form and on the invoice.
func repairProduct(ctx context.Context, sc *stripe.Client, p *stripe.Product, name string) error {
	params := &stripe.ProductUpdateParams{}
	if p.Name != name {
		fmt.Printf("  repairing: changing the name %q to %q\n", p.Name, name)
		params.Name = stripe.String(name)
	}
	if p.TaxCode == nil || p.TaxCode.ID != taxCode {
		fmt.Printf("  repairing: setting the tax code %s\n", taxCode)
		params.TaxCode = stripe.String(taxCode)
	}
	if params.Name == nil && params.TaxCode == nil {
		return nil
	}
	if _, err := sc.V1Products.Update(ctx, p.ID, params); err != nil {
		return fmt.Errorf("repair product %s: %w", p.ID, err)
	}
	return nil
}

type priceSpec struct {
	lookupKey string
	product   string
	cents     int64
	recurring bool
	metadata  map[string]string
}

// ensurePrice finds the price with the spec's lookup_key, or creates it.
//
// The amount of an existing price stays: Stripe prices are immutable in amount,
// and silently creating a second one because the amount changed would leave
// existing subscribers on the old price with no signal. If the amount ever needs
// to change, that is a deliberate migration: create the new price, move
// subscribers, and retire the old lookup_key.
func ensurePrice(ctx context.Context, sc *stripe.Client, spec priceSpec) (string, error) {
	for p, err := range sc.V1Prices.List(ctx, &stripe.PriceListParams{
		LookupKeys: []*string{stripe.String(spec.lookupKey)},
		Limit:      stripe.Int64(1),
	}).All(ctx) {
		if err != nil {
			return "", fmt.Errorf("list prices for %s: %w", spec.lookupKey, err)
		}
		fmt.Printf("price    %-20s exists  %s (%s)\n", spec.lookupKey, p.ID, formatAmount(p.UnitAmount))
		if p.UnitAmount != spec.cents {
			fmt.Printf("  WARNING: price is %s, expected %s. Stripe prices are immutable; migrate deliberately if this is wrong\n",
				formatAmount(p.UnitAmount), formatAmount(spec.cents))
		}
		if err := repairMetadata(ctx, sc, p, spec.metadata); err != nil {
			return "", err
		}
		return p.ID, ensureWithoutTax(ctx, sc, p)
	}

	params := &stripe.PriceCreateParams{
		Product:    stripe.String(spec.product),
		LookupKey:  stripe.String(spec.lookupKey),
		Currency:   stripe.String(string(stripe.CurrencyUSD)),
		UnitAmount: &spec.cents,
		Metadata:   spec.metadata,
		// VAT is added to the price.
		TaxBehavior: stripe.String(string(stripe.PriceTaxBehaviorExclusive)),
	}
	if spec.recurring {
		// `licensed` (the default) bills the quantity set on the subscription — for
		// Team that quantity is the seat count. `metered` would bill reported usage
		// instead, which is not how seats work.
		params.Recurring = &stripe.PriceCreateRecurringParams{
			Interval:  stripe.String(string(stripe.PriceRecurringIntervalMonth)),
			UsageType: stripe.String(string(stripe.PriceRecurringUsageTypeLicensed)),
		}
	}

	p, err := sc.V1Prices.Create(ctx, params)
	if err != nil {
		return "", fmt.Errorf("create price %s: %w", spec.lookupKey, err)
	}
	fmt.Printf("price    %-20s created %s (%s)\n", spec.lookupKey, p.ID, formatAmount(spec.cents))
	return p.ID, nil
}

// repairMetadata sets the metadata of a price that has another value or none. The
// webhook reads the plan of a price from it.
func repairMetadata(ctx context.Context, sc *stripe.Client, p *stripe.Price, want map[string]string) error {
	wrong := map[string]string{}
	for key, value := range want {
		if got := p.Metadata[key]; got != value {
			fmt.Printf("  repairing: changing the metadata %s from %q to %q\n", key, got, value)
			wrong[key] = value
		}
	}
	if len(wrong) == 0 {
		return nil
	}
	if _, err := sc.V1Prices.Update(ctx, p.ID, &stripe.PriceUpdateParams{Metadata: wrong}); err != nil {
		return fmt.Errorf("set the metadata of price %s: %w", p.ID, err)
	}
	return nil
}

// ensureWithoutTax makes an existing price one without VAT. Stripe keeps this
// setting of a price once it is set, so a price with VAT in it is an error.
func ensureWithoutTax(ctx context.Context, sc *stripe.Client, p *stripe.Price) error {
	switch p.TaxBehavior {
	case stripe.PriceTaxBehaviorExclusive:
		return nil
	case stripe.PriceTaxBehaviorInclusive:
		return fmt.Errorf("the price %s (%s) has the VAT in it (tax_behavior=inclusive), and Stripe cannot change that. Remove its lookup key in the Dashboard and run this command again, which then creates another price", p.ID, p.LookupKey)
	}
	fmt.Println("  repairing: setting tax_behavior=exclusive")
	if _, err := sc.V1Prices.Update(ctx, p.ID, &stripe.PriceUpdateParams{TaxBehavior: stripe.String(string(stripe.PriceTaxBehaviorExclusive))}); err != nil {
		return fmt.Errorf("set the tax behavior of price %s: %w", p.ID, err)
	}
	return nil
}

// ensureMeter creates the AI-token meter if it does not exist.
//
// The meter must be named `ai_token_usage` because that is the event name
// billing.UsageHooks reports under. It aggregates the `value` payload key by sum
// and maps events to customers by `stripe_customer_id` — both are the payload keys
// StripeClient.ReportMeterEvent actually sends. The meter prices nothing (credits
// are the billing unit); it exists so token consumption is visible in Stripe
// alongside the revenue.
func ensureMeter(ctx context.Context, sc *stripe.Client) error {
	for m, err := range sc.V1BillingMeters.List(ctx, &stripe.BillingMeterListParams{
		Status: stripe.String("active"),
		Limit:  stripe.Int64(100),
	}).All(ctx) {
		if err != nil {
			return fmt.Errorf("list meters: %w", err)
		}
		if m.EventName == meterEventName {
			fmt.Printf("meter    %-20s exists  %s\n", meterEventName, m.ID)
			return nil
		}
	}

	m, err := sc.V1BillingMeters.Create(ctx, &stripe.BillingMeterCreateParams{
		DisplayName: stripe.String("AI token usage"),
		EventName:   stripe.String(meterEventName),
		DefaultAggregation: &stripe.BillingMeterCreateDefaultAggregationParams{
			Formula: stripe.String("sum"),
		},
		ValueSettings: &stripe.BillingMeterCreateValueSettingsParams{
			EventPayloadKey: stripe.String("value"),
		},
		CustomerMapping: &stripe.BillingMeterCreateCustomerMappingParams{
			EventPayloadKey: stripe.String("stripe_customer_id"),
			Type:            stripe.String("by_id"),
		},
	})
	if err != nil {
		return fmt.Errorf("create meter: %w", err)
	}
	fmt.Printf("meter    %-20s created %s\n", meterEventName, m.ID)
	return nil
}

// ensureWebhook creates the webhook endpoint if one does not already point at the
// URL, and returns its signing secret. Stripe reveals the secret only at creation,
// so an existing endpoint yields an empty secret and the operator is told where to
// find it.
//
// An existing endpoint whose event list has drifted from what the handler
// dispatches is repaired in place: a missing event type is a silent failure (the
// event simply never arrives), which is exactly the kind of thing nobody notices
// until a customer's plan is wrong.
func ensureWebhook(ctx context.Context, sc *stripe.Client, url string) (string, error) {
	for w, err := range sc.V1WebhookEndpoints.List(ctx, &stripe.WebhookEndpointListParams{
		Limit: stripe.Int64(100),
	}).All(ctx) {
		if err != nil {
			return "", fmt.Errorf("list webhook endpoints: %w", err)
		}
		if w.URL != url {
			continue
		}
		fmt.Printf("webhook  %-20s exists  %s\n", "endpoint", w.ID)
		if missing := missingEvents(w.EnabledEvents); len(missing) > 0 {
			fmt.Printf("  repairing: subscribing to missing events %v\n", missing)
			if _, err := sc.V1WebhookEndpoints.Update(ctx, w.ID, &stripe.WebhookEndpointUpdateParams{
				EnabledEvents: stripe.StringSlice(webhookEvents),
			}); err != nil {
				return "", fmt.Errorf("update webhook endpoint: %w", err)
			}
		}
		return "", nil
	}

	w, err := sc.V1WebhookEndpoints.Create(ctx, &stripe.WebhookEndpointCreateParams{
		URL:           stripe.String(url),
		EnabledEvents: stripe.StringSlice(webhookEvents),
		Description:   stripe.String("Bowrain billing"),
	})
	if err != nil {
		return "", fmt.Errorf("create webhook endpoint: %w", err)
	}
	fmt.Printf("webhook  %-20s created %s\n", "endpoint", w.ID)
	return w.Secret, nil
}

// missingEvents returns the handled event types the endpoint is not subscribed to.
func missingEvents(enabled []string) []string {
	have := make(map[string]bool, len(enabled))
	for _, e := range enabled {
		have[e] = true
	}
	var missing []string
	for _, want := range webhookEvents {
		if !have[want] && !have["*"] {
			missing = append(missing, want)
		}
	}
	return missing
}

// printSSM emits the commands that fill the placeholder parameters Terraform
// created (epic 002 seeds them as "CHANGEME"; the server treats a placeholder as
// "not configured", so billing stays off until these are run).
func printSSM(env, teamPrice, packPrice, webhookSecret string) {
	fmt.Printf("\n--- Fill the SSM parameters for %s ---\n", env)
	putSSM(env, "stripe-secret-key", "$STRIPE_SECRET_KEY")
	putSSM(env, "stripe-team-price-id", teamPrice)
	putSSM(env, "stripe-credit-price-id", packPrice)
	putSSM(env, "stripe-webhook-secret", signingSecret(webhookSecret))
	fmt.Println(redeploy)
}

// printSandboxSSM is printSSM for the sandbox. Only its two secrets are parameters. Its
// prices and its publishable key are no secrets, and are variables in Terraform.
func printSandboxSSM(env, webhookSecret string) {
	fmt.Printf("\n--- Fill the SSM parameters of the sandbox for %s ---\n", env)
	putSSM(env, "stripe-sandbox-secret-key", "$STRIPE_SECRET_KEY")
	putSSM(env, "stripe-sandbox-webhook-secret", signingSecret(webhookSecret))
	fmt.Println(redeploy)
}

const redeploy = "\nThen redeploy the server and worker so the tasks pick up the new values."

func putSSM(env, name, value string) {
	fmt.Printf("aws ssm put-parameter --overwrite --type SecureString --name /bowrain/%s/%s --value %s\n", env, name, value)
}

func signingSecret(revealed string) string {
	if revealed == "" {
		return "<signing secret from the Stripe dashboard>"
	}
	return revealed
}

func formatAmount(cents int64) string {
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

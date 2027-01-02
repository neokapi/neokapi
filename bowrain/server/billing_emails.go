package server

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/mailer"
)

// startBillingEmails starts the emails about billing that no request sends: the one
// before the end of a trial, those about credits that the worker spent, and the one that a
// subscription runs.
func (s *Server) startBillingEmails() {
	loop := s.billingEmailLoop()
	if loop == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		loop.Run(ctx)
	}()
	s.stopBillingEmails = func() {
		cancel()
		<-done
	}
}

// billingEmailLoop is nil when this server sends no emails about billing.
func (s *Server) billingEmailLoop() *billing.EmailLoop {
	if s.BillingHooks == nil || s.BillingHooks.Notifier == nil {
		return nil
	}
	if s.ownOrigin().linkFor(context.Background(), "emails about billing", "/") == "" {
		return nil
	}
	loop := &billing.EmailLoop{Notifier: s.BillingHooks.Notifier}
	if store, ok := s.BillingStore.(billing.CreditReminderStore); ok {
		loop.Credits = &billing.CreditReminder{Store: store, Hooks: s.BillingHooks}
	}
	// Without Stripe, no trial ends.
	if store, ok := s.BillingStore.(billing.TrialReminderStore); ok && (s.StripeClient != nil || s.sandboxAccount != nil) {
		loop.Trials = &billing.TrialReminder{Store: store, Send: s.sendTrialEnding}
	}
	return loop
}

// sendTrialEnding sends the owner of a workspace the end of its trial, what follows
// it, and the link to the Billing page.
func (s *Server) sendTrialEnding(ctx context.Context, t billing.EndingTrial) error {
	to, err := s.planEmailTo(ctx, t.WorkspaceID)
	if err != nil || to == nil {
		return err
	}
	// A plan that is sold by hand has no price to subscribe for.
	plan := t.Plan.Spec()
	if !plan.SelfServe() {
		plan = billing.DefaultTrialPlan.Spec()
	}
	return s.Mailer.SendTrialEnding(ctx, to.email, to.locale, mailer.TrialEndingData{
		WorkspaceName: to.workspace,
		EndDate:       mailDate(to.locale, t.EndsAt),
		Plan:          plan.Name,
		Price:         dollars(plan.PriceCents),
		NoMemberLimit: plan.MaxMembers == billing.Unlimited,
		BillingURL:    to.billingURL,
	})
}

// billingNotifier sends the emails about credits and payments, or is nil when this
// server sends no emails.
func (s *Server) billingNotifier() *billing.BillingNotifier {
	store, ok := s.BillingStore.(billing.NoticeStore)
	if !ok || s.Mailer == nil || s.AuthStore == nil {
		return nil
	}
	return &billing.BillingNotifier{Store: store, Mailer: billingMailer{s}}
}

// billingMailer implements billing.BillingMailer.
type billingMailer struct{ s *Server }

func (m billingMailer) SendCreditsLow(ctx context.Context, workspaceID string, used, total int64, next time.Time) error {
	to, err := m.s.planEmailTo(ctx, workspaceID)
	if err != nil || to == nil {
		return err
	}
	return m.s.Mailer.SendCreditsLow(ctx, to.email, to.locale, mailer.CreditsLowData{
		WorkspaceName: to.workspace,
		UsedPercent:   strconv.FormatInt(min(used*100/total, 100), 10),
		ResetDate:     mailDate(to.locale, next),
		BillingURL:    to.billingURL,
	})
}

func (m billingMailer) SendCreditsUsedUp(ctx context.Context, workspaceID string) error {
	to, err := m.s.planEmailTo(ctx, workspaceID)
	if err != nil || to == nil {
		return err
	}
	return m.s.Mailer.SendCreditsUsedUp(ctx, to.email, to.locale,
		mailer.PlanEmailData{WorkspaceName: to.workspace, BillingURL: to.billingURL})
}

func (m billingMailer) SendPaymentDue(ctx context.Context, workspaceID, email string) error {
	return m.toBuyer(ctx, workspaceID, email, m.s.Mailer.SendPaymentDue)
}

func (m billingMailer) SendPaymentConfirm(ctx context.Context, workspaceID, email string) error {
	return m.toBuyer(ctx, workspaceID, email, m.s.Mailer.SendPaymentConfirm)
}

// SendPurchase implements billing.BillingMailer. The confirmation of a withdrawal goes to
// the person who made it.
func (m billingMailer) SendPurchase(ctx context.Context, p billing.Purchase) error {
	to, err := m.s.planEmailTo(ctx, p.WorkspaceID)
	if err != nil || to == nil {
		return err
	}
	account := m.s.accountFor(&billing.Subscription{Sandbox: p.Sandbox})
	if account == nil {
		return nil
	}
	if p.WithdrawnAt != nil && p.WithdrawnBy != "" {
		by, err := m.s.AuthStore.GetUser(ctx, p.WithdrawnBy)
		if err != nil {
			return fmt.Errorf("read the person who withdrew: %w", err)
		}
		if by != nil && by.Email != "" {
			to.email, to.locale = by.Email, by.Locale
		}
	}
	store, ok := m.s.BillingStore.(billing.PurchaseStore)
	if !ok {
		return nil
	}
	w, err := account.client.WithdrawalOf(ctx, store, p)
	if err != nil {
		return err
	}
	data := to.purchase(p, w, formOf(to.locale))
	if inNorwegian(w.Country, to.locale) {
		data.Norwegian = new(to.purchase(p, w, norwegianForm))
	}
	if p.WithdrawnAt != nil {
		return m.s.Mailer.SendWithdrawal(ctx, to.email, to.locale, data)
	}
	return m.s.Mailer.SendPurchase(ctx, to.email, to.locale, data)
}

// purchase returns the values of the email that confirms a purchase or its withdrawal.
func (to planEmail) purchase(p billing.Purchase, w billing.Withdrawal, form mailForm) mailer.PurchaseData {
	data := mailer.PurchaseData{
		Kind:          string(p.Kind),
		WorkspaceName: to.workspace,
		BoughtOn:      form.day(p.BoughtAt),
		Credits:       form.number(billing.CreditPackCredits),
		Amount:        form.money(w.Paid, w.Currency),
		Plan:          p.Plan.Spec().Name,
		Price:         form.money(p.Plan.Spec().PriceCents, "usd"),
		WithdrawUntil: form.day(p.WithdrawUntil()),
		BillingURL:    to.billingURL,
	}
	if p.WithdrawnAt != nil {
		// Until the withdrawal is complete, it is what comes back.
		data.Amount = form.money(w.Amount, w.Currency)
		if p.Currency != "" {
			data.Amount = form.money(p.Refunded, p.Currency)
		}
		data.WithdrawnAt = form.moment(*p.WithdrawnAt)
	} else if p.Kind == billing.PurchaseTrial {
		data.TrialEnds = form.day(w.TrialEnds)
	}
	return data
}

// SendRunning implements billing.BillingMailer. The price and the days are the ones of this
// subscription in Stripe, because the price of a plan can change for new customers.
func (m billingMailer) SendRunning(ctx context.Context, r billing.RunningSubscription) error {
	to, err := m.s.planEmailTo(ctx, r.WorkspaceID)
	if err != nil || to == nil {
		return err
	}
	stripeAccount := m.s.accountFor(&billing.Subscription{Sandbox: r.Sandbox})
	if stripeAccount == nil {
		return nil
	}
	account, state, err := stripeAccount.client.AccountOf(ctx, r.CustomerID, r.SubscriptionID)
	if err != nil {
		return err
	}
	sub := account.Subscription
	if sub == nil || state.ID != r.SubscriptionID || sub.Status != "active" || sub.CancelAt != nil {
		return fmt.Errorf("subscription %s does not run in Stripe", r.SubscriptionID)
	}
	data := to.running(*sub, formOf(to.locale))
	if inNorwegian(state.Country, to.locale) {
		data.Norwegian = new(to.running(*sub, norwegianForm))
	}
	return m.s.Mailer.SendSubscriptionRunning(ctx, to.email, to.locale, data)
}

// running returns the values of the email that a subscription runs.
func (to planEmail) running(sub billing.AccountSubscription, form mailForm) mailer.SubscriptionRunningData {
	next := form.day(sub.PeriodEnd)
	if s := sub.Scheduled; s != nil {
		next += fmt.Sprintf(" (%s, %s)", s.Plan.Spec().Name, form.money(s.Amount, s.Currency))
	}
	return mailer.SubscriptionRunningData{
		WorkspaceName: to.workspace,
		Plan:          sub.Plan.Spec().Name,
		Price:         form.money(sub.Amount, sub.Currency),
		NextPayment:   next,
		BillingURL:    to.billingURL,
	}
}

// toBuyer sends an email about an unpaid invoice to its address.
func (m billingMailer) toBuyer(ctx context.Context, workspaceID, email string, send func(ctx context.Context, to, locale string, data mailer.PlanEmailData) error) error {
	ws, link, err := m.s.planEmailAbout(ctx, workspaceID)
	if err != nil || ws == nil {
		return err
	}
	// The buyer is often the owner, whose language is known.
	owner, err := (&ownerEmailResolver{authStore: m.s.AuthStore}).owner(ctx, workspaceID)
	if err != nil {
		return err
	}
	locale := ""
	if owner != nil && strings.EqualFold(owner.Email, email) {
		locale = owner.Locale
	}
	return send(ctx, email, locale, mailer.PlanEmailData{WorkspaceName: ws.Name, BillingURL: link})
}

// planEmail is what every email to the owner about the plan needs.
type planEmail struct {
	email, locale, workspace, billingURL string
}

// planEmailTo returns the owner and the workspace of an email about its plan. It is
// nil when there is nobody to write to: planEmailAbout has no workspace, or its owner
// has no address.
func (s *Server) planEmailTo(ctx context.Context, workspaceID string) (*planEmail, error) {
	ws, link, err := s.planEmailAbout(ctx, workspaceID)
	if err != nil || ws == nil {
		return nil, err
	}
	owner, err := (&ownerEmailResolver{authStore: s.AuthStore}).owner(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if owner == nil || owner.Email == "" {
		slog.WarnContext(ctx, "no address for an email about billing", "workspace", workspaceID)
		return nil, nil
	}
	return &planEmail{email: owner.Email, locale: owner.Locale, workspace: ws.Name, billingURL: link}, nil
}

// planEmailAbout returns the workspace of an email about its plan, and the link to its
// Billing page. The workspace is nil when it no longer exists, or when this server
// does not have its own address (BOWRAIN_APP_PUBLIC_URL).
func (s *Server) planEmailAbout(ctx context.Context, workspaceID string) (*platauth.Workspace, string, error) {
	ws, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, "", fmt.Errorf("read the workspace: %w", err)
	}
	if ws == nil {
		return nil, "", nil
	}
	link := s.ownOrigin().linkFor(ctx, "email about billing", applink.Billing(ws.Slug), "workspace", workspaceID)
	if link == "" {
		return nil, "", nil
	}
	return ws, link, nil
}

// mailDate is a day for the text of an email: with the name of the month in English,
// and in digits for every other language.
func mailDate(locale string, day time.Time) string {
	if locale == "" || strings.HasPrefix(strings.ToLower(locale), "en") {
		return day.UTC().Format("January 2, 2006")
	}
	return day.UTC().Format(time.DateOnly)
}

// money is an amount in the smallest unit of a currency for a text.
func money(amount int64, currency string) string {
	if currency == "" || strings.EqualFold(currency, "usd") {
		return dollars(amount)
	}
	return fmt.Sprintf("%d.%02d %s", amount/100, amount%100, strings.ToUpper(currency))
}

// digits is a number for a text, with a comma between the thousands.
func digits(n int64) string {
	out := strconv.FormatInt(n, 10)
	for i := len(out) - 3; i > 0; i -= 3 {
		out = out[:i] + "," + out[i:]
	}
	return out
}

// dollars is an amount of US cents for a text, without the cents when it has none.
func dollars(cents int64) string {
	if cents%100 == 0 {
		return fmt.Sprintf("$%d", cents/100)
	}
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

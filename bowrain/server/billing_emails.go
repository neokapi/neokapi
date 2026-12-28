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

// startTrialReminder starts the emails that owners get before their trial ends. A
// server without Stripe sends none, because no trial ends there.
func (s *Server) startTrialReminder() {
	store, ok := s.BillingStore.(billing.TrialReminderStore)
	if !ok || s.Mailer == nil || s.AuthStore == nil || s.StripeClient == nil {
		return
	}
	if s.ownOrigin().linkFor(context.Background(), "email before the end of a trial", "/") == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	reminder := &billing.TrialReminder{Store: store, Send: s.sendTrialEnding}
	go func() {
		defer close(done)
		reminder.Run(ctx)
	}()
	s.stopTrialReminder = func() {
		cancel()
		<-done
	}
}

// sendTrialEnding sends the owner of a workspace the end of its trial, what follows
// it, and the link to the Billing page.
func (s *Server) sendTrialEnding(ctx context.Context, t billing.EndingTrial) error {
	to, err := s.planEmailTo(ctx, t.WorkspaceID)
	if err != nil || to == nil {
		return err
	}
	return s.Mailer.SendTrialEnding(ctx, to.email, to.locale, mailer.TrialEndingData{
		WorkspaceName: to.workspace,
		EndDate:       mailDate(to.locale, t.EndsAt),
		Price:         dollars(billing.PriceCents[billing.PlanTeam]),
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

func (m billingMailer) SendCreditsLow(ctx context.Context, workspaceID string, used, total int64, resetAt time.Time) error {
	to, err := m.s.planEmailTo(ctx, workspaceID)
	if err != nil || to == nil {
		return err
	}
	return m.s.Mailer.SendCreditsLow(ctx, to.email, to.locale, mailer.CreditsLowData{
		WorkspaceName: to.workspace,
		UsedPercent:   strconv.FormatInt(min(used*100/total, 100), 10),
		ResetDate:     mailDate(to.locale, resetAt),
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
	return m.s.Mailer.SendPaymentDue(ctx, email, locale,
		mailer.PlanEmailData{WorkspaceName: ws.Name, BillingURL: link})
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

// dollars is an amount of US cents for a text, without the cents when it has none.
func dollars(cents int64) string {
	if cents%100 == 0 {
		return fmt.Sprintf("$%d", cents/100)
	}
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

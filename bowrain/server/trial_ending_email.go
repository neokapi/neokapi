package server

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/billing"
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
// it, and the link to the Billing page. A workspace that no longer exists, or whose
// owner has no address, gets none.
func (s *Server) sendTrialEnding(ctx context.Context, t billing.EndingTrial) error {
	ws, err := s.AuthStore.GetWorkspace(ctx, t.WorkspaceID)
	if err != nil {
		return fmt.Errorf("read the workspace: %w", err)
	}
	if ws == nil {
		return nil
	}
	owner, err := (&ownerEmailResolver{authStore: s.AuthStore}).owner(ctx, t.WorkspaceID)
	if err != nil {
		return err
	}
	if owner == nil || owner.Email == "" {
		slog.WarnContext(ctx, "no address for the email before the end of a trial", "workspace", t.WorkspaceID)
		return nil
	}
	return s.Mailer.SendTrialEnding(ctx, owner.Email, owner.Locale, mailer.TrialEndingData{
		WorkspaceName: ws.Name,
		EndDate:       mailDate(owner.Locale, t.EndsAt),
		Price:         dollars(billing.PriceCents[billing.PlanTeam]),
		BillingURL:    s.ownOrigin().link(applink.Billing(ws.Slug)),
	})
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

package billing

import (
	"context"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
)

// emailInterval is the time between two looks for emails about billing that are due.
// It is also the time until an email that was not sent is tried again.
const emailInterval = time.Hour

// EmailLoop sends the emails about billing that no request sends. It runs in the
// server, which has the mail settings and the address of the app.
type EmailLoop struct {
	// Trials is nil on a server where no trial ends.
	Trials  *TrialReminder
	Credits *CreditReminder
	// Purchases sends each confirmation that the request or the event did not send.
	Purchases *BillingNotifier
}

// Run looks for emails that are due, at once and then every hour, until ctx is
// canceled.
func (l *EmailLoop) Run(ctx context.Context) {
	ticker := time.NewTicker(emailInterval)
	defer ticker.Stop()
	for {
		if l.Trials != nil {
			_ = observe.Contain(ctx, "trial reminder", func() error {
				l.Trials.remind(ctx, time.Now())
				return nil
			})
		}
		if l.Credits != nil {
			_ = observe.Contain(ctx, "credit reminder", func() error {
				l.Credits.remind(ctx, time.Now())
				return nil
			})
		}
		if l.Purchases != nil {
			_ = observe.Contain(ctx, "purchase confirmations", func() error {
				l.Purchases.NotifyPurchases(ctx, "")
				return nil
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

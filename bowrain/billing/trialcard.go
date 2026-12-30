package billing

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"
)

// trialCardYears is how long a card counts after it has started a trial.
const trialCardYears = 1

// TrialCard returns what stays the same for the card of a subscription in every
// workspace and for every customer: a hash of Stripe's fingerprint of the number. A
// payment with Link has the fingerprint of the card behind it. The result is empty for a
// payment method that is not a card, such as Cash App.
//
// The fingerprint is the same only within one account of Stripe.
func (c *StripeClient) TrialCard(ctx context.Context, subscriptionID string) (string, error) {
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if err != nil {
		return "", err
	}
	pm := chargedCard(sub)
	if pm == nil || pm.Card == nil || pm.Card.Fingerprint == "" {
		return "", nil
	}
	sum := sha256.Sum256([]byte("card:" + pm.Card.Fingerprint))
	return hex.EncodeToString(sum[:]), nil
}

// takeTrialCard reports whether a card gives the credits of a trial to a workspace. The
// first workspace gets them, also when the event of Stripe is applied again. Of two
// workspaces at the same time, the key of the table gives one the credits. A trial
// without a known card gets none: its owner could start any number of them.
func takeTrialCard(ctx context.Context, tx *sql.Tx, workspaceID, card string) (bool, error) {
	if card == "" {
		return false, nil
	}
	return changes(ctx, tx,
		`INSERT INTO trial_cards AS c (card, workspace_id, created_at) VALUES ($1, $2, $3)
		 ON CONFLICT (card) DO UPDATE SET workspace_id = $2 WHERE c.workspace_id = $2`,
		card, workspaceID, time.Now().UTC())
}

// ForgetTrialCards deletes the cards that started their trial long enough before now.
func (s *PgBillingStore) ForgetTrialCards(ctx context.Context, now time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM trial_cards WHERE created_at < $1`, now.AddDate(-trialCardYears, 0, 0)); err != nil {
		return fmt.Errorf("forget the cards of earlier trials: %w", err)
	}
	return nil
}

// TrialCredits implements BillingStore.
func (s *PgBillingStore) TrialCredits(ctx context.Context, workspaceID string) (int64, error) {
	var credits int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(credits_total), 0) FROM credit_allocations WHERE workspace_id = $1 AND source = $2`,
		workspaceID, SourceTrial).Scan(&credits); err != nil {
		return 0, fmt.Errorf("read the trial credits: %w", err)
	}
	return credits, nil
}

package billing

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingBillingStore embeds mockBillingStore and records DeductCredits calls.
type recordingBillingStore struct {
	mockBillingStore

	deductedAmount int64
	deductedOp     string
	deductedRefID  string
	deductCalls    int
}

func (r *recordingBillingStore) DeductCredits(_ context.Context, _ string, amount int64, op string, refID string) error {
	r.deductCalls++
	r.deductedAmount = amount
	r.deductedOp = op
	r.deductedRefID = refID
	return r.err
}

func TestUsageHooks_DeductTokens(t *testing.T) {
	store := &recordingBillingStore{
		remaining: 50000,
	}
	h := &UsageHooks{
		Store: store,
	}

	ctx := t.Context()
	h.DeductTokens(ctx, "ws-1", 500, "ai_translation", "job-42")

	assert.Equal(t, 1, store.deductCalls)
	assert.Equal(t, TokensToCredits(500), store.deductedAmount)
	assert.Equal(t, "ai_translation", store.deductedOp)
	assert.Equal(t, "job-42", store.deductedRefID)
}

func TestUsageHooks_DeductTokens_NilReceiver(t *testing.T) {
	var h *UsageHooks
	require.NotPanics(t, func() {
		h.DeductTokens(t.Context(), "ws-1", 100, "op", "ref")
	})
}

func TestUsageHooks_DeductTokens_NilStore(t *testing.T) {
	h := &UsageHooks{Store: nil}
	require.NotPanics(t, func() {
		h.DeductTokens(t.Context(), "ws-1", 100, "op", "ref")
	})
}

func TestUsageHooks_DeductContainerTime(t *testing.T) {
	store := &recordingBillingStore{
		remaining: 50000,
	}
	h := &UsageHooks{
		Store: store,
	}

	dur := 30 * time.Second
	ctx := t.Context()
	h.DeductContainerTime(ctx, "ws-2", dur, "run-99")

	assert.Equal(t, 1, store.deductCalls)
	assert.Equal(t, ContainerTimeCredits(dur), store.deductedAmount)
	assert.Equal(t, OpAutomationRun, store.deductedOp)
	assert.Equal(t, "run-99", store.deductedRefID)
}

func TestUsageHooks_DeductContainerTime_NilReceiver(t *testing.T) {
	var h *UsageHooks
	require.NotPanics(t, func() {
		h.DeductContainerTime(t.Context(), "ws-1", 5*time.Second, "ref")
	})
}

// Each AI call deducts credits. The owner gets one email about credits that are nearly
// used up, and one when none are left.
func TestUsageHooks_CheckCreditThresholds_OneEmailForManyCalls(t *testing.T) {
	for want, remaining := range map[string]int64{
		"low ws":     100, // 1000 of 1100 credits are used
		"used up ws": 0,
	} {
		mails := &sentEmails{}
		h := &UsageHooks{Store: &recordingBillingStore{remaining: remaining}, Notifier: notifierOf(mails)}
		for range 5 {
			h.DeductTokens(t.Context(), "ws", 10, "ai_fix", "ref-1")
		}
		assert.Equal(t, []string{want}, mails.sent)
	}
}

func TestUsageHooks_CheckCreditThresholds_NoNotifier(t *testing.T) {
	store := &recordingBillingStore{
		remaining: 0,
	}
	h := &UsageHooks{
		Store:    store,
		Notifier: nil, // no notifier
	}

	require.NotPanics(t, func() {
		h.DeductTokens(t.Context(), "ws-1", 10, "op", "ref")
	})
	// DeductCredits should still have been called.
	assert.Equal(t, 1, store.deductCalls)
}

// thresholdFakeStore decouples the plan-only allocation from the full spendable
// balance so the MINOR-7 case can be expressed: a depleted monthly plan bucket
// while purchased credits keep CheckCredits positive. It embeds BillingStore so
// only the methods checkCreditThresholds calls are provided.
type thresholdFakeStore struct {
	BillingStore
	alloc          *CreditAllocation
	checkRemaining int64
}

func (f *thresholdFakeStore) GetCurrentAllocation(context.Context, string) (*CreditAllocation, error) {
	return f.alloc, nil
}

func (f *thresholdFakeStore) GetSubscription(context.Context, string) (*Subscription, error) {
	return &Subscription{WorkspaceID: "ws-1", Plan: PlanTeam, Status: "active", SeatCount: 1}, nil
}

func (f *thresholdFakeStore) CheckCredits(context.Context, string) (int64, error) {
	return f.checkRemaining, nil
}

// TestUsageHooks_CheckCreditThresholds_PurchasedSuppressesExhaustion is the
// MINOR-7 regression: when the monthly PLAN bucket is fully consumed but
// purchased credits keep the spendable balance positive, the workspace must not
// be told it is out of credits. Exhaustion is judged on CheckCredits (plan +
// trial + purchased), not the plan-only allocation.
func TestUsageHooks_CheckCreditThresholds_PurchasedSuppressesExhaustion(t *testing.T) {
	mails := &sentEmails{}
	h := &UsageHooks{
		Store: &thresholdFakeStore{
			alloc:          &CreditAllocation{CreditsTotal: 50_000, CreditsUsed: 50_000}, // plan drained
			checkRemaining: 500_000,                                                      // purchased still spendable
		},
		Notifier: notifierOf(mails),
	}

	h.checkCreditThresholds(t.Context(), "ws-1")

	assert.Equal(t, []string{"low ws-1"}, mails.sent, "purchased credits are left")
}

// TestUsageHooks_CheckCreditThresholds_ExhaustedOnZeroSpendable verifies the
// exhausted notice still fires when the full spendable balance is zero.
func TestUsageHooks_CheckCreditThresholds_ExhaustedOnZeroSpendable(t *testing.T) {
	mails := &sentEmails{}
	h := &UsageHooks{
		Store: &thresholdFakeStore{
			alloc:          &CreditAllocation{CreditsTotal: 50_000, CreditsUsed: 50_000},
			checkRemaining: 0,
		},
		Notifier: notifierOf(mails),
	}

	h.checkCreditThresholds(t.Context(), "ws-1")

	assert.Equal(t, []string{"used up ws-1"}, mails.sent)
}

func TestUsageHooks_ReportMeter_NilStripe(t *testing.T) {
	store := &recordingBillingStore{
		remaining: 50000,
	}
	h := &UsageHooks{
		Store:  store,
		Stripe: nil, // nil Stripe client
	}

	require.NotPanics(t, func() {
		h.DeductTokens(t.Context(), "ws-1", 100, "ai_translation", "ref")
	})
	require.NotPanics(t, func() {
		h.DeductContainerTime(t.Context(), "ws-1", 10*time.Second, "ref")
	})
}

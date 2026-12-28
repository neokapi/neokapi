package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// trialRecordingStore embeds mockBillingStore and records the calls of StartTrial.
type trialRecordingStore struct {
	mockBillingStore

	trials         []*Subscription
	credits        []int64
	startErr       error
	recordedEvts   []*BillingEvent
	grantedCredits []creditGrant
}

type creditGrant struct {
	workspaceID string
	amount      int64
	source      string
}

func (s *trialRecordingStore) StartTrial(_ context.Context, _ string, sub *Subscription, credits int64) (bool, error) {
	s.trials, s.credits = append(s.trials, sub), append(s.credits, credits)
	return s.startErr == nil, s.startErr
}

func (s *trialRecordingStore) RecordBillingEvent(_ context.Context, evt *BillingEvent) error {
	s.recordedEvts = append(s.recordedEvts, evt)
	return nil
}

func (s *trialRecordingStore) GetCurrentAllocation(_ context.Context, _ string) (*CreditAllocation, error) {
	// Simulate no existing allocation, so a credit grant would be observable
	// in grantedCredits if StartTrial (wrongly) made one.
	return nil, errors.New("no allocation")
}

func (s *trialRecordingStore) GrantCredits(_ context.Context, workspaceID string, amount int64, source string) error {
	s.grantedCredits = append(s.grantedCredits, creditGrant{
		workspaceID: workspaceID,
		amount:      amount,
		source:      source,
	})
	return nil
}

// planRecorder is a WorkspacePlanSyncer that keeps the plans it wrote.
type planRecorder struct{ plans []string }

func (p *planRecorder) SyncWorkspacePlan(_ context.Context, workspaceID, plan, _ string) error {
	p.plans = append(p.plans, workspaceID+"="+plan)
	return nil
}

func TestStartTrial(t *testing.T) {
	store, plans := &trialRecordingStore{}, &planRecorder{}

	require.True(t, StartTrial(t.Context(), store, "u-1", "ws-1", NewTrial("team", 30), plans))

	require.Len(t, store.trials, 1)
	sub := store.trials[0]
	assert.Equal(t, "ws-1", sub.WorkspaceID)
	assert.Equal(t, PlanTeam, sub.Plan)
	assert.Equal(t, "trialing", sub.Status)
	assert.Equal(t, 1, sub.SeatCount)
	require.NotNil(t, sub.TrialEndsAt)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 30), *sub.TrialEndsAt, time.Minute)
	assert.Empty(t, sub.StripeCustomerID)
	assert.Empty(t, sub.StripeSubscriptionID)
	assert.Equal(t, []string{"ws-1=team"}, plans.plans)
	assert.Equal(t, []int64{FreeTrialGrantCredits}, store.credits)
	assert.Empty(t, store.grantedCredits, "a trial has the features of its plan and not its monthly credits")
	require.Len(t, store.recordedEvts, 1)
	assert.Equal(t, "ws-1", store.recordedEvts[0].WorkspaceID)
	assert.Equal(t, "trial_started", store.recordedEvts[0].EventType)
	assert.Equal(t, "30-day team trial activated", store.recordedEvts[0].Detail)
}

// Without a trial the workspace stays on Free, and nothing reports a trial.
func TestStartTrial_NotStarted(t *testing.T) {
	store, plans := &trialRecordingStore{startErr: errors.New("no database")}, &planRecorder{}
	assert.False(t, StartTrial(t.Context(), store, "u-1", "ws-1", NewTrial("", 0), plans))
	assert.False(t, StartTrial(t.Context(), store, "", "ws-1", NewTrial("", 0), plans), "nobody created it")
	assert.False(t, StartTrial(t.Context(), nil, "u-1", "ws-1", NewTrial("", 0), plans), "a server without billing")
	assert.Empty(t, plans.plans)
	assert.Empty(t, store.recordedEvts)
}

func TestNewTrial(t *testing.T) {
	assert.Equal(t, Trial{Plan: PlanEnterprise, Days: 5}, NewTrial("enterprise", 5))
	assert.Equal(t, Trial{Plan: PlanTeam, Days: 14}, NewTrial("pro", 0), "a setting that cannot be used")
}

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// ownedWorkspaceStore has one workspace with a member and its owner.
type ownedWorkspaceStore struct {
	*onboardingAuthStore
	workspace *platauth.Workspace
	members   []*platauth.Membership
}

func (s *ownedWorkspaceStore) GetWorkspace(context.Context, string) (*platauth.Workspace, error) {
	return s.workspace, nil
}

func (s *ownedWorkspaceStore) ListMembers(context.Context, string) ([]*platauth.Membership, error) {
	return s.members, nil
}

// billingEmailHarness is a server with the workspace "Acme & Co", which Dana owns.
func billingEmailHarness(t *testing.T) (*welcomeHarness, *ownedWorkspaceStore) {
	t.Helper()
	h := newWelcomeHarness(t)
	h.store.users["u-member"] = &platauth.User{ID: "u-member", Email: "sam@example.test"}
	store := &ownedWorkspaceStore{
		onboardingAuthStore: h.store,
		workspace:           &platauth.Workspace{ID: "ws", Slug: "acme", Name: "Acme & Co"},
		members: []*platauth.Membership{
			{UserID: "u-member", Role: platauth.RoleMember},
			{UserID: "u-new", Role: platauth.RoleOwner},
		},
	}
	h.srv.AuthStore = store
	return h, store
}

func TestCreditAndPaymentEmails(t *testing.T) {
	h, store := billingEmailHarness(t)
	h.store.users["u-new"].Locale = "nb-NO"
	mails := billingMailer{h.srv}
	reset := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)

	require.NoError(t, mails.SendCreditsLow(t.Context(), "ws", 2_460_000, 3_000_000, reset))
	require.NoError(t, mails.SendCreditsUsedUp(t.Context(), "ws"))
	require.NoError(t, mails.SendPaymentDue(t.Context(), "ws", "books@example.test"))
	require.NoError(t, mails.SendPaymentConfirm(t.Context(), "ws", "books@example.test"))

	sent := h.sends.messages()
	require.Len(t, sent, 4)
	assert.Equal(t, "dana@example.test", sent[0].to, "the owner gets it")
	assert.Regexp(t, `82(<!-- -->)?%`, sent[0].body)
	assert.Contains(t, sent[0].body, "2027-02-01")
	assert.Equal(t, "dana@example.test", sent[1].to, "the owner gets it")
	assert.Equal(t, "books@example.test", sent[2].to, "the buyer gets it")
	assert.Equal(t, "books@example.test", sent[3].to, "the buyer gets it")
	assert.Contains(t, sent[3].subject, "Confirm your payment")
	for _, mail := range sent {
		assert.Contains(t, mail.subject, "Acme & Co")
		assert.Contains(t, mail.body, `href="https://app.example.test/acme/settings/billing"`)
		assert.NotContains(t, mail.body, "app.bowrain.cloud")
	}

	// The buyer gets the email also when the owner has no address.
	h.store.users["u-new"].Email = ""
	require.NoError(t, mails.SendCreditsUsedUp(t.Context(), "ws"))
	require.NoError(t, mails.SendPaymentDue(t.Context(), "ws", "books@example.test"))
	assert.Len(t, h.sends.messages(), 5)

	store.workspace = nil
	require.NoError(t, mails.SendPaymentDue(t.Context(), "ws", "books@example.test"))
	assert.Len(t, h.sends.messages(), 5)
}

func TestTrialEndingEmail(t *testing.T) {
	h, store := billingEmailHarness(t)
	trial := billing.EndingTrial{WorkspaceID: "ws", EndsAt: time.Date(2027, 1, 11, 23, 30, 0, 0, time.UTC)}

	require.NoError(t, h.srv.sendTrialEnding(t.Context(), trial))
	require.Len(t, h.sends.messages(), 1)
	mail := h.sends.messages()[0]
	assert.Equal(t, "dana@example.test", mail.to, "the owner gets it")
	assert.Equal(t, "Your trial ends on January 11, 2027 (Acme & Co)", mail.subject)
	assert.Contains(t, mail.body, "Acme &amp; Co")
	assert.Contains(t, mail.body, "$49")
	assert.Contains(t, mail.body, `href="https://app.example.test/acme/settings/billing"`)
	assert.Contains(t, mail.body, "Everybody in the workspace is included.")
	assert.NotContains(t, mail.body, "{{")

	// Pro is for one person.
	trial.Plan = billing.PlanPro
	require.NoError(t, h.srv.sendTrialEnding(t.Context(), trial))
	mail = h.sends.messages()[1]
	assert.Contains(t, mail.body, "$9")
	assert.NotContains(t, mail.body, "Everybody")
	trial.Plan = billing.PlanTeam

	// The month has no English name in another language.
	h.store.users["u-new"].Locale = "nb-NO"
	require.NoError(t, h.srv.sendTrialEnding(t.Context(), trial))
	assert.Contains(t, h.sends.messages()[2].subject, "2027-01-11")

	// Nobody to write to is no failure that a later look could repair.
	store.workspace = nil
	require.NoError(t, h.srv.sendTrialEnding(t.Context(), trial))
	assert.Len(t, h.sends.messages(), 3)
}

// The worker has no mail settings, so a server with them sends its emails also when it
// takes no payment.
func TestBillingEmailLoop(t *testing.T) {
	h, _ := billingEmailHarness(t)
	s := h.srv
	s.BillingStore = &billing.PgBillingStore{}
	assert.Nil(t, s.billingEmailLoop(), "without the hooks of the server")

	s.BillingHooks = &billing.UsageHooks{Store: s.BillingStore, Notifier: s.billingNotifier()}
	loop := s.billingEmailLoop()
	require.NotNil(t, loop)
	assert.NotNil(t, loop.Credits)
	assert.Nil(t, loop.Trials, "without Stripe, no trial ends")

	s.StripeClient = billing.NewStripeClient("sk_test_none")
	loop = s.billingEmailLoop()
	assert.NotNil(t, loop.Credits)
	assert.NotNil(t, loop.Trials)

	s.Config.AppPublicURL = ""
	assert.Nil(t, s.billingEmailLoop(), "an email needs the address of the app")
	s.Config.AppPublicURL = "https://app.example.test"

	s.Mailer = nil
	s.BillingHooks.Notifier = s.billingNotifier()
	assert.Nil(t, s.billingEmailLoop(), "without mail settings")
}

func TestDollars(t *testing.T) {
	assert.Equal(t, "$20", dollars(2000))
	assert.Equal(t, "$20.50", dollars(2050))
	assert.Equal(t, "$0.05", dollars(5))
}

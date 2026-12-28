package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// signUps is a server on a new database, for people who sign up.
type signUps struct {
	*Server
	received func() string
}

func newSignUps(t *testing.T) signUps {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.DatabaseURL = pgtest.NewEmptyDatabase(t)
	srv := shutdownOnCleanup(t, NewServer(cfg))
	require.NoError(t, srv.StartupError())
	address, received := postHogStandIn(t)
	client, err := analytics.NewPostHogClient("phc_test", address)
	require.NoError(t, err)
	srv.PostHogClient = client
	return signUps{srv, received}
}

// person creates an account and returns its token.
func (s signUps) person(t *testing.T, name string) string {
	t.Helper()
	u := &platauth.User{ID: name, Email: name + "@fernwell.test", Name: name}
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), u))
	token, err := platauth.GenerateToken(u, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	return token
}

// onboard sends the form of the sign-up and returns the personal workspace.
func (s signUps) onboard(t *testing.T, token, slug string) map[string]any {
	t.Helper()
	code, body := postJSON(t, s.GetEcho(), token, "/api/v1/auth/me/onboarding", fmt.Sprintf(`{"slug":%q}`, slug))
	require.Equal(t, http.StatusOK, code, "%v", body)
	return body
}

// create creates a workspace and returns it.
func (s signUps) create(t *testing.T, token, slug string) map[string]any {
	t.Helper()
	code, body := postJSON(t, s.GetEcho(), token, "/api/v1/workspaces", fmt.Sprintf(`{"name":"New","slug":%q}`, slug))
	require.Equal(t, http.StatusCreated, code, "%v", body)
	return body
}

func (s signUps) subscription(t *testing.T, w map[string]any) *billing.Subscription {
	t.Helper()
	sub, err := s.BillingStore.GetSubscription(t.Context(), w["id"].(string))
	require.NoError(t, err)
	return sub
}

func (s signUps) assertTrial(t *testing.T, w map[string]any) {
	t.Helper()
	assert.Equal(t, "team", w["plan"], "the answer has the plan")
	sub := s.subscription(t, w)
	assert.Equal(t, billing.PlanTeam, sub.Plan)
	assert.Equal(t, "trialing", sub.Status)
	require.NotNil(t, sub.TrialEndsAt)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), *sub.TrialEndsAt, time.Minute)
	s.assertCredits(t, w)
}

func (s signUps) assertFree(t *testing.T, w map[string]any) {
	t.Helper()
	assert.Equal(t, "free", w["plan"])
	stored, err := s.AuthStore.GetWorkspace(t.Context(), w["id"].(string))
	require.NoError(t, err)
	assert.Equal(t, "free", stored.Plan)
	if sub, err := s.BillingStore.GetSubscription(t.Context(), w["id"].(string)); err == nil {
		assert.Equal(t, billing.PlanFree, sub.Plan)
	}
	s.assertCredits(t, w)
}

// assertCredits checks the one-time credits, which every workspace has once.
func (s signUps) assertCredits(t *testing.T, w map[string]any) {
	t.Helper()
	credits, err := s.BillingStore.CheckCredits(t.Context(), w["id"].(string))
	require.NoError(t, err)
	assert.Equal(t, int64(billing.FreeTrialGrantCredits), credits)
}

// assertTrials checks how many trials were reported. Call it last: it closes the
// client that sends the events.
func (s signUps) assertTrials(t *testing.T, want int) {
	t.Helper()
	require.NoError(t, s.PostHogClient.Close())
	assert.Equal(t, want, strings.Count(s.received(), `"event":"`+analytics.EventTrialStarted+`"`))
}

// The workspace of the sign-up has the trial of the account, and the next one
// starts on Free.
func TestTrial_SignUpThenSecondWorkspace(t *testing.T) {
	s := newSignUps(t)
	kari := s.person(t, "kari")

	own := s.onboard(t, kari, "kari")
	s.assertTrial(t, own)
	s.assertFree(t, s.create(t, kari, "fernwell"))

	s.assertTrials(t, 1)
}

// Somebody who only accepted an invitation has the trial in the first workspace
// that they create. When it is deleted, the next one starts on Free, and so does
// the workspace of a later sign-up form.
func TestTrial_FirstCreatedThenDeleted(t *testing.T) {
	s := newSignUps(t)
	own := s.onboard(t, s.person(t, "kari"), "kari")
	ola := s.person(t, "ola")
	require.NoError(t, s.AuthStore.AddMember(t.Context(), own["id"].(string), "ola", platauth.RoleMember))

	first := s.create(t, ola, "fernwell")
	s.assertTrial(t, first)
	require.NoError(t, s.AuthStore.DeleteWorkspace(t.Context(), first["id"].(string)))

	s.assertFree(t, s.create(t, ola, "northwind"))
	s.assertFree(t, s.onboard(t, ola, "ola"))
	s.assertTrials(t, 2)
}

// The sign-up form can arrive again. It starts no second trial after the first one
// has ended, and changes no plan that the workspace pays for.
func TestTrial_OnboardingAgain(t *testing.T) {
	s := newSignUps(t)
	kari := s.person(t, "kari")
	own := s.onboard(t, kari, "kari")

	_, err := s.BillingStore.(*billing.PgBillingStore).ExpireTrials(t.Context(), time.Now().AddDate(0, 0, 15), 10)
	require.NoError(t, err)
	s.assertFree(t, s.onboard(t, kari, "kari"))

	paid := s.subscription(t, own)
	paid.Plan, paid.Status, paid.SeatCount, paid.StripeSubscriptionID = billing.PlanTeam, "active", 4, "sub_1"
	require.NoError(t, s.BillingStore.UpsertSubscription(t.Context(), paid))
	require.NoError(t, s.planSyncer().SyncWorkspacePlan(t.Context(), own["id"].(string), "team", ""))
	assert.Equal(t, "team", s.onboard(t, kari, "kari")["plan"])
	after := s.subscription(t, own)
	assert.Equal(t, "active", after.Status)
	assert.Equal(t, 4, after.SeatCount)
	assert.Nil(t, after.TrialEndsAt)
	s.assertTrials(t, 1)
}

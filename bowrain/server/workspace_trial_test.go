package server

import (
	"database/sql"
	"fmt"
	"net/http"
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
	sent func() []map[string]any
}

func newSignUps(t *testing.T, change ...func(*Config)) signUps {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.DatabaseURL = pgtest.NewEmptyDatabase(t)
	for _, c := range change {
		c(&cfg)
	}
	srv := shutdownOnCleanup(t, NewServer(cfg))
	require.NoError(t, srv.StartupError())
	return signUps{srv, sentToPostHog(t, srv)}
}

// person creates an account that said yes to usage data, and returns its token.
func (s signUps) person(t *testing.T, name string) string {
	t.Helper()
	u := &platauth.User{ID: name, Email: name + "@fernwell.test", Name: name}
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), u))
	require.NoError(t, s.usageData().AnswerUsageData(t.Context(), u.ID, true))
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

// assertTrial checks the workspace that has the trial and the credits of its account.
func (s signUps) assertTrial(t *testing.T, w map[string]any) {
	t.Helper()
	s.assertInTrial(t, w)
	s.assertCredits(t, w, billing.FreeTrialGrantCredits)
}

// assertFurther checks a further workspace of an account while payment is closed: it
// is in a trial, and it has no credits.
func (s signUps) assertFurther(t *testing.T, w map[string]any) {
	t.Helper()
	s.assertInTrial(t, w)
	s.assertCredits(t, w, 0)
}

func (s signUps) assertInTrial(t *testing.T, w map[string]any) {
	t.Helper()
	assert.Equal(t, "team", w["plan"], "the answer has the plan")
	sub := s.subscription(t, w)
	assert.Equal(t, billing.PlanTeam, sub.Plan)
	assert.Equal(t, "trialing", sub.Status)
	require.NotNil(t, sub.TrialEndsAt)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 14), *sub.TrialEndsAt, time.Minute)
}

// assertFree checks a workspace without a plan with what is left of its credits.
func (s signUps) assertFree(t *testing.T, w map[string]any, credits int64) {
	t.Helper()
	assert.Equal(t, "free", w["plan"])
	stored, err := s.AuthStore.GetWorkspace(t.Context(), w["id"].(string))
	require.NoError(t, err)
	assert.Equal(t, "free", stored.Plan)
	if sub, err := s.BillingStore.GetSubscription(t.Context(), w["id"].(string)); err == nil {
		assert.Equal(t, billing.PlanNone, sub.Plan)
	}
	s.assertCredits(t, w, credits)
}

// assertCredits checks the credits of a workspace, also after a request in it.
func (s signUps) assertCredits(t *testing.T, w map[string]any, want int64) {
	t.Helper()
	for range 2 {
		credits, err := s.BillingStore.CheckCredits(t.Context(), w["id"].(string))
		require.NoError(t, err)
		assert.Equal(t, want, credits)
		s.open(t, w)
	}
}

// open reads a workspace as its owner.
func (s signUps) open(t *testing.T, w map[string]any) {
	t.Helper()
	members, err := s.AuthStore.ListMembers(t.Context(), w["id"].(string))
	require.NoError(t, err)
	owner, err := s.AuthStore.GetUser(t.Context(), members[0].UserID)
	require.NoError(t, err)
	token, err := platauth.GenerateToken(owner, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	rec := membersRequest(t, s.Server, http.MethodGet, "/api/v1/"+w["slug"].(string), token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// assertTrials checks how many trials were reported since the last call.
func (s signUps) assertTrials(t *testing.T, want int) {
	t.Helper()
	started := 0
	for _, event := range s.sent() {
		if event["event"] == analytics.EventTrialStarted {
			started++
		}
	}
	assert.Equal(t, want, started)
}

// While payment is closed, the workspace of the sign-up has a trial with the credits of
// the account, and a further one has a trial without credits. Once payment is open, a
// new workspace has no plan, and the first one of an account can start its trial.
func TestTrial_SignUpThenSecondWorkspace(t *testing.T) {
	s := newSignUps(t, withStripe(t))
	kari := s.person(t, "kari")

	own := s.onboard(t, kari, "kari")
	s.assertTrial(t, own)
	s.assertFurther(t, s.create(t, kari, "fernwell"))

	s.openPayment(t)
	s.assertFree(t, s.create(t, kari, "northwind"), 0)
	olas := s.onboard(t, s.person(t, "ola"), "ola")
	s.assertFree(t, olas, 0)
	assert.Equal(t, billing.StatusTrialOffered, s.subscription(t, olas).Status)
	s.assertTrials(t, 1)
}

// When the trial and the credits of a new workspace could not be written, the next
// request writes them.
func TestTrial_WrittenByTheNextRequest(t *testing.T) {
	s := newSignUps(t)
	kari := s.person(t, "kari")
	mend := hideTable(t, s.Server, "credit_ledger")
	own := s.create(t, kari, "fernwell")
	assert.Equal(t, "free", own["plan"])
	mend()

	s.open(t, own)

	own["plan"] = "team"
	s.assertTrial(t, own)
	s.assertFurther(t, s.create(t, kari, "northwind"))
	s.assertTrials(t, 1)
}

// On a server that gives every workspace its plan, the credits are not limited to
// one workspace of an account.
func TestTrial_NoneOnAServerWithAPlan(t *testing.T) {
	s := newSignUps(t)
	s.Config.WorkspacePlan = billing.PlanNone
	kari := s.person(t, "kari")

	s.assertFree(t, s.onboard(t, kari, "kari"), billing.FreeTrialGrantCredits)
	s.assertFree(t, s.create(t, kari, "fernwell"), billing.FreeTrialGrantCredits)
	s.assertTrials(t, 0)
}

// Somebody who only accepted an invitation can start the trial in the first workspace
// that they create. When that one is deleted before, the next one has the offer. The
// workspace of a later sign-up form has none.
func TestTrial_FirstCreatedThenDeleted(t *testing.T) {
	s := newSignUps(t, withStripe(t))
	s.openPayment(t)
	own := s.onboard(t, s.person(t, "kari"), "kari")
	ola := s.person(t, "ola")
	require.NoError(t, s.AuthStore.AddMember(t.Context(), own["id"].(string), "ola", platauth.RoleMember))

	first := s.create(t, ola, "fernwell")
	assert.Equal(t, billing.StatusTrialOffered, s.subscription(t, first).Status)
	require.NoError(t, s.AuthStore.DeleteWorkspace(t.Context(), first["id"].(string), "ola"))

	second := s.create(t, ola, "northwind")
	s.assertFree(t, second, 0)
	assert.Equal(t, billing.StatusTrialOffered, s.subscription(t, second).Status)
	third := s.onboard(t, ola, "ola")
	s.assertFree(t, third, 0)
	_, err := s.BillingStore.GetSubscription(t.Context(), third["id"].(string))
	require.ErrorIs(t, err, sql.ErrNoRows)
	s.assertTrials(t, 0)
}

// The sign-up form can arrive again. It starts no second trial after the first one
// has ended, and changes no plan that the workspace pays for.
func TestTrial_OnboardingAgain(t *testing.T) {
	s := newSignUps(t, withStripe(t))
	kari := s.person(t, "kari")
	own := s.onboard(t, kari, "kari")
	s.openPayment(t)

	_, err := s.BillingStore.(*billing.PgBillingStore).ExpireTrials(t.Context(), time.Now().AddDate(0, 0, 15), 10)
	require.NoError(t, err)
	s.assertFree(t, s.onboard(t, kari, "kari"), billing.FreeTrialGrantCredits)

	paid := s.subscription(t, own)
	paid.Plan, paid.Status, paid.SeatCount, paid.StripeSubscriptionID = billing.PlanTeam, "active", 4, "sub_1"
	require.NoError(t, s.BillingStore.UpsertSubscription(t.Context(), paid))
	require.NoError(t, s.planSyncer().SyncWorkspacePlan(t.Context(), own["id"].(string), "team", ""))
	assert.Equal(t, "team", s.onboard(t, kari, "kari")["plan"])
	after := s.subscription(t, own)
	assert.Equal(t, "active", after.Status)
	assert.Equal(t, 4, after.SeatCount)
	assert.Equal(t, "sub_1", after.StripeSubscriptionID)
	s.assertTrials(t, 1)
}

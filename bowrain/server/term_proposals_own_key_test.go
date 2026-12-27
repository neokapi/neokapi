package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// ownKey answers a workspace's lookup with a saved provider of the type.
func ownKey(typ aiprovider.ProviderID) func(context.Context, string) (bstore.ProviderConfig, error) {
	return func(context.Context, string) (bstore.ProviderConfig, error) {
		return bstore.ProviderConfig{ID: "cfg-own", Type: string(typ), Model: "own-model"}, nil
	}
}

// spentQuota is an AI limit with nothing left.
type spentQuota struct{ jobs.QuotaStore }

func (spentQuota) CheckQuota(context.Context, string) (int64, error) { return 0, nil }

// A workspace with an AI key of its own gets its terms proposed with no
// credits, and on a server with no AI provider. A term scan runs on the
// platform's provider, so it still waits.
func TestAutoPropose_OnTheWorkspaceKey(t *testing.T) {
	s, wsID, q := newAutoScanHarness(t)
	s.BillingStore = zeroCreditBillingStore{}
	projID := emptyProject(t, s, wsID)
	addConcept(t, s, keptConcept("c-flow", "flowgraph"))

	assert.Empty(t, s.maybeProposeTerms(t.Context(), projID, "rc"), "no key and no credits")
	assert.Equal(t, scanWaitingCredits, readPlan(t, s, wsID, projID).Context.ProposalsWaiting)

	s.latestProviderConfig = ownKey(aiprovider.OpenAI)
	assert.Empty(t, readPlan(t, s, wsID, projID).Context.ProposalsWaiting)
	require.NotEmpty(t, s.maybeProposeTerms(t.Context(), projID, "rc"))
	req, ok := queuedJob(t, s, q)
	require.True(t, ok)
	assert.NotNil(t, req.TermProposals)

	reason, _ := s.termScanBlocked(t.Context(), wsID, "rc")
	assert.Equal(t, scanWaitingCredits, reason)
	s.PlatformConfig = platformconfig.NewService(nil, platformconfig.Defaults{})
	reason, _ = s.termProposalsBlocked(t.Context(), wsID, "rc")
	assert.Empty(t, reason, "the platform's provider is not needed")
}

// The AI limit holds a job on the workspace's own key, unless the provider
// costs nothing.
func TestTermProposalsBlocked_TheAILimitOnTheWorkspaceKey(t *testing.T) {
	s := &Server{QuotaStore: spentQuota{}, latestProviderConfig: ownKey(aiprovider.OpenAI)}
	reason, resets := s.termProposalsBlocked(t.Context(), "ws-1", "acme")
	assert.Equal(t, scanWaitingQuota, reason)
	assert.False(t, resets.IsZero())

	s.latestProviderConfig = ownKey(aiprovider.PseudoAI)
	reason, _ = s.termProposalsBlocked(t.Context(), "ws-1", "acme")
	assert.Empty(t, reason)
}

// The plan shows why a proposal job failed on the workspace's own provider.
// Any other failure stays out of the plan.
func TestPlanProposals_ShowsAFailureOfTheWorkspaceKey(t *testing.T) {
	s, wsID, _ := newAutoScanHarness(t)
	s.latestProviderConfig = ownKey(aiprovider.OpenAI)
	projID := emptyProject(t, s, wsID)
	addConcept(t, s, keptConcept("c-flow", "flowgraph"))
	fail := func(class resilience.FailureClass, text string) {
		t.Helper()
		jobID := s.maybeProposeTerms(t.Context(), projID, "rc")
		require.NotEmpty(t, jobID)
		claimed, epoch, err := s.ContextScanStore.ClaimContextScanJob(t.Context(), jobID)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, s.ContextScanStore.SetContextScanErrorClass(t.Context(), jobID, epoch, string(class)))
		_, err = s.ContextScanStore.FailContextScanJob(t.Context(), jobID, epoch, text)
		require.NoError(t, err)
	}
	fail(resilience.FailureWorkspaceAI, `openai: API error 401: {"error":{"code":"invalid_api_key"}}`)
	plan := readPlan(t, s, wsID, projID)
	require.NotNil(t, plan.Context.Proposals)
	assert.Equal(t, resilience.ReasonWorkspaceAI, plan.Context.Proposals.Error)

	fail(resilience.FailureOwn, "the project could not be read")
	assert.Empty(t, readPlan(t, s, wsID, projID).Context.Proposals.Error)
}

// A person can start the job in a workspace with a key of its own and no
// credits: neither the route's guard nor the handler stops it.
func TestProposeTermTranslations_OnTheWorkspaceKey(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	q := wireTermProposalJobs(t, srv)
	srv.BillingStore = zeroCreditBillingStore{}
	pid := seedDecideParity(t, e, cs)
	require.Equal(t, http.StatusPaymentRequired, decideRoute(t, e, http.MethodPost, pid, "/context/term-proposals", nil, nil))

	srv.latestProviderConfig = ownKey(aiprovider.OpenAI)
	var out termProposalsResponse
	require.Equal(t, http.StatusAccepted, decideRoute(t, e, http.MethodPost, pid, "/context/term-proposals", nil, &out))
	assert.NotEmpty(t, out.JobID)
	nextTermProposalJob(t, srv, q)

	through := func() int {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		c.Set("workspace_plan", "free")
		c.Set("workspace_id", "ws-1")
		require.NoError(t, srv.guardTermProposalCredits()(func(c *echo.Context) error { return c.NoContent(http.StatusAccepted) })(c))
		return rec.Code
	}
	assert.Equal(t, http.StatusAccepted, through())
	srv.latestProviderConfig = nil
	assert.Equal(t, http.StatusTooManyRequests, through(), "a workspace with no key needs credits")
}

// A failed extraction on the workspace's own key gives the reason a failed
// draft gives. The same text with no class is the platform's outage.
func TestExtractionFailureOnTheWorkspaceKey(t *testing.T) {
	ev := platev.Event{Data: map[string]string{
		"job_kind": "extraction", "error": "openai: API error 401: invalid_api_key",
	}}
	assert.Equal(t, resilience.FailurePlatformAI, eventFailureClass(ev))
	ev.Data["error_class"] = string(resilience.FailureWorkspaceAI)
	assert.Equal(t, resilience.FailureWorkspaceAI, eventFailureClass(ev))
	assert.Equal(t, resilience.ReasonWorkspaceAI, failureReason(ev))
	assert.Equal(t, "A term extraction job did not finish", jobFailureTitle(ev))
}

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// noKey answers a workspace's lookup with no saved provider.
func noKey(context.Context, string) (bstore.ProviderConfig, error) {
	return bstore.ProviderConfig{}, bstore.ErrProviderConfigNotFound
}

// unreadKey is a lookup that fails.
func unreadKey(context.Context, string) (bstore.ProviderConfig, error) {
	return bstore.ProviderConfig{}, assert.AnError
}

// A scan for terms after a push runs on the workspace's own key: it needs no
// credits and no AI provider of the platform. A lookup that fails leaves both
// to the job, which reads the provider again.
func TestAutoScan_OnTheWorkspaceKey(t *testing.T) {
	for name, tc := range map[string]struct {
		lookup func(context.Context, string) (bstore.ProviderConfig, error)
		starts bool
	}{
		"no key":                       {noKey, false},
		"a key":                        {ownKey(aiprovider.OpenAI), true},
		"a key that could not be read": {unreadKey, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, wsID, q := newAutoScanHarness(t)
			s.BillingStore = zeroCreditBillingStore{}
			s.latestProviderConfig = tc.lookup
			projID, _ := containerProject(t, s, wsID)
			if !tc.starts {
				assert.Equal(t, scanWaitingCredits, readPlan(t, s, wsID, projID).Context.ScanWaiting)
				assert.Nil(t, s.maybeStartTermScan(t.Context(), projID, "main", "rc"))
				return
			}
			assert.Equal(t, scanWaitingPush, readPlan(t, s, wsID, projID).Context.ScanWaiting)
			s.PlatformConfig = platformconfig.NewService(nil, platformconfig.Defaults{})
			require.NotNil(t, s.maybeStartTermScan(t.Context(), projID, "main", "rc"))
			req, ok := queuedJob(t, s, q)
			require.True(t, ok)
			assert.Equal(t, jobs.ContextScanRequest{Project: projID, TermScan: true}, req)
		})
	}
}

// The AI limit holds a scan on the workspace's own key, unless the provider
// costs nothing.
func TestAutoScan_TheAILimitOnTheWorkspaceKey(t *testing.T) {
	s, wsID, _ := newAutoScanHarness(t)
	s.QuotaStore = spentQuota{}
	projID, _ := containerProject(t, s, wsID)
	s.latestProviderConfig = ownKey(aiprovider.OpenAI)
	assert.Equal(t, scanWaitingQuota, readPlan(t, s, wsID, projID).Context.ScanWaiting)
	assert.Nil(t, s.maybeStartTermScan(t.Context(), projID, "main", "rc"))
	s.latestProviderConfig = ownKey(aiprovider.PseudoAI)
	assert.NotNil(t, s.maybeStartTermScan(t.Context(), projID, "main", "rc"))
}

// A person who starts the plan's scan again gets the scan a push starts. A
// context scan stays on the platform's AI and needs credits, whatever the
// client sends.
func TestScansAPersonStarts_InAWorkspaceWithAKeyAndNoCredits(t *testing.T) {
	s, wsID, q := newAutoScanHarness(t)
	s.BillingStore = zeroCreditBillingStore{}
	projID, _ := containerProject(t, s, wsID)
	post := func(h echo.HandlerFunc, body string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(r, rec)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}})
		c.Set("workspace_id", wsID)
		c.Set("user_id", "owner-rc")
		setCallerPermissions(c, platauth.PermAll)
		require.NoError(t, h(c))
		return rec.Code
	}
	s.latestProviderConfig = noKey
	assert.Equal(t, http.StatusPaymentRequired, post(s.HandleStartReviewPlanScan, ""))

	s.latestProviderConfig = ownKey(aiprovider.OpenAI)
	require.Equal(t, http.StatusAccepted, post(s.HandleStartReviewPlanScan, ""))
	req, ok := queuedJob(t, s, q)
	require.True(t, ok)
	assert.True(t, req.TermScan)

	contextScan := `{"project":"` + projID + `","term_scan":true}`
	assert.Equal(t, http.StatusPaymentRequired, post(s.HandleCreateContextScan, contextScan))
	s.BillingStore = nil
	require.Equal(t, http.StatusAccepted, post(s.HandleCreateContextScan, contextScan))
	req, ok = queuedJob(t, s, q)
	require.True(t, ok)
	assert.False(t, req.TermScan)
}

// The plan shows why a scan for terms failed on the workspace's own provider.
// Any other failure stays out of the plan.
func TestPlanScan_ShowsAFailureOfTheWorkspaceKey(t *testing.T) {
	s, wsID, _ := newAutoScanHarness(t)
	s.latestProviderConfig = ownKey(aiprovider.OpenAI)
	projID, _ := containerProject(t, s, wsID)
	fail := func(class resilience.FailureClass, text string) {
		t.Helper()
		job := s.maybeStartTermScan(t.Context(), projID, "main", "rc")
		require.NotNil(t, job)
		claimed, epoch, err := s.ContextScanStore.ClaimContextScanJob(t.Context(), job.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, s.ContextScanStore.SetContextScanErrorClass(t.Context(), job.ID, epoch, string(class)))
		_, err = s.ContextScanStore.FailContextScanJob(t.Context(), job.ID, epoch, text)
		require.NoError(t, err)
	}
	fail(resilience.FailureWorkspaceAI, `openai: API error 401: {"error":{"code":"invalid_api_key"}}`)
	plan := readPlan(t, s, wsID, projID)
	require.NotNil(t, plan.Context.Scan)
	assert.Equal(t, resilience.ReasonWorkspaceAI, plan.Context.Scan.Error)

	fail(resilience.FailureOwn, "the project could not be read")
	assert.Empty(t, readPlan(t, s, wsID, projID).Context.Scan.Error)
}

// Every route that queues a drafting job without a provider queues it on the
// workspace's own one. A lookup that fails leaves the provider to the job.
func TestDraftingRoutes_RunOnTheWorkspaceKey(t *testing.T) {
	s, token := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "own-proj", Name: "Own", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	block := model.NewBlock("b1", "Departing soon")
	block.SetTargetText("fr", "Départ imminent")
	blockID := storeItemBlock(t, s.ContentStore, "own-proj", "en.json", block)

	signedIn := func(req *http.Request) *httptest.ResponseRecorder {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	routes := map[string]func(body string) *httptest.ResponseRecorder{
		"a job of the workspace": func(string) *httptest.ResponseRecorder {
			return signedIn(httptest.NewRequest(http.MethodPost, "/api/v1/test/jobs/translate",
				strings.NewReader(`{"project_id":"own-proj","item_name":"en.json","target_locale":"fr"}`)))
		},
		"a job of the project": func(string) *httptest.ResponseRecorder {
			rec, err := editorCall(t, s, http.MethodPost, "own-proj", "/",
				`{"item_name":"en.json","target_locale":"fr"}`, s.HandleCreateProjectTranslationJob)
			require.NoError(t, err)
			return rec
		},
		"a new draft of one text": func(string) *httptest.ResponseRecorder {
			return signedIn(httptest.NewRequest(http.MethodPost, "/api/v1/test/own-proj/context/redraft",
				strings.NewReader(`{"block":"`+blockID+`","document":"en.json","locale":"fr"}`)))
		},
	}
	for name, post := range routes {
		t.Run(name, func(t *testing.T) {
			for want, lookup := range map[string]func(context.Context, string) (bstore.ProviderConfig, error){
				"cfg-own":                    ownKey(aiprovider.OpenAI),
				"platform":                   noKey,
				jobs.WorkspaceProviderConfig: unreadKey,
			} {
				s.latestProviderConfig = lookup
				rec := post("")
				require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
				var out struct {
					JobID string `json:"job_id"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
				job, err := s.JobStore.GetJob(ctx, out.JobID)
				require.NoError(t, err)
				assert.Equal(t, want, job.ProviderConfigID)
				if want == "cfg-own" {
					assert.Equal(t, "own-model", job.Model)
				}
			}
		})
	}
}

// The editor's AI translate runs within the request. When the workspace's
// provider cannot be read the request ends with the reason, and nothing is
// written: the platform's AI is not called.
func TestAITranslate_AWorkspaceKeyThatCannotBeRead(t *testing.T) {
	s, cs, pid := seedTwoDocuments(t)
	s.latestProviderConfig = unreadKey
	before := storedTexts(t, cs, pid)
	h := func(c *echo.Context) error {
		c.Set("workspace_id", "ws-1")
		return s.HandleAITranslate(c)
	}
	rec, err := editorCall(t, s, http.MethodPost, pid, "/", `{"item":"docs/account.md","target_locale":"fr","provider":"demo"}`, h)
	if err != nil {
		require.ErrorIs(t, err, errAnswered)
	}
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Equal(t, "The AI provider of this workspace could not be read just now. Try again.", decodeJSON[ErrorResponse](t, rec).Message)
	assert.Equal(t, before, storedTexts(t, cs, pid))
}

// Work held for credits stays held while the workspace's provider cannot be
// read, and is released once it is read and needs no credits.
func TestHold_CreditsWithAWorkspaceKey(t *testing.T) {
	h := newOutageHarness(t)
	h.s.BillingStore = zeroCreditBillingStore{}
	p := h.projectIn("own-key", "ws-own-key")
	open := func() bool {
		return h.s.convergence.budgetGateOpen(t.Context(), p, "", StallNeedsCredits)
	}
	h.s.latestProviderConfig = noKey
	assert.False(t, open())
	h.s.latestProviderConfig = unreadKey
	assert.False(t, open())
	h.s.latestProviderConfig = ownKey(aiprovider.OpenAI)
	assert.True(t, open())
}

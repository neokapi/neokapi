package jobs

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// ownKeyFixture is a worker with a platform AI, a workspace that has no
// credits, and one concept that waits for its Norwegian term.
type ownKeyFixture struct {
	*proposalFixture
	platform *termsAI
	credits  *balanceLedger
	quota    *recordingQuotaStore
}

func newOwnKeyFixture(t *testing.T) *ownKeyFixture {
	t.Helper()
	f := &ownKeyFixture{
		proposalFixture: newProposalFixture(t),
		platform:        &termsAI{terms: map[string]string{"alert": "plattformvarsel"}},
		credits:         &balanceLedger{},
		quota:           &recordingQuotaStore{remaining: 1 << 20},
	}
	f.platform.use(f.contextScanFixture)
	f.deps.BillingHooks = &billing.UsageHooks{Store: f.credits}
	f.deps.QuotaStore = f.quota
	f.concept(t, "alert", false, term("alert", "en", model.TermPreferred))
	return f
}

// save stores a provider of the workspace's own that ai answers for.
func (f *ownKeyFixture) save(ai *termsAI) bstore.ProviderConfig {
	cfg := bstore.ProviderConfig{ID: "cfg-own", WorkspaceID: proposalWorkspace, Type: string(termsAIProvider), Model: ai.register(), APIKey: "sk-own"}
	f.deps.ProviderStore = fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{proposalWorkspace: cfg}}
	return cfg
}

// proposed is the term that waits for a decision, or "".
func (f *ownKeyFixture) proposed(t *testing.T) string {
	t.Helper()
	return f.held(t)["alert"]["nb"].Text
}

// Terms are proposed on the provider the workspace saved for its own key, in a
// workspace with no credits. The usage counts for the AI limit under the
// workspace's model, no credit is taken, and the calls are paced under the
// saved provider's own rate limit key.
func TestTermProposals_RunOnTheWorkspaceKey(t *testing.T) {
	f := newOwnKeyFixture(t)
	own := &termsAI{terms: map[string]string{"alert": "varsel"}}
	cfg := f.save(own)
	_, err := NewQuotaStore(f.db) // creates the rate limit table
	require.NoError(t, err)
	previous := sharedRateLimiter.Load()
	UseAIRateLimiter(NewAIRateLimiter(f.db, RateLimits{}))
	t.Cleanup(func() { UseAIRateLimiter(previous) })

	job, summary := f.run(t, TermProposalRequest{})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Equal(t, 1, summary.Proposed)
	assert.Equal(t, "varsel", f.proposed(t))
	assert.Empty(t, f.platform.asked, "the platform's provider is not called")

	rows := f.quota.written()
	require.Len(t, rows, 1)
	assert.Equal(t, proposalWorkspace, rows[0].WorkspaceID)
	assert.Equal(t, cfg.Model, rows[0].Model)
	assert.Equal(t, job.TokensUsed, rows[0].TotalTokens)
	assert.Positive(t, rows[0].TotalTokens)
	assert.True(t, rows[0].NoCredits)
	assert.Empty(t, f.credits.all(), "work on the workspace's own key takes no credits")

	var keys int
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM ai_rate_limits WHERE key = $1`, BYORateKey(cfg.ID)).Scan(&keys))
	assert.Equal(t, 1, keys)
}

// Of several saved providers the job takes the one drafting takes: the most
// recently saved or edited one.
func TestTermProposals_UseTheLatestSavedProvider(t *testing.T) {
	f := newOwnKeyFixture(t)
	cipher, err := crypto.NewCipher(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	require.NoError(t, err)
	saved := bstore.NewProviderConfigStore(f.db.DB, cipher)
	f.deps.ProviderStore = saved
	first := &termsAI{terms: map[string]string{"alert": "varsel"}}
	second := &termsAI{terms: map[string]string{"alert": "varsling"}}
	put := func(name string, ai *termsAI) {
		t.Helper()
		_, err := saved.Upsert(t.Context(), &bstore.ProviderConfig{
			WorkspaceID: proposalWorkspace, WorkspaceSlug: "acme", Name: name,
			Type: string(termsAIProvider), Model: ai.register(), APIKey: "sk-" + name,
		})
		require.NoError(t, err)
		_, err = f.db.ExecContext(t.Context(),
			`UPDATE provider_configs SET updated_at = updated_at - interval '1 minute' WHERE name <> $1`, name)
		require.NoError(t, err)
	}
	put("first", first)
	put("second", second)
	_, summary := f.run(t, TermProposalRequest{})
	require.Equal(t, 1, summary.Proposed)
	assert.Equal(t, "varsling", f.proposed(t))

	put("first", first)
	f.concept(t, "flow", false, term("flow", "en", model.TermPreferred))
	f.run(t, TermProposalRequest{})
	assert.Equal(t, [][]string{{"flow"}}, first.asked, "the edited one is in use again")
	assert.Len(t, second.asked, 1)
	assert.Empty(t, f.platform.asked)
}

// A failure of the workspace's own provider ends the job with the class and
// the reason a draft gets, and never moves the work to the platform. The
// question can be asked again, because nothing was paid.
func TestTermProposals_TheWorkspaceKeyFails(t *testing.T) {
	refused := func(status int, body string) error {
		return &aiprovider.APIError{Provider: "openai", Status: status, Body: body}
	}
	for name, tc := range map[string]struct {
		err    error
		class  resilience.FailureClass
		reason string
	}{
		"a revoked key": {
			refused(http.StatusUnauthorized, "invalid_api_key"), resilience.FailureWorkspaceAI, resilience.ReasonWorkspaceAI,
		},
		"a used-up quota": {
			refused(http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota"}}`), resilience.FailureWorkspaceAI, resilience.ReasonWorkspaceAI,
		},
		"a model with no structured answers": {
			refused(http.StatusBadRequest, "response_format is not supported with this model"), resilience.FailureWorkspaceAIUnfit, resilience.ReasonWorkspaceAIUnfit,
		},
		"a model that does not exist": {
			refused(http.StatusNotFound, "model_not_found"), resilience.FailureWorkspaceAIUnfit, resilience.ReasonWorkspaceAIUnfit,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwnKeyFixture(t)
			f.credits.remaining = 1 << 20
			own := &termsAI{err: tc.err}
			f.save(own)

			job, _ := f.run(t, TermProposalRequest{})
			assert.Equal(t, ContextScanStatusFailed, job.Status)
			assert.Equal(t, string(tc.class), job.ErrorClass)
			assert.Equal(t, tc.reason, resilience.PublicReason(resilience.FailureClass(job.ErrorClass), job.Error))
			assert.Empty(t, f.platform.asked, "the platform's provider is not called")
			assert.Empty(t, f.credits.all())
			assert.Empty(t, f.proposed(t))

			own.err = nil
			own.terms = map[string]string{"alert": "varsel"}
			job, summary := f.run(t, TermProposalRequest{})
			assert.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
			assert.Empty(t, job.ErrorClass)
			assert.Equal(t, 1, summary.Proposed)
		})
	}
}

// An answer that is no JSON is a model that cannot do this work.
func TestOwnProviderFailure_AnAnswerThatIsNoJSON(t *testing.T) {
	ai := aiprovider.NewMockProvider()
	ai.ChatStructuredFunc = func(context.Context, []aiprovider.Message, aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{Content: "Here are the terms you asked for."}, nil
	}
	f := newOwnKeyFixture(t)
	held := f.held(t)
	cp, _, err := f.tb.GetConcept(t.Context(), "alert")
	require.NoError(t, err)
	q, ok := held.Question(cp, "en", "nb")
	require.True(t, ok)
	_, err = askForTerms(t.Context(), ai, nil, "en", "nb", []termproposal.Question{q}, nil)
	require.Error(t, err)
	class, own := ownProviderClass(ownProviderFailure(err))
	assert.True(t, own)
	assert.Equal(t, resilience.FailureWorkspaceAIUnfit, class)
}

// A saved provider that this server cannot use, or that cannot be read, stops
// the job before it asks anything, and the job never runs on the platform.
func TestTermProposals_AProviderThatCannotBeUsed(t *testing.T) {
	f := newOwnKeyFixture(t)
	f.credits.remaining = 1 << 20
	f.deps.ProviderStore = fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
		proposalWorkspace: {ID: "cfg-own", Type: string(aiprovider.PseudoAI)},
	}}
	job, _ := f.run(t, TermProposalRequest{})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Equal(t, string(resilience.FailureWorkspaceAIUnfit), job.ErrorClass)

	f.deps.MaxJobAttempts = 2
	for name, store := range map[string]fakeWorkspaceProviders{
		"the lookup fails": {latestErr: errors.New("connection refused")},
		"the key cannot be read": {resolveErr: errors.New("connection refused"),
			saved: map[string]bstore.ProviderConfig{proposalWorkspace: {ID: "cfg-own", Type: "openai"}}},
	} {
		f.deps.ProviderStore = store
		job, _ = f.run(t, TermProposalRequest{})
		assert.Equal(t, ContextScanStatusQueued, job.Status, "%s: the job is tried again", name)
		require.Error(t, processContextScanJob(t.Context(), f.deps, job.ID))
		job, err := f.deps.Store.GetContextScanJob(t.Context(), job.ID)
		require.NoError(t, err)
		assert.Equal(t, ContextScanStatusFailed, job.Status, name)
		assert.Contains(t, job.Error, "the AI provider configured for this workspace could not be read", name)
		assert.NotContains(t, job.Error, "connection refused", name)
	}
	assert.Empty(t, f.platform.asked, "the platform's provider is not called")
	assert.Empty(t, f.credits.all())
}

// A workspace with no provider of its own gets its terms proposed on the
// platform, for credits. With no credits left the job ends before it asks.
func TestTermProposals_WithNoKeyOfItsOwn(t *testing.T) {
	f := newOwnKeyFixture(t)
	f.deps.ProviderStore = fakeWorkspaceProviders{}
	job, _ := f.run(t, TermProposalRequest{})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Equal(t, "the workspace is out of AI credits", job.Error)
	assert.Empty(t, f.platform.asked)

	f.credits.remaining = 1 << 20
	job, summary := f.run(t, TermProposalRequest{})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Equal(t, 1, summary.Proposed)
	assert.Equal(t, "plattformvarsel", f.proposed(t))
	taken := f.credits.all()
	require.Len(t, taken, 1)
	assert.Equal(t, "context_scan", taken[0].op)
	assert.Equal(t, billing.TokensToCredits(job.TokensUsed), taken[0].amount)
	assert.Len(t, f.quota.written(), 1)
}

// The AI limit holds a job on the workspace's own key, unless the provider
// costs nothing.
func TestTermProposals_TheAILimitOnTheWorkspaceKey(t *testing.T) {
	f := newOwnKeyFixture(t)
	f.quota.remaining = 0
	own := &termsAI{terms: map[string]string{"alert": "varsel"}}
	f.save(own)
	job, _ := f.run(t, TermProposalRequest{})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Empty(t, own.asked)

	f.deps.ProviderStore = fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
		proposalWorkspace: {ID: "cfg-free", Type: string(aiprovider.PseudoAI), BaseURL: "latency=none"},
	}}
	f.deps.PseudoAI = ParsePseudoAIAccess(proposalWorkspace)
	job, _ = f.run(t, TermProposalRequest{})
	assert.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Empty(t, f.quota.written(), "a provider that costs nothing is not counted")

	// A scan never runs on the workspace's own provider, so the limit holds it.
	scan := f.seedJob(t, proposalWorkspace, ContextScanRequest{PasteText: demoPasteText})
	require.Error(t, processContextScanJob(t.Context(), f.deps, scan.ID))
}

// ownKeyExtraction drives one extraction job through the worker, on the
// workspace's own OpenAI-compatible provider at url.
func ownKeyExtraction(t *testing.T, url string, store WorkspaceProviderStore) (*meteredRun, *recordingBus, *atomic.Int32) {
	t.Helper()
	cs, projectID := newExtractionFixture(t, 20)
	var platformCalls atomic.Int32
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		platformCalls.Add(1)
		http.Error(w, "the platform must not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(platform.Close)
	if store == nil {
		store = fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
			"ws-1": {ID: "cfg-own", Type: "openai", Model: "own-model", APIKey: "sk-own", BaseURL: url},
		}}
	}
	run := &meteredRun{quota: &recordingQuotaStore{remaining: 1 << 20}, credits: &balanceLedger{}}
	bus := &recordingBus{}
	deps := &ExtractionWorkerDeps{
		ExtractionJobStore: &endingExtractionStore{job: &ExtractionJob{
			ID: "extract-job-1", WorkspaceSlug: "acme", WorkspaceID: "ws-1",
			ProjectID: projectID, ItemName: "en.json", Status: ExtractionStatusQueued,
		}},
		ContentStore:  cs,
		QuotaStore:    run.quota,
		BillingHooks:  &billing.UsageHooks{Store: run.credits},
		ProviderStore: store,
		EventBus:      bus,
		Platform:      &PlatformProviderConfig{Provider: "openai", APIKey: "k", Model: "platform-model", BaseURL: platform.URL},
	}
	run.err = processExtractionJob(t.Context(), deps, "extract-job-1")
	return run, bus, &platformCalls
}

// endingExtractionStore ends a job at its first failure.
type endingExtractionStore struct{ countingExtractionStore }

func (s *endingExtractionStore) FailExtractionJob(context.Context, string, int64, string) (bool, error) {
	return true, nil
}

func (s *endingExtractionStore) RetryOrFail(context.Context, string, int64, int, string) (bool, error) {
	return false, nil
}

// Reading new content for terms runs on the workspace's own key with no
// credits. The usage counts for the AI limit and takes no credits.
func TestExtractionWorker_RunsOnTheWorkspaceKeyWithNoCredits(t *testing.T) {
	srv, spent := newExtractionModel(t)
	run, _, platformCalls := ownKeyExtraction(t, srv.URL, nil)
	require.NoError(t, run.err)
	assert.Equal(t, 2, spent.requests)
	assert.Zero(t, platformCalls.Load())
	rows := run.quota.written()
	require.Len(t, rows, 1)
	assert.Equal(t, 30, rows[0].TotalTokens)
	assert.Empty(t, run.credits.all())
}

// When the workspace's own key fails, the extraction ends with the class of a
// draft that failed the same way, and never moves to the platform. The class is
// on the event: the text alone reads as an outage of the platform's provider.
func TestExtractionWorker_TheWorkspaceKeyFails(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		class  resilience.FailureClass
		quota  string
	}{
		"a revoked key":                      {http.StatusUnauthorized, `{"error":{"code":"invalid_api_key"}}`, resilience.FailureWorkspaceAI, "false"},
		"a used-up quota":                    {http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota"}}`, resilience.FailureWorkspaceAI, "true"},
		"a model with no structured answers": {http.StatusBadRequest, `{"error":{"code":"invalid_request_error"}}`, resilience.FailureWorkspaceAIUnfit, "false"},
	} {
		t.Run(name, func(t *testing.T) {
			own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(own.Close)
			run, bus, platformCalls := ownKeyExtraction(t, own.URL, nil)
			require.Error(t, run.err)
			assert.Zero(t, platformCalls.Load(), "the platform's provider is not called")
			assert.Empty(t, run.credits.all())
			events := bus.published()
			require.Len(t, events, 1)
			assert.Equal(t, string(tc.class), events[0].Data["error_class"])
			assert.Equal(t, tc.quota, events[0].Data["error_quota"])
		})
	}
}

// A saved provider that cannot be read is tried again and never replaced by
// the platform's.
func TestExtractionWorker_AProviderThatCannotBeRead(t *testing.T) {
	run, _, platformCalls := ownKeyExtraction(t, "", fakeWorkspaceProviders{latestErr: errors.New("connection refused")})
	require.Error(t, run.err)
	assert.True(t, isTransientError(run.err))
	assert.Zero(t, platformCalls.Load())
	assert.Empty(t, run.quota.written())
}

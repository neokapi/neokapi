package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// The questions a scan asks, by the name of the answer's schema.
const (
	asksForTerms = "terminology_extraction"
	asksForVoice = "brand_voice_inference"
	asksForAxes  = "axis_discovery"
)

// scanAI answers as the demo provider does, for a price, and keeps the name
// of each question. err fails every call.
type scanAI struct {
	*aiprovider.DemoProvider
	err error

	mu    sync.Mutex
	asked []string
}

const scanAIProvider aiprovider.ProviderID = "scan-test"

var (
	registerScanAI sync.Once
	scanAIs        sync.Map // model name -> *scanAI
)

// register makes ai answer for a model of scanAIProvider, and returns the
// model's name.
func (ai *scanAI) register() string {
	registerScanAI.Do(func() {
		aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: scanAIProvider, Label: "Scan test", Keyless: true},
			func(cfg aiprovider.Config) aiprovider.LLMProvider {
				found, _ := scanAIs.Load(cfg.Model)
				return found.(*scanAI)
			})
	})
	ai.DemoProvider = aiprovider.NewDemoProvider(aiprovider.Config{})
	name := id.New()
	scanAIs.Store(name, ai)
	return name
}

func (ai *scanAI) Name() aiprovider.ProviderID { return scanAIProvider }

func (ai *scanAI) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	ai.mu.Lock()
	ai.asked = append(ai.asked, schema.Name)
	ai.mu.Unlock()
	if ai.err != nil {
		return nil, ai.err
	}
	return ai.DemoProvider.ChatStructured(ctx, messages, schema)
}

// questions are the questions asked so far, each once and sorted.
func (ai *scanAI) questions() []string {
	ai.mu.Lock()
	defer ai.mu.Unlock()
	return slices.Compact(slices.Sorted(slices.Values(ai.asked)))
}

// ownScanFixture is a worker with a platform AI, a workspace that has no
// credits, and a project with text to read for terms.
type ownScanFixture struct {
	*proposalFixture
	platform *scanAI
	credits  *balanceLedger
	quota    *recordingQuotaStore
}

func newOwnScanFixture(t *testing.T) *ownScanFixture {
	t.Helper()
	f := &ownScanFixture{
		proposalFixture: newProposalFixture(t),
		platform:        &scanAI{},
		credits:         &balanceLedger{},
		quota:           &recordingQuotaStore{remaining: 1 << 20},
	}
	f.deps.Platform = &PlatformProviderConfig{Provider: string(scanAIProvider), Model: f.platform.register()}
	f.deps.BillingHooks = &billing.UsageHooks{Store: f.credits}
	f.deps.QuotaStore = f.quota
	docs := &store.Collection{ProjectID: proposalProject, Name: "docs", Kind: store.CollectionConnected, Owner: venue.ContextOwnerRecipe}
	require.NoError(t, f.cs.CreateCollection(t.Context(), docs))
	require.NoError(t, f.cs.StoreItem(t.Context(), proposalProject, "main", &store.Item{
		Name: "docs/flow.md", Format: "markdown", ItemType: "file", CollectionID: docs.ID,
	}))
	require.NoError(t, f.cs.StoreBlocksForItem(t.Context(), proposalProject, "main", "docs/flow.md", []*model.Block{
		model.NewBlock("flow-1", "We're sure that every Flowgraph runs on Kapifiles, and that Kapifiles describe a Flowgraph."),
		model.NewBlock("flow-2", "Open a Flowgraph to see its Kapifiles."),
	}))
	return f
}

// save stores a provider of the workspace's own that ai answers for.
func (f *ownScanFixture) save(ai *scanAI) bstore.ProviderConfig {
	cfg := bstore.ProviderConfig{ID: "cfg-own", WorkspaceID: proposalWorkspace, Type: string(scanAIProvider), Model: ai.register(), APIKey: "sk-own"}
	f.deps.ProviderStore = fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{proposalWorkspace: cfg}}
	return cfg
}

// scan runs one job, and returns the row it leaves with its result.
func (f *ownScanFixture) scan(t *testing.T, req ContextScanRequest) (*ContextScanJob, ContextScanResult) {
	t.Helper()
	req.Project = proposalProject
	job := f.seedJob(t, proposalWorkspace, req)
	_ = processContextScanJob(t.Context(), f.deps, job.ID)
	return f.after(t, job.ID)
}

func (f *ownScanFixture) after(t *testing.T, jobID string) (*ContextScanJob, ContextScanResult) {
	t.Helper()
	job, err := f.deps.Store.GetContextScanJob(t.Context(), jobID)
	require.NoError(t, err)
	var result ContextScanResult
	if len(job.Result) > 0 {
		require.NoError(t, json.Unmarshal(job.Result, &result))
	}
	return job, result
}

// filed are the terms that wait for a decision.
func (f *ownScanFixture) filed(t *testing.T) []string {
	t.Helper()
	concepts, err := f.tb.Concepts(t.Context())
	require.NoError(t, err)
	var out []string
	for _, cp := range concepts {
		if termcandidate.IsCandidate(cp, "en") {
			out = append(out, termcandidate.SourceText(cp, "en"))
		}
	}
	slices.Sort(out)
	return out
}

// A scan for terms runs on the provider the workspace saved for its own key,
// in a workspace with no credits. It asks for terms and for nothing else, takes
// no credit, and its usage counts for the AI limit.
func TestTermScan_RunsOnTheWorkspaceKeyForTermsOnly(t *testing.T) {
	f := newOwnScanFixture(t)
	own := &scanAI{}
	cfg := f.save(own)
	bus := &recordingBus{}
	f.deps.EventBus = bus

	job, result := f.scan(t, ContextScanRequest{TermScan: true})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Equal(t, []string{asksForTerms}, own.questions())
	assert.Empty(t, f.platform.questions(), "the platform's provider is not called")
	assert.Contains(t, f.filed(t), "Flowgraph")
	assert.Contains(t, f.filed(t), "Kapifiles")

	draft, _ := result.Voice()
	assert.Nil(t, draft)
	assert.NotEmpty(t, result.Terms())
	require.Len(t, result.Sources, 1)
	assert.Equal(t, "project", result.Sources[0].Kind)
	require.Len(t, bus.published(), 1, "the completed scan is announced")

	rows := f.quota.written()
	require.Len(t, rows, 1)
	assert.Equal(t, proposalWorkspace, rows[0].WorkspaceID)
	assert.Equal(t, cfg.Model, rows[0].Model)
	assert.Equal(t, job.TokensUsed, rows[0].TotalTokens)
	assert.Positive(t, rows[0].TotalTokens)
	assert.Empty(t, f.credits.all(), "work on the workspace's own key takes no credits")
}

// A context scan somebody starts drafts a voice too. It runs on the platform's
// provider for credits, whatever key the workspace has.
func TestContextScan_StaysOnThePlatform(t *testing.T) {
	f := newOwnScanFixture(t)
	f.credits.remaining = 1 << 20
	own := &scanAI{}
	f.save(own)

	job, result := f.scan(t, ContextScanRequest{ProfileName: "Voice"})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Empty(t, own.questions())
	assert.Equal(t, []string{asksForAxes, asksForVoice, asksForTerms}, f.platform.questions())
	draft, _ := result.Voice()
	assert.NotNil(t, draft)
	assert.NotEmpty(t, f.credits.all())
}

// A scan whose first phase uses up the credits keeps the voice it drafted, and asks
// nothing more. A scan that starts without credits asks nothing.
func TestContextScan_CreditsRunOut(t *testing.T) {
	f := newOwnScanFixture(t)
	ledger, err := billing.NewPgBillingStore(f.db)
	require.NoError(t, err)
	require.NoError(t, ledger.GrantCredits(t.Context(), proposalWorkspace, 1, billing.SourcePurchased))
	f.deps.BillingHooks = &billing.UsageHooks{Store: ledger}

	job, result := f.scan(t, ContextScanRequest{ProfileName: "Voice"})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Equal(t, []string{asksForVoice}, f.platform.questions())
	draft, _ := result.Voice()
	assert.NotNil(t, draft)
	left, err := ledger.CheckCredits(t.Context(), proposalWorkspace)
	require.NoError(t, err)
	assert.Equal(t, 1-billing.TokensToCredits(job.TokensUsed), left)
	assertNothingReserved(t, f.db)

	job, _ = f.scan(t, ContextScanRequest{ProfileName: "Voice"})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Equal(t, "the workspace is out of AI credits", job.Error)
	assert.Equal(t, []string{asksForVoice}, f.platform.questions())
}

// A workspace with no provider of its own has its scan for terms on the
// platform, for credits. With no credits left the job ends before it asks: the
// key can be removed between the server's check and the job.
func TestTermScan_WithNoKeyOfItsOwn(t *testing.T) {
	f := newOwnScanFixture(t)
	f.deps.ProviderStore = fakeWorkspaceProviders{}
	job, _ := f.scan(t, ContextScanRequest{TermScan: true})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Equal(t, "the workspace is out of AI credits", job.Error)
	assert.Empty(t, f.platform.questions())

	f.credits.remaining = 1 << 20
	job, result := f.scan(t, ContextScanRequest{TermScan: true})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Equal(t, []string{asksForTerms}, f.platform.questions(), "the scan is for terms only")
	draft, _ := result.Voice()
	assert.Nil(t, draft)
	assert.Empty(t, result.Axes)
	assert.NotEmpty(t, result.Terms())
	assert.Len(t, f.credits.all(), 1)
	assert.Contains(t, f.filed(t), "Flowgraph")
}

// A scan for terms has nothing else to give, so on the platform too it fails
// when the terms cannot be extracted, and is tried again.
func TestTermScan_ThePlatformFails(t *testing.T) {
	f := newOwnScanFixture(t)
	f.credits.remaining = 1 << 20
	f.deps.MaxJobAttempts = 2
	f.deps.ProviderStore = fakeWorkspaceProviders{}
	f.platform.err = &aiprovider.APIError{Provider: "openai", Status: http.StatusServiceUnavailable, Body: "overloaded"}

	job, result := f.scan(t, ContextScanRequest{TermScan: true})
	assert.Equal(t, ContextScanStatusQueued, job.Status)
	assert.Empty(t, result.Artefacts)
	assert.Empty(t, f.filed(t))

	f.platform.err = nil
	require.NoError(t, processContextScanJob(t.Context(), f.deps, job.ID))
	job, _ = f.after(t, job.ID)
	assert.Equal(t, ContextScanStatusCompleted, job.Status)
	assert.Contains(t, f.filed(t), "Flowgraph")
}

// A failure of the workspace's own provider ends the scan with the class and
// the reason a draft gets, and never moves the work to the platform.
func TestTermScan_TheWorkspaceKeyFails(t *testing.T) {
	f := newOwnScanFixture(t)
	f.credits.remaining = 1 << 20
	f.save(&scanAI{err: &aiprovider.APIError{Provider: "openai", Status: http.StatusUnauthorized, Body: "invalid_api_key"}})

	job, _ := f.scan(t, ContextScanRequest{TermScan: true})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Equal(t, string(resilience.FailureWorkspaceAI), job.ErrorClass)
	assert.Equal(t, resilience.ReasonWorkspaceAI, resilience.PublicReason(resilience.FailureClass(job.ErrorClass), job.Error))
	assert.Empty(t, f.platform.questions(), "the platform's provider is not called")
	assert.Empty(t, f.credits.all())
	assert.Empty(t, f.filed(t))
}

// A saved provider that cannot be read is read again, and the scan stops with
// the reason after the last attempt. It never runs on the platform.
func TestTermScan_AProviderThatCannotBeRead(t *testing.T) {
	f := newOwnScanFixture(t)
	f.credits.remaining = 1 << 20
	f.deps.MaxJobAttempts = 2
	f.deps.ProviderStore = fakeWorkspaceProviders{latestErr: errors.New("connection refused")}

	job, _ := f.scan(t, ContextScanRequest{TermScan: true})
	assert.Equal(t, ContextScanStatusQueued, job.Status, "the job is tried again")
	require.Error(t, processContextScanJob(t.Context(), f.deps, job.ID))
	job, _ = f.after(t, job.ID)
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Equal(t, "the AI provider configured for this workspace could not be read", job.Error)
	assert.Empty(t, f.platform.questions(), "the platform's provider is not called")
	assert.Empty(t, f.credits.all())
}

// The AI limit holds a scan on the workspace's own key, unless the provider
// costs nothing.
func TestTermScan_TheAILimitOnTheWorkspaceKey(t *testing.T) {
	f := newOwnScanFixture(t)
	f.quota.remaining = 0
	own := &scanAI{}
	f.save(own)
	job, _ := f.scan(t, ContextScanRequest{TermScan: true})
	assert.Equal(t, ContextScanStatusFailed, job.Status)
	assert.Empty(t, own.questions())

	f.deps.ProviderStore = fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
		proposalWorkspace: {ID: "cfg-free", Type: string(aiprovider.PseudoAI), BaseURL: "latency=none"},
	}}
	f.deps.PseudoAI = ParsePseudoAIAccess(proposalWorkspace)
	job, _ = f.scan(t, ContextScanRequest{TermScan: true})
	assert.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Empty(t, f.quota.written(), "a provider that costs nothing is not counted")
	assert.Empty(t, f.platform.questions())
}

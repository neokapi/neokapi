package jobs

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// spendLimitBody is OpenAI's answer for an organization that has reached its spend limit.
const spendLimitBody = `{"error":{"message":"Your organization has reached its configured enforced spend limit.",` +
	`"type":"insufficient_quota","param":null,"code":"organization_spend_limit_exceeded"}}`

// newSuspectStore opens the outage store on db, whose table the job store creates.
func newSuspectStore(t *testing.T, db *storage.PgDB) *AIOutageStore {
	t.Helper()
	_, err := NewJobStore(db)
	require.NoError(t, err)
	return NewAIOutageStore(db)
}

// suspected reports whether a job recorded a suspected outage, and clears it.
func suspected(t *testing.T, s *AIOutageStore) bool {
	t.Helper()
	cause, due, err := s.ClaimConfirm(t.Context(), 0)
	require.NoError(t, err)
	if due {
		assert.Contains(t, cause, "organization_spend_limit_exceeded")
	}
	return due
}

// Term work that the provider rejects on the platform's key asks for a probe of the
// AI service, as a draft does. Work on the workspace's own key does not.
func TestTermProposals_ASpendLimitIsASuspectedOutage(t *testing.T) {
	refusal := &aiprovider.APIError{Provider: "openai", Status: http.StatusTooManyRequests, Body: spendLimitBody}
	f := newOwnKeyFixture(t)
	f.credits.remaining = 1 << 20
	f.deps.Outage = newSuspectStore(t, f.db)

	f.save(&termsAI{err: refusal})
	job, _ := f.run(t, TermProposalRequest{})
	require.Equal(t, ContextScanStatusFailed, job.Status)
	assert.False(t, suspected(t, f.deps.Outage), "the workspace's own key")

	f.deps.ProviderStore = nil
	f.platform.err = refusal
	job, _ = f.run(t, TermProposalRequest{})
	require.Equal(t, ContextScanStatusFailed, job.Status)
	assert.True(t, suspected(t, f.deps.Outage), "the platform's key")
}

// An extraction that the provider rejects on the platform's key asks for a probe of the
// AI service too, and one on the workspace's own key does not.
func TestExtractionWorker_ASpendLimitIsASuspectedOutage(t *testing.T) {
	openAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(spendLimitBody))
	}))
	t.Cleanup(openAI.Close)
	db := pgtest.NewTestDB(t)
	cs, projectID := newExtractionFixtureOn(t, db, 1)
	outage := newSuspectStore(t, db)
	extract := func(own WorkspaceProviderStore) error {
		return processExtractionJob(t.Context(), &ExtractionWorkerDeps{
			ExtractionJobStore: &endingExtractionStore{countingExtractionStore{job: &ExtractionJob{
				ID: "extract-job-1", WorkspaceSlug: "acme", WorkspaceID: "ws-1",
				ProjectID: projectID, ItemName: "en.json", Status: ExtractionStatusQueued,
			}}},
			ContentStore:  cs,
			ProviderStore: own,
			Outage:        outage,
			Platform:      &PlatformProviderConfig{Provider: "openai", APIKey: "k", Model: "platform-model", BaseURL: openAI.URL},
		}, "extract-job-1")
	}

	require.Error(t, extract(fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
		"ws-1": {ID: "cfg-own", Type: "openai", Model: "own-model", APIKey: "sk-own", BaseURL: openAI.URL},
	}}))
	assert.False(t, suspected(t, outage), "the workspace's own key")

	require.Error(t, extract(nil))
	assert.True(t, suspected(t, outage), "the platform's key")
}

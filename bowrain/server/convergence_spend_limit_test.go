package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// openAISpendLimit is the body of OpenAI's 429 for an organization that has reached
// its spend limit.
const openAISpendLimit = `{
    "error": {
        "message": "Your organization has reached its configured enforced spend limit. Update your limit at https://platform.openai.com/settings/organization/limits.",
        "type": "insufficient_quota",
        "param": null,
        "code": "organization_spend_limit_exceeded"
    }
}
`

// The real OpenAI client gets the answer of a used-up spend limit, in the worker and in
// the probe of the server. The run holds its work, and the operators get their alert, also
// when the answer asks for a wait that is longer than the probe.
func TestAIOutage_TheSpendLimitOfOpenAI(t *testing.T) {
	openAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(openAISpendLimit))
	}))
	t.Cleanup(openAI.Close)
	t.Setenv("OPENAI_API_KEY", "test-key")
	platform := jobs.PlatformProviderConfig{Provider: "openai", APIKey: "test-key", Model: "gpt-test", BaseURL: openAI.URL}
	h := newOutageHarnessWith(t, func(deps *jobs.WorkerDeps) { deps.Platform = &platform })
	h.s.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{
		AIProvider: platform.Provider, AIDefaultModel: platform.Model, AIBaseURL: platform.BaseURL,
	}, nil)
	h.s.convergence.outage.probe = nil
	p := h.project("spend-limit")

	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallAIUnavailable, r.StallReason)
	assert.Equal(t, resilience.ReasonAIUnavailable, r.Error)
	assert.ElementsMatch(t, []string{"a.json/fr", "b.json/fr"}, h.held(p, StallAIUnavailable))

	h.s.convergence.outageTick(t.Context())
	open, err := h.outage.Open(t.Context())
	require.NoError(t, err)
	assert.True(t, open)
	h.s.convergence.outageTick(t.Context())
	assert.Equal(t, int32(1), h.alerts.Load())
	assert.Zero(t, h.failures.Load())
}

package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A provider that refuses for a used-up quota fails the job at once with the
// account's class and the quota flag, both recorded on the row, and the
// job-failed event carries the flag beside the class.
func TestWorkerRecordsAProviderQuota(t *testing.T) {
	f := newBillingWorkerFixture(t)
	const wsID = "ws-own-key"
	f.deps.ProviderStore = &fakeProviderResolver{cfg: bstore.ProviderConfig{
		ID: "cfg-own", Type: string(aiprovider.PseudoAI), BaseURL: "latency=none&quota_exhausted=true",
	}}
	f.deps.PseudoAI = ParsePseudoAIAccess(wsID)
	job, err := runThroughWorker(t, f, creditJob(f, "job-own-key", wsID, "cfg-own"))
	require.Error(t, err)
	assert.Equal(t, StatusFailed, job.Status, "a used-up quota is not retried")
	assert.Equal(t, string(resilience.FailureWorkspaceAI), job.ErrorClass, "the workspace's own key refused")
	assert.True(t, job.ErrorQuota)
	assert.Zero(t, frenchDrafted(t, f))

	bus := &recordingBus{}
	publishJobFailed(bus, job, job.Error)
	events := bus.published()
	require.Len(t, events, 1)
	assert.Equal(t, string(resilience.FailureWorkspaceAI), events[0].Data["error_class"])
	assert.Equal(t, "true", events[0].Data["error_quota"])
}

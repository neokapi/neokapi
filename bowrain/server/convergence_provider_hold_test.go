package server

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A workspace whose own AI provider refuses for a used-up quota holds its
// work: the run parks with provider_quota in plain words, the items are held,
// and no outage is suspected. A change to another workspace's provider
// releases nothing. A change to this workspace's provider releases the work,
// and the run that starts converges, while more held streams than one list
// of held streams holds, in another workspace, stay held.
func TestHold_ProviderQuotaHoldsWorkUntilTheProviderChanges(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	h.saved.Store(&bstore.ProviderConfig{ID: "cfg-own", Type: string(outageFakeProvider)})
	theOutageFake.refuse("*")
	p := h.projectIn("own-key", "ws-own")

	r := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunParked, r.State)
	assert.Equal(t, StallProviderQuota, r.StallReason)
	assert.Contains(t, r.Error, "AI provider quota used up")
	assert.NotContains(t, r.Error, "insufficient_quota", "the provider's text stays out of the run")
	assert.NotEmpty(t, h.held(p, StallProviderQuota))
	open, err := h.outage.Open(ctx)
	require.NoError(t, err)
	assert.False(t, open, "the workspace's own key is no platform outage")

	// More streams than HeldStreams returns at once, held in another
	// workspace, newer than this workspace's.
	const crowd = 201
	crowded := make([]string, 0, crowd)
	for i := range crowd {
		cp := &platstore.Project{Name: fmt.Sprintf("crowd-%03d", i), WorkspaceID: "ws-crowd", DefaultSourceLanguage: model.LocaleEnglish}
		require.NoError(t, h.cs.CreateProject(ctx, cp))
		require.NoError(t, h.runs.HoldWork(ctx, cp.ID, "main", "fr", []string{"x.json"}, StallProviderQuota))
		crowded = append(crowded, cp.ID)
	}

	theOutageFake.refuse("")
	h.s.releaseProviderHolds(ctx, "ws-other")
	assert.Equal(t, 1, h.runCount(p), "another workspace's provider releases nothing")

	h.saved.Store(&bstore.ProviderConfig{ID: "cfg-own", Type: string(aiprovider.Demo)})
	h.s.releaseProviderHolds(ctx, "ws-own")
	released := h.awaitRelease(p, r.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, released.State)
	assert.Equal(t, 6, h.frenchTargets(p, "sentence"))
	assert.Empty(t, h.held(p, StallProviderQuota))

	still, err := h.runs.WorkspaceHeldStreams(ctx, "ws-crowd", providerHoldReasons)
	require.NoError(t, err)
	assert.Len(t, still, crowd, "another workspace's held streams stay held")
	for _, cp := range crowded {
		assert.Zero(t, h.runCount(cp), "no run starts in another workspace")
	}
}

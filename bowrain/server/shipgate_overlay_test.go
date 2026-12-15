package server

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pull request's overlay shows its ship states on the pull request only
// (#4487): a withheld language there publishes no quality.gate event, so it
// notifies no one, runs no automation and files no feed entry. The same
// content on a branch stream is announced.
func TestShipGateEvents_OverlayPublishesNothing(t *testing.T) {
	srv, _ := newTestServer(t)
	events := captureGateEvents(t, srv)
	// Both streams read main's content, in which nb is withheld.
	pid := seedGateProject(t, srv, "nb", "Setning 1", "")
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok, "the test server's store makes streams")
	require.NoError(t, branches.CreateStream(t.Context(), &platstore.Stream{
		ProjectID: pid, Name: "pr/1", Parent: "main", Kind: platstore.StreamKindOverlay,
	}))
	require.NoError(t, branches.CreateStream(t.Context(), &platstore.Stream{ProjectID: pid, Name: "feature", Parent: "main"}))

	srv.shipInputsChanged(t.Context(), "test-ws", pid, "pr/1")
	assert.Empty(t, events.drain(t, srv), "an overlay's withheld language is not announced")

	srv.shipInputsChanged(t.Context(), "test-ws", pid, "feature")
	got := events.drain(t, srv)
	require.Len(t, got, 1, "the same content on a branch stream is announced")
	assert.Equal(t, "feature", got[0].Data["stream"])
}

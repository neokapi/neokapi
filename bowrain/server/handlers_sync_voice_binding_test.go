package server

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSyncPushInit_UnresolvedVoiceBindingIsChanged: a recipe-owned collection
// whose bound voice profile id the workspace does not hold makes the context
// changed, though the recipe's hash matches, so the push carries the context
// and the commit binds the collection again.
func TestSyncPushInit_UnresolvedVoiceBindingIsChanged(t *testing.T) {
	srv, token := newTestServer(t)
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)
	ctx := t.Context()
	vs, err := voicepg.NewPostgresVoiceStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	srv.VoiceStore = vs
	require.NoError(t, srv.voiceIn("test-ws").CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Scope: "test-ws", Name: "House"}))

	require.NoError(t, srv.ContentStore.CreateCollection(ctx, &store.Collection{
		ProjectID: pid, Name: "docs", Stream: "main",
		Owner: venue.ContextOwnerRecipe, ContextHash: "hash-docs",
		ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: "house"},
	}))
	matching := serverContextHash(map[string]string{"docs": "hash-docs"})

	out := pushInitContext(t, srv, authHeader, pid, matching, []string{"docs"})
	assert.False(t, out.ContextChanged, "a binding that resolves leaves the context unchanged")

	col, err := srv.ContentStore.GetCollectionByName(ctx, pid, "docs", "main")
	require.NoError(t, err)
	col.ConnectorConfig[coreprofile.PropertyProfileID] = "0b9c4f1e-old-uuid"
	require.NoError(t, srv.ContentStore.UpdateCollection(ctx, col))

	out = pushInitContext(t, srv, authHeader, pid, matching, []string{"docs"})
	assert.True(t, out.ContextChanged, "a bound id the workspace does not hold must be bound again")
}

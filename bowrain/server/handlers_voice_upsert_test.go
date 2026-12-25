package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upsertVoiceProfile approves payload as the voice a context scan found, in
// wsID as userID with full permissions.
func upsertVoiceProfile(t *testing.T, srv *Server, wsID, userID, payload string) voiceProfileUpsert {
	t.Helper()
	// A client that read the profile it changes names the revision it read.
	payload = voiceRequestBase(srv, http.MethodPost, payload, wsID)
	c, _ := voiceRequest(srv, http.MethodPost, payload, wsID, userID)
	var req VoiceProfileRequest
	require.NoError(t, c.Bind(&req))
	out, err := srv.upsertVoiceProfile(c.Request().Context(), wsID, requestActorOf(c), req)
	require.NoError(t, err)
	return out
}

// TestVoiceUpsert_CreateThenRepeat proves the upsert creates a workspace
// profile on first contact and that a repeat of identical content is a pure
// no-op: same version, no archived snapshot, action "unchanged".
func TestVoiceUpsert_CreateThenRepeat(t *testing.T) {
	srv := setupVoiceLoopServer(t)
	ctx := context.Background()
	const wsID = "ws-upsert-idem"

	payload := `{
		"name": "Acme Voice",
		"description": "How Acme sounds.",
		"tone": {"formality": "neutral", "personality": ["clear", "direct"]}
	}`

	res := upsertVoiceProfile(t, srv, wsID, "u-1", payload)
	assert.Equal(t, "created", res.Action)
	require.NotNil(t, res.Profile)
	assert.Equal(t, 1, res.Profile.Version)
	assert.Equal(t, wsID, res.Profile.Scope)
	assert.Equal(t, "u-1", res.Profile.CreatedBy)

	res2 := upsertVoiceProfile(t, srv, wsID, "u-1", payload)
	assert.Equal(t, "unchanged", res2.Action)
	require.NotNil(t, res2.Profile)
	assert.Equal(t, res.Profile.ID, res2.Profile.ID, "a repeat matches the existing profile by name")
	assert.Equal(t, 1, res2.Profile.Version, "an unchanged repeat must not bump the version")

	versions, err := srv.voiceIn(wsID).ListProfileVersions(ctx, res.Profile.ID)
	require.NoError(t, err)
	assert.Empty(t, versions, "an unchanged repeat must not archive a snapshot")
}

// TestVoiceUpsert_NewVersionPreservesServerEdits is the no-clobber path: a
// profile edited meanwhile receives the approved one as a NEW version, and the
// edited state is archived in the version history (no field loss).
func TestVoiceUpsert_NewVersionPreservesServerEdits(t *testing.T) {
	srv := setupVoiceLoopServer(t)
	ctx := context.Background()
	const wsID = "ws-upsert-noclobber"

	created := `{
		"name": "Acme Voice",
		"description": "Original description.",
		"tone": {"formality": "neutral"}
	}`
	res := upsertVoiceProfile(t, srv, wsID, "u-1", created)
	require.Equal(t, voiceUpsertCreated, res.Action)
	profileID := res.Profile.ID

	// A server-side edit: a reviewer refines the description → v2 (v1 archived).
	live, err := srv.voiceIn(wsID).GetProfile(ctx, profileID)
	require.NoError(t, err)
	live.Description = "Refined on the server."
	require.NoError(t, updateVoiceProfileAt(ctx, t, srv, live))

	// The approval carries a new tone guideline, and a description that
	// predates the server-side edit.
	pushed := `{
		"name": "Acme Voice",
		"description": "Original description.",
		"tone": {"formality": "neutral", "guidelines": "Lead with the benefit."}
	}`
	res2 := upsertVoiceProfile(t, srv, wsID, "u-2", pushed)
	assert.Equal(t, "updated", res2.Action)
	require.NotNil(t, res2.Profile)
	assert.Equal(t, 3, res2.Profile.Version, "the approved profile lands as a new version")
	assert.Equal(t, "Lead with the benefit.", res2.Profile.Tone.Guidelines)

	// The server-edited state is archived, not lost: v2's snapshot carries the
	// refined description.
	v2, err := srv.voiceIn(wsID).GetProfileVersion(ctx, profileID, 2)
	require.NoError(t, err)
	assert.Equal(t, "Refined on the server.", v2.Snapshot.Description,
		"the state it replaced must be recoverable from the version history")

	// The same approval again compares equal to the live profile and no-ops.
	res3 := upsertVoiceProfile(t, srv, wsID, "u-2", pushed)
	assert.Equal(t, "unchanged", res3.Action)
	assert.Equal(t, 3, res3.Profile.Version)
}

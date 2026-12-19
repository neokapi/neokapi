package server

import (
	"net/http"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVoiceCorrections_ProfileOfTheWorkspace: a correction names a voice
// profile of the request's workspace; another workspace's profile answers 404
// and nothing is stored.
func TestVoiceCorrections_ProfileOfTheWorkspace(t *testing.T) {
	s, owner := newTestServer(t)
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	vs, err := voicepg.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	s.VoiceStore = vs
	addWorkspaceWithOwner(t, s, "ws-b", "wsb", "user-b", "b@example.com")
	require.NoError(t, s.voiceIn("test-ws").CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Scope: "test-ws", Name: "House"}))
	require.NoError(t, s.voiceIn("ws-b").CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "other", Scope: "ws-b", Name: "Other"}))
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "p-mine", Name: "Mine", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "test-ws",
	}))

	correct := func(profileID string) (int, string) {
		rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/p-mine/voice/main/corrections", owner,
			`{"profile_id":"`+profileID+`","original_text":"leverage","corrected_text":"use","dimension":"vocabulary"}`)
		return rec.Code, rec.Body.String()
	}
	stored := func(profileID string) int {
		var n int
		require.NoError(t, db.DB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM voice_corrections WHERE profile_id = $1`, profileID).Scan(&n))
		return n
	}

	for _, id := range []string{"other", "missing"} {
		code, body := correct(id)
		assert.Equal(t, http.StatusNotFound, code, body)
		assert.Zero(t, stored(id), id)
	}

	code, body := correct("house")
	require.Equal(t, http.StatusCreated, code, body)
	assert.Equal(t, 1, stored("house"))
}

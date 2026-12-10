package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// Promoting a suggested rule writes a forbidden term into the workspace's
// terms and a rule decision against the profile, and demoting it removes the
// term. Each route needs both permissions in the workspace: managing voice
// alone does not write terms, and managing terms alone does not decide a
// profile's rules.
func TestPromoteRule_NeedsManageTermsAndManageVoice(t *testing.T) {
	s, owner := newTestServer(t)
	cs := withPostgresTerms(t, s)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	s.VoiceStore = vs
	ctx := t.Context()
	// The workspace's terms and voice are what its projects' logs fold to.
	boundProject(t, cs, "p-promote", "prj_promoteaaaaaaaaaaaaaaaaaaaaa")

	voiceOnly := addWorkspaceMember(t, s, "voice-only", "voice-only@example.com", platauth.RoleMember)
	termsOnly := addWorkspaceMember(t, s, "terms-only", "terms-only@example.com", platauth.RoleViewer)
	require.NoError(t, s.AuthStore.SetWorkspaceRoleOverride(ctx, "test-ws", platauth.RoleMember, platauth.PermViewContent|platauth.PermManageVoice))
	require.NoError(t, s.AuthStore.SetWorkspaceRoleOverride(ctx, "test-ws", platauth.RoleViewer, platauth.PermViewContent|platauth.PermManageTerms))

	rec := serve(t, s, http.MethodPost, "/api/v1/test/voice-profiles", owner, VoiceProfileRequest{Name: "House", Description: "plain"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var profile coreprofile.VoiceProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &profile))
	route := "/api/v1/test/voice-profiles/" + profile.ID

	held := func(text string) bool {
		t.Helper()
		tb, err := s.wsStores.getTerms(ctx, "test")
		require.NoError(t, err)
		concepts, _, err := tb.Search(ctx, text, "", "", 0, 10)
		require.NoError(t, err)
		for _, c := range concepts {
			for _, term := range c.Terms {
				if term.Text == text {
					return true
				}
			}
		}
		return false
	}
	rule := map[string]string{"term": "leverage", "replacement": "use"}

	for name, token := range map[string]string{"voice only": voiceOnly, "terms only": termsOnly} {
		rec := serve(t, s, http.MethodPost, route+"/promote-rule", token, rule)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", name, rec.Body.String())
		assert.False(t, held("leverage"), "%s: a refused promotion writes no term", name)
	}

	rec = serve(t, s, http.MethodPost, route+"/promote-rule", owner, rule)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(t, held("leverage"), "the owner's promotion lands in the terms")

	for name, token := range map[string]string{"voice only": voiceOnly, "terms only": termsOnly} {
		rec := serve(t, s, http.MethodPost, route+"/demote-rule", token, map[string]string{"term": "leverage"})
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", name, rec.Body.String())
		assert.True(t, held("leverage"), "%s: a refused demotion leaves the term", name)
	}
}

package server

import (
	"net/http"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEvaluateRule_NeedsViewOnTheProject: evaluating a rule reads the named
// project's content, so the caller needs view permission on that project as
// well as manage_voice.
func TestEvaluateRule_NeedsViewOnTheProject(t *testing.T) {
	s, owner := newTestServer(t)
	ctx := t.Context()
	vs, err := voicepg.NewPostgresVoiceStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	s.VoiceStore = vs
	require.NoError(t, vs.CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Scope: "test-ws", Name: "House"}))

	for _, id := range []string{"p-open", "p-closed"} {
		require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
			ID: id, Name: id, DefaultSourceLanguage: "en",
			TargetLanguages: []model.LocaleID{"nb"}, WorkspaceID: "test-ws",
		}))
		b := &model.Block{ID: "b-" + id, Translatable: true, SourceLocale: "en"}
		b.SetSourceText("synergy in " + id)
		require.NoError(t, s.ContentStore.StoreItem(ctx, id, "main", &platstore.Item{Name: "en.json", Format: "json"}))
		require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, id, "main", "en.json", []*model.Block{b}))
	}
	admin := addWorkspaceMember(t, s, "admin-eval", "admin-eval@example.com", platauth.RoleAdmin)
	require.NoError(t, s.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: "admin-eval",
		ProjectID: "p-closed", DeniedPerms: platauth.PermViewContent,
	}, nil))

	evaluate := func(token, project string) (int, string) {
		rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/voice-profiles/house/evaluate-rule", token,
			`{"term":"synergy","replacement":"cooperation","project_id":"`+project+`"}`)
		return rec.Code, rec.Body.String()
	}

	code, body := evaluate(admin, "p-closed")
	assert.Equal(t, http.StatusNotFound, code, body)
	assert.NotContains(t, body, "synergy in")

	code, body = evaluate(admin, "p-open")
	assert.Equal(t, http.StatusOK, code, body)
	code, body = evaluate(owner, "p-closed")
	assert.Equal(t, http.StatusOK, code, body)
}

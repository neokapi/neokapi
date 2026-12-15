package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Saving a pseudo-ai provider config is refused for a workspace the operator
// has not listed, and accepted for one it has. Other provider types are not
// affected.
func TestSaveProviderConfig_PseudoAIIsGatedByWorkspace(t *testing.T) {
	s, ownerToken := newTestServer(t) // owns "test-ws" (slug "test")
	pgdb := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(pgdb)
	require.NoError(t, err)
	s.ProviderStore = bstore.NewProviderConfigStore(pgdb.DB, nil)

	body := `{"provider_type":"pseudo-ai","name":"pseudo"}`
	code, resp := doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken, body)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, resp, "BOWRAIN_PSEUDO_AI_WORKSPACES")
	configs, err := s.ProviderStore.List(t.Context(), "test-ws")
	require.NoError(t, err)
	assert.Empty(t, configs, "a refused config is not stored")

	assert.Equal(t, http.StatusCreated,
		do(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken, `{"provider_type":"openai","name":"own"}`),
		"other provider types are not gated")

	s.Config.PseudoAI = jobs.ParsePseudoAIAccess("test-ws")
	assert.Equal(t, http.StatusCreated,
		do(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken, body),
		"a listed workspace saves a pseudo-ai config")
}

// The connection test refuses pseudo-ai the same way, so an unlisted
// workspace cannot run it through the test endpoint either.
func TestTestProviderConfig_PseudoAIIsGatedByWorkspace(t *testing.T) {
	s, ownerToken := newTestServer(t)
	body := `{"provider_type":"pseudo-ai","base_url":"latency=none","name":"pseudo"}`

	code, resp := doWithBody(t, s, http.MethodPost, "/api/v1/test/providers/test", ownerToken, body)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, resp, "not enabled for this workspace")
}

// The settings page offers no pseudo-ai: it is saved through the API by a
// listed workspace.
func TestInfoOmitsPseudoAI(t *testing.T) {
	s, ownerToken := newTestServer(t)
	code, resp := doWithBody(t, s, http.MethodGet, "/api/v1/info", ownerToken, "")
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, resp, `"pseudo-ai"`)
}

// Interactive translation in the editor refuses a pseudo-ai provider for an
// unlisted workspace and runs it for a listed one.
func TestEditorAITranslate_PseudoAIIsGatedByWorkspace(t *testing.T) {
	ctx := t.Context()
	cs, voiceCtx, _ := editorVoiceContextFixture(t)
	req := TranslateRequest{TargetLocale: "fr", Provider: "pseudo-ai", APIKey: "unused"}

	_, err := editorAITranslate(ctx, cs, commitFor(t, cs, "p1"), nil, nil, "p1", "main", "hello.txt",
		req, nil, "ws-1", "acme", jobs.PlatformProviderConfig{}, voiceCtx, jobs.PseudoAIAccess{})
	require.ErrorContains(t, err, "not enabled for this workspace")

	t.Setenv("KAPI_PSEUDO_AI", "latency=none")
	stats, err := editorAITranslate(ctx, cs, commitFor(t, cs, "p1"), nil, nil, "p1", "main", "hello.txt",
		req, nil, "ws-1", "acme", jobs.PlatformProviderConfig{}, voiceCtx, jobs.ParsePseudoAIAccess("ws-1"))
	require.NoError(t, err)
	assert.Equal(t, 1, stats.TranslatedBlocks)
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main", ItemName: "hello.txt"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.NotEmpty(t, stored[0].Block.TargetText("fr"))
}

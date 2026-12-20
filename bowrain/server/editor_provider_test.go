package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/jobs"
)

// With no platform provider, an editor translation that names no provider, or
// one the server does not have, is refused and writes nothing. No canned
// output stands in for a model.
func TestEditorAITranslate_RefusesAMissingOrUnknownProvider(t *testing.T) {
	ctx := t.Context()
	cs, voiceCtx, _ := editorVoiceContextFixture(t)
	for _, req := range []TranslateRequest{
		{TargetLocale: "fr"},
		{TargetLocale: "fr", Provider: "opeanai"},
		{TargetLocale: "fr", Provider: "opeanai", APIKey: "sk-test"},
	} {
		_, err := editorAITranslate(ctx, cs, commitFor(t, cs, "p1"), nil, nil, "p1", "main", "hello.txt",
			req, nil, "ws-1", "acme", jobs.PlatformProviderConfig{}, voiceCtx, jobs.PseudoAIAccess{})
		require.ErrorIs(t, err, credentials.ErrUnknownProvider, "%+v", req)
	}
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main", ItemName: "hello.txt"})
	require.NoError(t, err)
	for _, sb := range stored {
		assert.Empty(t, sb.Block.TargetText("fr"), "nothing is written")
	}
}

// Testing a provider config of a type the server does not have answers 400
// with the reason, rather than testing a canned provider and answering OK.
func TestProviderConfigTest_RefusesAnUnknownType(t *testing.T) {
	s, ownerToken := newTestServer(t)
	code, body := doWithBody(t, s, http.MethodPost, "/api/v1/test/providers/test", ownerToken,
		`{"provider_type":"opeanai","name":"typo","api_key":"sk-test"}`)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, "unknown AI provider")
	assert.Contains(t, body, "opeanai")
}

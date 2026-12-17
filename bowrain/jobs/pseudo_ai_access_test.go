package jobs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corestore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

func TestParsePseudoAIAccess(t *testing.T) {
	a := ParsePseudoAIAccess(" JebbHM4U, ws-2\nws-3 ")
	assert.Equal(t, 3, a.Len())
	assert.True(t, a.Allows("JebbHM4U"))
	assert.True(t, a.Allows("ws-3"))
	assert.False(t, a.Allows("bowrain-hq"), "a slug is not an id")
	assert.False(t, a.Allows(""))

	var none PseudoAIAccess
	assert.False(t, none.Allows("JebbHM4U"), "the zero value allows no workspace")
	assert.Equal(t, 0, ParsePseudoAIAccess("").Len())
}

func TestPseudoAIAccessChecksOnlyPseudoAI(t *testing.T) {
	a := ParsePseudoAIAccess("ws-allowed")
	require.NoError(t, a.CheckProvider("pseudo-ai", "ws-allowed"))
	require.NoError(t, a.CheckProvider("openai", "ws-other"))
	require.NoError(t, a.CheckProvider("demo", "ws-other"))
	err := a.CheckProvider("pseudo-ai", "ws-other")
	require.ErrorContains(t, err, "not enabled for this workspace")
	assert.ErrorContains(t, err, PseudoAIWorkspacesEnv)
}

// A translation job on a pseudo-ai config builds the provider only for a
// listed workspace. A config saved while the workspace was listed stops
// working once it is not.
func TestResolveProvider_PseudoAIIsGatedByWorkspace(t *testing.T) {
	cfg := bstore.ProviderConfig{ID: "cfg-p", WorkspaceID: "ws-a", Type: string(aiprovider.PseudoAI)}
	job := &TranslationJob{ProviderConfigID: "cfg-p", WorkspaceID: "ws-a"}

	deps := &WorkerDeps{ProviderStore: &fakeProviderResolver{cfg: cfg}, PseudoAI: ParsePseudoAIAccess("ws-a")}
	resolved, err := resolveProvider(t.Context(), deps, job)
	require.NoError(t, err)
	assert.Equal(t, aiprovider.PseudoAI, resolved.LLM.Name())
	assert.Equal(t, ProviderSourceBYO, resolved.Source, "pseudo-ai burns no credits")
	_ = resolved.LLM.Close()

	deps.PseudoAI = ParsePseudoAIAccess("ws-b")
	_, err = resolveProvider(t.Context(), deps, job)
	require.ErrorContains(t, err, "not enabled for this workspace")
}

func TestResolveExtractionProvider_PseudoAIIsGatedByWorkspace(t *testing.T) {
	store := fakeWorkspaceProviders{saved: map[string]bstore.ProviderConfig{
		"ws-a": {ID: "cfg-p", WorkspaceID: "ws-a", Type: string(aiprovider.PseudoAI)},
	}}
	job := &ExtractionJob{ID: "job-1", WorkspaceID: "ws-a"}
	proj := &corestore.Project{ID: "proj-1"}

	deps := &ExtractionWorkerDeps{
		Platform:      &PlatformProviderConfig{Provider: "demo"},
		ProviderStore: store,
		PseudoAI:      ParsePseudoAIAccess("ws-a"),
	}
	got, err := resolveExtractionProvider(context.Background(), deps, job, proj)
	require.NoError(t, err)
	assert.Equal(t, aiprovider.PseudoAI, got.LLM.Name())

	deps.PseudoAI = PseudoAIAccess{}
	_, err = resolveExtractionProvider(context.Background(), deps, job, proj)
	require.ErrorContains(t, err, "not enabled for this workspace")
}

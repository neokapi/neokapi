package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
)

// newCheckout scaffolds a kapi project in a directory of its own, as `kapi
// init` does, which mints the recipe an id.
func newCheckout(t *testing.T) (root, recipePath string) {
	t.Helper()
	root = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("# Fjordline\n\nReuse comes from the content memory.\n\nThe Quay is where the ferry docks.\n"), 0o644))
	res, err := host.InitProjectContext(t.Context(), root, host.InitOptions{Name: "Fjordline"})
	require.NoError(t, err)
	require.True(t, res.IDMinted)
	return root, res.RecipePath
}

// A project made in the web holds its identity and its log from the start. A
// checkout initialised against it adopts its context key, writing it into the
// recipe in place of the id `kapi init` minted a moment before, pulls the
// project's log, and holds what the web recorded. A checkout with context
// recorded under an id of its own is refused rather than re-keyed, so no
// project ever has two identities.
func TestCheckoutAdoptsTheIdentityOfAWebProject(t *testing.T) {
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	s, token := newTestServer(t)
	withPostgresTerms(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()

	rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/projects", token,
		`{"name":"Fjordline","default_source_language":"en","target_languages":["nb"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var web platstore.Project
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &web))
	require.NotEmpty(t, web.ContextKey)

	// The web records a concept in the project's log before any checkout.
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/concepts", token,
		`{"domain":"harbour","terms":[{"text":"berth","locale":"en","status":"approved"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var berth venue.ConceptInfo
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &berth))

	root, recipePath := newCheckout(t)
	minted, err := coreproj.LoadWithOptions(recipePath, coreproj.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)

	a := &host.App{}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	adopted, err := a.AdoptProjectID(ctx, recipePath, web.ContextKey)
	require.NoError(t, err)
	assert.Equal(t, host.IDAdoption{ID: web.ContextKey, Written: true, Replaced: minted.ID}, adopted)
	got, err := coreproj.LoadWithOptions(recipePath, coreproj.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	assert.Equal(t, web.ContextKey, got.ID, "the recipe answers to the project's identity")

	again, err := a.AdoptProjectID(ctx, recipePath, web.ContextKey)
	require.NoError(t, err)
	assert.False(t, again.Written, "adopting again writes nothing")

	remote := contextRemote(t, hs.URL, "test", web.ID, token)
	synced, err := a.SyncProjectContextWith(ctx, root, remote, true, false)
	require.NoError(t, err)
	require.NotNil(t, synced.Pull)
	assert.Positive(t, synced.Pull.Merged, "the checkout pulls the project's log")
	w, err := a.Projector(ctx, root)
	require.NoError(t, err)
	assert.Equal(t, workspace.ProjectKey(web.ContextKey), w.Key())
	local, err := w.Terms().Concepts(ctx)
	require.NoError(t, err)
	var ids []string
	for _, c := range local {
		ids = append(ids, c.ID)
	}
	assert.Contains(t, ids, berth.ID, "the checkout holds what the web recorded")

	// What the checkout records continues the same log.
	rule, err := a.RecordContextObservation(ctx, host.ContextObserveRequest{
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s-adopt"},
		Project: recipePath, Term: "Reuse", InsteadOf: []string{"recycling"},
		Evidence: []optypes.Evidence{{Path: "README.md", Quote: "Reuse comes from the content memory."}},
	})
	require.NoError(t, err)
	synced, err = a.SyncProjectContextWith(ctx, root, remote, false, true)
	require.NoError(t, err)
	_, kinds := logKinds(t, s, web.ID)
	assert.Contains(t, kinds, contextop.OpKindPrefix+string(contextop.KindObserve), "the push lands in the project's log: %s", rule.ID)

	// A checkout with context recorded under its own id keeps it.
	_, otherRecipe := newCheckout(t)
	_, err = a.RecordContextObservation(ctx, host.ContextObserveRequest{
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s-other"},
		Project: otherRecipe, Term: "Quay", InsteadOf: []string{"wharf"},
		Evidence: []optypes.Evidence{{Path: "README.md", Quote: "The Quay is where the ferry docks."}},
	})
	require.NoError(t, err)
	before, err := os.ReadFile(otherRecipe)
	require.NoError(t, err)
	_, err = a.AdoptProjectID(ctx, otherRecipe, web.ContextKey)
	var conflict *host.IdentityConflictError
	require.ErrorAs(t, err, &conflict)
	after, err := os.ReadFile(otherRecipe)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "a refused adoption writes nothing")
}

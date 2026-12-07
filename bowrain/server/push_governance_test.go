package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/venue/client"
)

const governedPushRecipe = `version: v1
name: governed
defaults:
  source_language: en
  target_languages: [fr]
  voice: {profile: house}
profiles:
  app:
    channels:
      - id: buttons
        surface: phone
collections:
  - name: ui
    channel: app/buttons
    content:
      - path: locales/toolbar.json
        constraints: {max_chars: 12}
      - path: locales/*.json
`

// recipeContext is the push context a recipe declares, governance included.
func recipeContext(t *testing.T, src string, edit func(*project.KapiProject)) *client.PushContext {
	t.Helper()
	var p project.KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	if edit != nil {
		edit(&p)
	}
	require.NoError(t, p.Validate())
	pc := client.NewPushContext(nil)
	var err error
	pc.Governance, pc.GovernanceDigest, err = project.EncodeGovernance(&p)
	require.NoError(t, err)
	return pc
}

// A push carries the recipe's governance document, the server resolves
// governance through it, and the next push after a recipe edit replaces it. A
// push whose document the server holds sends none.
func TestPushCarriesTheGovernanceDocument(t *testing.T) {
	srv, token := newTestServer(t)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	ctx := t.Context()

	created, err := client.CreateAuthenticatedProject(ctx, ts.URL, token,
		client.NewProject{Name: "Governed", SourceLocale: "en", TargetLocales: []string{"fr"}}, "")
	projectID := created.ID
	require.NoError(t, err)
	c := client.NewWorkspaceBowrainClient(ts.URL, "test", projectID, token)

	held := func() *platstore.ProjectGovernance {
		t.Helper()
		g, err := srv.ContentStore.(platstore.GovernanceReader).GetProjectGovernance(ctx, projectID, "main")
		require.NoError(t, err)
		return g
	}
	explain := func(path string) contextnav.ExplainAnswer {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test/"+projectID+"/context/explain?path="+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var a contextnav.ExplainAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &a))
		return a
	}
	aspect := func(a contextnav.ExplainAnswer, name string) contextnav.Aspect {
		for _, as := range a.Aspects {
			if as.Aspect == name {
				return as
			}
		}
		t.Fatalf("no %s aspect", name)
		return contextnav.Aspect{}
	}

	block := model.NewBlock("save", "Save")
	items := []client.ItemMeta{{Name: "locales/toolbar.json", Format: "json", Collection: "ui"}}
	first := recipeContext(t, governedPushRecipe, nil)
	_, err = c.Push(ctx, map[string][]*model.Block{"locales/toolbar.json": {block}}, items, first, nil)
	require.NoError(t, err)
	drainPushQueue(t, srv)

	g := held()
	require.NotNil(t, g, "the push stored the governance document")
	assert.Equal(t, first.GovernanceDigest, g.Digest)

	a := explain("locales/toolbar.json")
	assert.Equal(t, "app/buttons", a.Point)
	assert.Equal(t, "house", aspect(a, contextnav.AspectVoice).Binding, "the voice the recipe binds is traced")
	require.NotNil(t, aspect(a, contextnav.AspectConstraints).Constraint)
	assert.Equal(t, 12, aspect(a, contextnav.AspectConstraints).Constraint.MaxChars, "the content item's own constraint")

	// A push of the same recipe sends no document: the server holds it.
	_, err = c.Push(ctx, map[string][]*model.Block{"locales/toolbar.json": {block}}, items, first, nil)
	require.NoError(t, err)
	drainPushQueue(t, srv)
	assert.Equal(t, g.PushedAt, held().PushedAt, "an unchanged document is not written again")

	// A recipe edit: the next push replaces the document.
	edited := recipeContext(t, governedPushRecipe, func(p *project.KapiProject) {
		p.Collections[0].Content[0].Constraints.MaxChars = 20
	})
	require.NotEqual(t, first.GovernanceDigest, edited.GovernanceDigest)
	_, err = c.Push(ctx, map[string][]*model.Block{"locales/toolbar.json": {block}}, items, edited, nil)
	require.NoError(t, err)
	drainPushQueue(t, srv)
	assert.Equal(t, edited.GovernanceDigest, held().Digest)
	assert.Equal(t, 20, aspect(explain("locales/toolbar.json"), contextnav.AspectConstraints).Constraint.MaxChars)

	// The server's own checks and drafts read the item's constraint from it.
	coll := &platstore.Collection{Name: "ui"}
	assert.Equal(t, 20, platstore.ItemConstraints(ctx, srv.ContentStore, projectID, "main", coll, "locales/toolbar.json").MaxChars)
	menu := platstore.ItemConstraints(ctx, srv.ContentStore, projectID, "main", coll, "locales/menu.json")
	assert.Zero(t, menu.MaxChars, "an item without its own limit has no hard limit")
	assert.Equal(t, "phone", menu.Surface, "and sits at its channel's surface")
}

// A governance document the server cannot read refuses the push before
// anything is stored.
func TestPushRefusesAnUnreadableGovernanceDocument(t *testing.T) {
	srv, token := newTestServer(t)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	ctx := t.Context()

	created, err := client.CreateAuthenticatedProject(ctx, ts.URL, token,
		client.NewProject{Name: "Unreadable", SourceLocale: "en", TargetLocales: []string{"fr"}}, "")
	projectID := created.ID
	require.NoError(t, err)
	c := client.NewWorkspaceBowrainClient(ts.URL, "test", projectID, token)
	pc := client.NewPushContext(nil)
	pc.Governance = json.RawMessage(`{"version":99,"recipe":{}}`)
	pc.GovernanceDigest = project.GovernanceDigest(pc.Governance)
	_, err = c.Push(ctx, map[string][]*model.Block{"a.json": {model.NewBlock("a", "A")}},
		[]client.ItemMeta{{Name: "a.json", Format: "json"}}, pc, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "governance document")
	g, err := srv.ContentStore.(platstore.GovernanceReader).GetProjectGovernance(ctx, projectID, "main")
	require.NoError(t, err)
	assert.Nil(t, g)
}

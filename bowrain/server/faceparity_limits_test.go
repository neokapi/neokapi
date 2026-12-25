package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/surface"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
	"github.com/neokapi/neokapi/host/facetest/fixture"
)

// The server leg of the face parity record for a block's limit.
//
// The fixture's docs channel names a surface, and the docs folder's context
// file names the slot kind. The surface profile and the allowance live in the checkout's
// context store, written through the projector as surface.write operations.
// The server holds the recipe's governance document a push carried and the
// operation log the checkout pushed, folds the surface writes out of the log
// (projector.SurfacesAsOf) and resolves the block's limit through the same
// recipe resolution. Both venues hold the guide paragraph to the same limit
// and count it alike.
func TestFaceParity_ServerBlockLimitMatchesTheCheckout(t *testing.T) {
	p := facetest.Write(t)
	ctx := t.Context()

	raw, err := os.ReadFile(p.Recipe)
	require.NoError(t, err)
	recipe := strings.Replace(string(raw), "    channels: [docs]\n", "    channels:\n      - id: docs\n        surface: helpdesk\n", 1)
	require.NotEqual(t, string(raw), recipe)
	require.NoError(t, os.WriteFile(p.Recipe, []byte(recipe), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(p.Recipe), "docs", project.ContextFileName), []byte("kind: body\n"), 0o644))

	a := &host.App{}
	a.ActAs(host.TestPerson)
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	cmd := host.NewEnvCommand(ctx, "parity")
	host.AddProjectFlag(cmd)
	host.AddResourceFlags(cmd)
	require.NoError(t, cmd.Flags().Set("project", p.Recipe))

	_, err = a.PutSurface(cmd, &surface.Profile{
		ID: "helpdesk", FormFactor: "desktop", Modality: surface.ModalityScreen,
		Slots: map[string]surface.Slot{"body": {MaxChars: 20, MaxLines: 2}},
	})
	require.NoError(t, err)
	_, err = a.SetAllowance(cmd, "nb", "30", false)
	require.NoError(t, err)

	// The local answer: the guide paragraph's page.
	doc, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindDocument, ID: fixture.NavDocument},
	})
	require.NoError(t, err)
	localKey := fixture.NavBlockKey(t, doc)
	local, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: localKey}})
	require.NoError(t, err)
	require.Len(t, local.Limits, 1, "the source is measured; the fixture holds no translation of it")
	require.NotNil(t, local.Limits[0].Limit.Guide, "the surface's guidance binds locally: %+v", local.Limits[0])
	assert.Equal(t, 20, local.Limits[0].Limit.Guide.MaxChars)
	assert.True(t, local.Limits[0].OverGuidance, "the paragraph runs past the guidance")

	// The project on the server: the governance document, the operation log
	// holding the surface writes, and the paragraph, as a push lands them.
	srv, token := newTestServer(t)
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	proj := &platstore.Project{
		Name: "Fjordline", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))
	loaded, err := project.Load(p.Recipe)
	require.NoError(t, err)
	gov, digest, err := project.EncodeGovernance(loaded)
	require.NoError(t, err)
	applier, ok := srv.ContentStore.(platstore.PushApplyStore)
	require.True(t, ok)
	require.NoError(t, applier.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: proj.ID, Stream: "main", Digest: digest, Document: gov,
		})
	}))
	pkg, _, err := a.ProjectContextPackage(ctx, p.Recipe)
	require.NoError(t, err)
	var objects []workspace.Object
	for _, d := range pkg.Layout {
		objects = append(objects, workspace.Object{Name: d.Path, Data: d.Data})
	}
	require.NoError(t, contextRemote(t, hs.URL, "test", proj.ID, token).Put(ctx, objects...))

	col := &platstore.Collection{
		ID: proj.ID + "-docs", ProjectID: proj.ID, Name: "Docs", Kind: platstore.CollectionUploaded,
		Stream: "main", Owner: venue.ContextOwnerRecipe,
	}
	require.NoError(t, srv.ContentStore.CreateCollection(ctx, col)) //nolint:exhaustruct // name and stream place it
	require.NoError(t, srv.ContentStore.StoreItem(ctx, proj.ID, "main", &platstore.Item{
		ProjectID: proj.ID, Name: fixture.NavDocument, Format: "file", ItemType: "file", CollectionID: col.ID,
	}))
	label := local.Subject.Ref.Label
	require.NotEmpty(t, label)
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, proj.ID, "main", fixture.NavDocument,
		[]*model.Block{model.NewBlock(label, local.Content.Source.Text)}))

	get := func(path string, out any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test/"+proj.ID+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
	}
	var serverDoc contextnav.NeighboursAnswer
	get("/context/neighbours?node="+url.QueryEscape("document:"+fixture.NavDocument), &serverDoc)
	var server contextnav.NeighboursAnswer
	get("/context/neighbours?node="+url.QueryEscape("block:"+fixture.NavBlockKey(t, &serverDoc)), &server)

	// The local answer as the CLI's --json and an MCP tool print it, the form
	// the route's body takes.
	wire, err := json.Marshal(local.Limits)
	require.NoError(t, err)
	var want []contextnav.BlockLimit
	require.NoError(t, json.Unmarshal(wire, &want))
	assert.Equal(t, want, server.Limits, "the server holds the block to the limit the checkout does")

	// The point checks and the draft read the same constraint, with the
	// allowance the log holds.
	c, err := platstore.ItemConstraints(ctx, srv.ContentStore, proj.ID, "main", col, fixture.NavDocument)
	require.NoError(t, err)
	assert.Equal(t, "helpdesk", c.Surface)
	require.NotNil(t, c.Profile, "the surface carries its profile from the log")
	assert.Equal(t, constraint.Percent(30), c.Allowance["nb"])
}

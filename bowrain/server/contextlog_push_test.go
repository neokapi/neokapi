package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/devenvtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
)

// What kapi records travels whole. A rule kapi records and a person keeps
// is a context operation and the terms write it leads to; the checkout's
// package carries both, and once pushed the server's log holds them and folds
// to the kept concept, as the checkout's own store holds it.
func TestContextLogPush_KapisOperationsReachTheServersLog(t *testing.T) {
	// A data root of its own: the context operations and the store writes
	// share the machine's workspace.
	devenvtest.DataRoot(t)
	p := facetest.Write(t)
	ctx := t.Context()
	a := &host.App{}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)

	person := optypes.Actor{Kind: optypes.ActorPerson, Name: "asgeir"}
	rule, err := a.RecordContextObservation(ctx, host.ContextObserveRequest{
		Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s-push"}, Project: p.Recipe,
		Term: "Reuse", InsteadOf: []string{"recycling"},
		Evidence: []optypes.Evidence{{Path: "docs/guide.md", Quote: "Reuse comes from the content memory."}},
	})
	require.NoError(t, err)
	kept, err := a.KeepContextOperation(ctx, host.ContextKeepRequest{Actor: person, Project: p.Recipe, ID: rule.ID})
	require.NoError(t, err)

	w, err := a.Projector(ctx, p.Root)
	require.NoError(t, err)
	local, err := w.Terms().Concepts(ctx)
	require.NoError(t, err)

	srv, token := newTestServer(t)
	withPostgresTerms(t, srv)
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	proj := &platstore.Project{
		Name: "Fjordline", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))
	pkg, _, err := a.ProjectContextPackage(ctx, p.Recipe)
	require.NoError(t, err)
	var objects []workspace.Object
	for _, d := range pkg.Layout {
		objects = append(objects, workspace.Object{Name: d.Path, Data: d.Data})
	}
	require.NoError(t, contextRemote(t, hs.URL, "test", proj.ID, token).Put(ctx, objects...))
	// The checkout holds governed terms, which wait for a review.
	require.Len(t, reviewPushedTerms(t, srv, token), 1)

	log, key, err := srv.ProjectLog(ctx, proj.ID)
	require.NoError(t, err)
	require.Equal(t, w.Key(), key)
	ops, err := log.Select(ctx, workspace.OpQuery{Project: key})
	require.NoError(t, err)
	held := map[string]string{}
	for _, op := range ops {
		held[op.ID] = op.Kind
	}
	assert.Equal(t, contextop.OpKindPrefix+string(contextop.KindObserve), held[rule.ID], "the observation reached the server")
	assert.Equal(t, contextop.OpKindPrefix+string(contextop.KindKeep), held[kept.ID], "the keep reached the server")

	folded, err := projector.ConceptsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	require.Len(t, folded, len(local), "the server's log folds to the checkout's terms")
	for i := range local {
		assert.Equal(t, local[i].ID, folded[i].ID)
		assert.Equal(t, local[i].Terms, folded[i].Terms)
	}
	var reuse bool
	for _, c := range folded {
		for _, term := range c.Terms {
			reuse = reuse || term.Text == "Reuse"
		}
	}
	assert.True(t, reuse, "the kept rule's concept is in the server's fold")
}

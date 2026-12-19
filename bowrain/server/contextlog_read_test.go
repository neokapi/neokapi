package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The operation log a checkout pushes is the log the server reads: folded as
// of the same instants, it gives the terms and voice profiles the checkout's
// own stores held then.
func TestProjectLog_FoldsAsTheCheckoutDoes(t *testing.T) {
	srv, token := newTestServer(t)
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()

	p := &platstore.Project{
		Name: "log", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, p))

	// A checkout's workspace and projector, as kapi opens them.
	const key = workspace.ProjectKey("prj_serverlogserverlogserverlog")
	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	contextDB, err := ws.Context(ctx, key)
	require.NoError(t, err)
	db, err := projectdb.Open(ctx, project.LayoutAt(root), projectdb.WithWorkspace(projectdb.Stores{Context: contextDB, Graph: ws.Registry()}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	w, err := projector.ForProject(ws, key, db)
	require.NoError(t, err)

	berth := termtypes.Concept{ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermPreferred}}}
	require.NoError(t, w.Terms().AddConcept(ctx, berth))
	require.NoError(t, w.Voice().CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain."}))
	berth.Terms[0].Text = "mooring"
	require.NoError(t, w.Terms().AddConcept(ctx, berth))
	require.NoError(t, w.Voice().UpdateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain and direct."}))

	sync := ws.NewSync(contextRemote(t, hs.URL, "test", p.ID, token), key, w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
	_, err = sync.Push(ctx)
	require.NoError(t, err)
	// The preferred terms are governed, so they wait until another member
	// approves them.
	approveWaiting(t, srv, p.ID)

	log, bound, err := srv.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, key, bound, "the push bound the project's context to the checkout's key")

	// Every instant the checkout's log recorded a write at, and the whole log.
	// The instants come off the log itself, so both sides read one clock.
	var instants []time.Time
	for _, kind := range []string{projector.KindTerms, projector.KindVoice} {
		ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: kind})
		require.NoError(t, err)
		require.Len(t, ops, 2)
		for _, op := range ops {
			instants = append(instants, op.At)
		}
	}
	instants = append(instants, time.Time{})
	for _, at := range instants {
		want, err := projector.ConceptsAsOf(ctx, ws, key, at)
		require.NoError(t, err)
		got, err := projector.ConceptsAsOf(ctx, log, key, at)
		require.NoError(t, err)
		assert.Equal(t, want, got, "terms as of %v", at)

		wantVoice, err := projector.VoiceProfilesAsOf(ctx, ws, key, at)
		require.NoError(t, err)
		gotVoice, err := projector.VoiceProfilesAsOf(ctx, log, key, at)
		require.NoError(t, err)
		require.Len(t, gotVoice, len(wantVoice), "voice as of %v", at)
		if _, ok := wantVoice["house"]; !ok {
			continue
		}
		require.Contains(t, gotVoice, "house")
		assert.Equal(t, wantVoice["house"].Version, gotVoice["house"].Version)
		assert.Equal(t, coreprofile.RenderVoiceGuideCompact(wantVoice["house"]), coreprofile.RenderVoiceGuideCompact(gotVoice["house"]),
			"voice as of %v", at)
	}
	got, err := projector.ConceptsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "mooring", got[0].Terms[0].Text, "the whole log holds the last write")
}

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/pinned"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// pinnedCheckout is a checkout of a project as kapi opens it: its workspace,
// its project store and its projector.
type pinnedCheckout struct {
	ws  *workspace.Workspace
	db  *projectdb.DB
	w   *projector.Projector
	key workspace.ProjectKey
}

func openPinnedCheckout(t *testing.T, key workspace.ProjectKey) pinnedCheckout {
	t.Helper()
	ctx := t.Context()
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
	return pinnedCheckout{ws: ws, db: db, w: w, key: key}
}

// memberToken adds a member to the test workspace and returns their token.
func memberToken(t *testing.T, s *Server, userID string, role platauth.Role) string {
	t.Helper()
	ctx := t.Context()
	user := &platauth.User{ID: userID, Email: userID + "@example.com", Name: userID}
	require.NoError(t, s.AuthStore.CreateUser(ctx, user))
	require.NoError(t, s.AuthStore.AddMember(ctx, "test-ws", userID, role))
	token, err := platauth.GenerateToken(user, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	return token
}

func listPinned(t *testing.T, s *Server, pid, token string) []pinned.Collection {
	t.Helper()
	rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/"+pid+"/context/pinned", token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out PinnedListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Collections
}

// pinnedProject creates a project of the test workspace.
func pinnedProject(t *testing.T, s *Server) *platstore.Project {
	t.Helper()
	p := &platstore.Project{
		Name: "pins", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), p))
	return p
}

// One history both ways. A project setting kapi writes travels in a push and
// the server folds it; a collection the web pins is a settings.write in the
// project's log, which a pull applies to the checkout's store. Both sides fold
// to the same settings and the same collections.
func TestPinned_KapiAndTheWebShareOneHistory(t *testing.T) {
	s, token := newTestServer(t)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	p := pinnedProject(t, s)

	// Before any push the project holds no log to write to.
	rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned", token, `{"name":"x"}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	// kapi: a shared filter, through the checkout's projector, pushed.
	co := openPinnedCheckout(t, "prj_pinnedpinnedpinnedpinnedpin")
	require.NoError(t, co.w.Settings().Put(ctx, projectdb.SettingSavedFilters, `[{"id":"docs"}]`))
	sync := co.ws.NewSync(contextRemote(t, hs.URL, "test", p.ID, token), co.key, co.w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
	_, err := sync.Push(ctx)
	require.NoError(t, err)

	// The web: a collection with one pin, then a second pin.
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned", token,
		`{"name":"Release blockers","items":[{"ref":"concept:c-berth"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, "test-user", created.CreatedBy, "the creator is the member who wrote it")
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID+"/items", token,
		`{"items":[{"ref":"block:k1_greeting","note":"check the tone"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// kapi pulls the web's collection.
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	local, err := co.db.Settings(ctx, pinned.Prefix)
	require.NoError(t, err)
	server := listPinned(t, s, p.ID, token)
	assert.Equal(t, server, pinned.FromSettings(local), "the checkout and the server hold one set of collections")
	require.Len(t, server, 1)
	require.Len(t, server[0].Items, 2)
	assert.Equal(t, "check the tone", server[0].Items[1].Note)

	// The server's log folds to the checkout's settings, the kapi filter included.
	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	fromServer, err := projector.SettingsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	fromKapi, err := projector.SettingsAsOf(ctx, co.ws, co.key, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, fromKapi, fromServer)
	assert.Equal(t, `[{"id":"docs"}]`, fromServer[projectdb.SettingSavedFilters])

	// A second push from the checkout, which now holds the server's writes,
	// is accepted: the server's own operations come back unchanged.
	require.NoError(t, co.w.Settings().Put(ctx, projectdb.SettingSavedFilters, `[]`))
	_, err = sync.Push(ctx)
	require.NoError(t, err)
}

// A push may not write pinned collections: the namespace changes only through
// the pinned routes, which record the signed-in member as the author, so a
// forged creator cannot reach the log.
func TestPinned_APushedPinnedWriteIsRefused(t *testing.T) {
	s, token := newTestServer(t)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	p := pinnedProject(t, s)

	co := openPinnedCheckout(t, "prj_pinnedforgedforgedforgedforg")
	header, err := pinned.PutHeader(pinned.Header{ID: "forged", Name: "Mine now", CreatedBy: "someone-else"})
	require.NoError(t, err)
	require.NoError(t, co.w.Settings().Write(ctx, header.Put, nil))
	sync := co.ws.NewSync(contextRemote(t, hs.URL, "test", p.ID, token), co.key, co.w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
	_, err = sync.Push(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pinned")

	names, err := s.ContentStore.(platstore.ContextObjectStore).ListContextObjects(ctx, p.ID, workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.Empty(t, names, "nothing of the push landed")
}

// Every collection is the team's: any member who can write to the project
// pins and unpins; only its creator, as the log attributes it, or a project
// manager renames and deletes it; a viewer reads and pins nothing.
func TestPinned_Ownership(t *testing.T) {
	s, owner := newTestServer(t)
	ctx := t.Context()
	p := pinnedProject(t, s)
	_, err := s.ContentStore.(platstore.ContextObjectStore).BindContextKey(ctx, p.ID, "prj_pinnedownershipownershipowne")
	require.NoError(t, err)
	bo := memberToken(t, s, "bo", platauth.RoleMember)
	cy := memberToken(t, s, "cy", platauth.RoleMember)
	viewer := memberToken(t, s, "vi", platauth.RoleViewer)
	base := "/api/v1/test/" + p.ID + "/context/pinned"

	rec := memoryReq(t, s, http.MethodPost, base, bo, `{"name":"Bo's list","items":[{"ref":"concept:c-berth"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var col pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &col))
	assert.Equal(t, "bo", col.CreatedBy)

	for _, token := range []string{owner, cy, viewer} {
		assert.Len(t, listPinned(t, s, p.ID, token), 1, "every collection is the team's")
	}

	// Any member pins and unpins.
	rec = memoryReq(t, s, http.MethodPost, base+"/"+col.ID+"/items", cy, `{"items":[{"ref":"block:k1_x"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var after pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &after))
	require.Len(t, after.Items, 2)
	assert.Equal(t, "cy", after.Items[1].AddedBy)
	rec = memoryReq(t, s, http.MethodPost, base+"/"+col.ID+"/items/remove", cy, `{"refs":["concept:c-berth"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "bo", listPinned(t, s, p.ID, owner)[0].CreatedBy, "the creator stays the author of the first write")

	// A viewer pins nothing; a reference that names no node is refused.
	rec = memoryReq(t, s, http.MethodPost, base+"/"+col.ID+"/items", viewer, `{"items":[{"ref":"block:k1_y"}]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = memoryReq(t, s, http.MethodPost, base, cy, `{"items":[{"ref":"nonsense"}],"name":"x"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// A member who did not create it neither renames nor deletes it.
	rec = memoryReq(t, s, http.MethodPatch, base+"/"+col.ID, cy, `{"name":"Cy's now"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = memoryReq(t, s, http.MethodDelete, base+"/"+col.ID, cy, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Its creator renames it; a project manager deletes it.
	rec = memoryReq(t, s, http.MethodPatch, base+"/"+col.ID, bo, `{"name":"Release blockers"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &after))
	assert.Equal(t, "Release blockers", after.Name)
	assert.Equal(t, "bo", after.CreatedBy)
	rec = memoryReq(t, s, http.MethodDelete, base+"/"+col.ID, owner, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, listPinned(t, s, p.ID, bo))

	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	settings, err := projector.SettingsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	assert.Empty(t, settings, "a deleted collection leaves no setting behind")
}

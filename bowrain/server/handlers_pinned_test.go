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
	"github.com/neokapi/neokapi/core/contextnav"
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

// One history both ways: a collection kapi pins travels in a push and the web
// lists it; an item the web pins is a settings.write in the project's log,
// which a pull applies to the checkout's store; both fold to one set of
// collections.
func TestPinned_KapiAndTheWebShareOneHistory(t *testing.T) {
	s, token := newTestServer(t)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "pins", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, s.ContentStore.CreateProject(ctx, p))

	// Before any push the project holds no log to write to.
	rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned", token, `{"name":"x"}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	// kapi: a shared collection with one pin, through the checkout's projector.
	co := openPinnedCheckout(t, "prj_pinnedpinnedpinnedpinnedpin")
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	header, err := pinned.PutHeader(pinned.Header{ID: "release", Name: "Release blockers", CreatedBy: "test-user", CreatedAt: at, UpdatedAt: at, Shared: true})
	require.NoError(t, err)
	add, err := pinned.AddItems("release", []pinned.Item{{Ref: contextnav.Ref{Kind: contextnav.KindConcept, ID: "c-berth"}, AddedBy: "test-user", AddedAt: at}})
	require.NoError(t, err)
	ch := pinned.Merge(header, add)
	require.NoError(t, co.w.Settings().Write(ctx, ch.Put, ch.Remove))

	sync := co.ws.NewSync(contextRemote(t, hs.URL, "test", p.ID, token), co.key, co.w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
	_, err = sync.Push(ctx)
	require.NoError(t, err)

	got := listPinned(t, s, p.ID, token)
	require.Len(t, got, 1)
	assert.Equal(t, "Release blockers", got[0].Name)
	require.Len(t, got[0].Items, 1)

	// The web: pin a block to the same collection.
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned/release/items", token,
		`{"items":[{"ref":"block:k1_greeting","note":"check the tone"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// kapi pulls the web's pin.
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	local, err := co.db.Settings(ctx, pinned.Prefix)
	require.NoError(t, err)
	server := listPinned(t, s, p.ID, token)
	assert.Equal(t, server, pinned.FromSettings(local), "the checkout and the server hold one set of collections")
	require.Len(t, server[0].Items, 2)
	assert.Equal(t, "check the tone", server[0].Items[1].Note)

	// The server's log folds to the checkout's settings, operation for operation.
	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	fromServer, err := projector.SettingsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	fromKapi, err := projector.SettingsAsOf(ctx, co.ws, co.key, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, fromKapi, fromServer)
}

// A collection that is not shared is its creator's until they share it; only
// the creator or a project manager shares or deletes one; unpinning and
// deleting leave nothing behind.
func TestPinned_VisibilityAndOwnership(t *testing.T) {
	s, owner := newTestServer(t)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "pins", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, s.ContentStore.CreateProject(ctx, p))
	_, err := s.ContentStore.(platstore.ContextObjectStore).BindContextKey(ctx, p.ID, "prj_pinnedvisibilityvisibilityvi")
	require.NoError(t, err)
	member := memberToken(t, s, "bo", platauth.RoleMember)

	rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned", member,
		`{"name":"Bo's scratch","items":[{"ref":"concept:c-berth"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.False(t, created.Shared)
	assert.Equal(t, "bo", created.CreatedBy)

	assert.Len(t, listPinned(t, s, p.ID, member), 1)
	assert.Empty(t, listPinned(t, s, p.ID, owner), "a collection that is not shared is its creator's")
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID+"/items", owner,
		`{"items":[{"ref":"block:k1_x"}]}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID+"/share", member, `{"shared":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, listPinned(t, s, p.ID, owner), 1, "shared with the team")

	// A third member pins to the shared collection but may not delete it.
	cy := memberToken(t, s, "cy", platauth.RoleMember)
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID+"/items", cy,
		`{"items":[{"ref":"block:k1_x"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = memoryReq(t, s, http.MethodDelete, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID, cy, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned", cy, `{"items":[{"ref":"nonsense"}],"name":"x"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "a reference that names no node is refused")

	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID+"/items/remove", cy, `{"refs":["concept:c-berth"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var after pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &after))
	require.Len(t, after.Items, 1)
	assert.Equal(t, "k1_x", after.Items[0].Ref.ID)
	assert.Equal(t, "cy", after.UpdatedBy)

	// The workspace owner manages the project and may delete it.
	rec = memoryReq(t, s, http.MethodDelete, "/api/v1/test/"+p.ID+"/context/pinned/"+created.ID, owner, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Empty(t, listPinned(t, s, p.ID, member))
	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	settings, err := projector.SettingsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	assert.Empty(t, settings, "a deleted collection leaves no setting behind")
}

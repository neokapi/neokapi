package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/core/workspace/workspacetest"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/contextremote"
)

// contextRemote opens the client remote kapi syncs through on the project
// at <server>/<ws>/<pid>, signed in with token.
func contextRemote(t *testing.T, server, ws, pid, token string) workspace.Remote {
	t.Helper()
	r, err := contextremote.New(contextremote.Options{URL: server + "/" + ws + "/" + pid, Token: token})
	require.NoError(t, err)
	return r
}

// rawRequest sends one request to the routes outside the client, for the
// answers the client maps away. It returns the status and the body.
func rawRequest(t *testing.T, method, target, token string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, bytes.NewReader(body))
	require.NoError(t, err)
	if body != nil {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	if token != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, data
}

// contextObjectSQLiteServer serves the context object routes over a SQLite
// content store on a local listener, behind the server's body limit and a
// stand-in for the auth middleware that signs every request in as member with
// perms.
func contextObjectSQLiteServer(t *testing.T, cs *sqlitestore.SQLiteStore, member string, perms platauth.Permission) string {
	t.Helper()
	srv := &Server{ContentStore: cs, wsStores: newWorkspaceStores(), Accounts: matrixAccounts}
	e := echo.New()
	e.Use(middleware.BodyLimit(requestBodyLimit))
	g := e.Group("/api/v1/:ws", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("user_id", member)
			setCallerPermissions(c, perms)
			return next(c)
		}
	})
	srv.registerContextObjectRoutes(g)
	hs := httptest.NewServer(e)
	t.Cleanup(hs.Close)
	return hs.URL
}

func newContextObjectSQLiteStore(t *testing.T) *sqlitestore.SQLiteStore {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func seedContextObjectProject(t *testing.T, cs platstore.ContentStore) string {
	t.Helper()
	p := &platstore.Project{
		Name: "ctx", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(t.Context(), p))
	return p.ID
}

// The routes over the SQLite store, read and written through the client
// remote kapi syncs with, pass every behaviour a remote owes the sync engine.
// Each case gets a fresh project, and each opener another client.
func TestContextObjectRoutes_RemoteConformance_SQLite(t *testing.T) {
	workspacetest.RunRemoteConformance(t, func(t *testing.T) func(t *testing.T) workspace.Remote {
		cs := newContextObjectSQLiteStore(t)
		server := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
		pid := seedContextObjectProject(t, cs)
		return func(t *testing.T) workspace.Remote { return contextRemote(t, server, "ws", pid, "unused") }
	})
}

// A push stamps each new object with the signed-in member; a reader without
// the write permission reads and cannot push.
func TestContextObjectRoutes_PushedByAndPermissions_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	pid := seedContextObjectProject(t, cs)
	writerURL := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	name := workspace.SegmentName("w1", "000000000000000000000001")
	writer := contextRemote(t, writerURL, "ws", pid, "unused")
	require.NoError(t, writer.Put(ctx, workspace.Object{Name: name, Data: workspacetest.Segment("prj", "000000000000000000000001", "one")}))
	obj, err := cs.GetContextObject(ctx, pid, name)
	require.NoError(t, err)
	assert.Equal(t, platstore.Member("member-a"), obj.PushedBy)

	readerURL := contextObjectSQLiteServer(t, cs, "viewer", platauth.PermViewContent)
	reader := contextRemote(t, readerURL, "ws", pid, "unused")
	got, err := reader.Get(ctx, name)
	require.NoError(t, err)
	assert.Equal(t, workspacetest.Segment("prj", "000000000000000000000001", "one"), got)
	err = reader.Put(ctx, workspace.Object{Name: workspace.SegmentName("w2", "000000000000000000000002"), Data: workspacetest.Segment("prj", "000000000000000000000002", "x")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 403")
	require.NotErrorIs(t, err, workspace.ErrRemoteUnreachable, "a refused permission is not an unreachable backend")

	base := writerURL + "/api/v1/ws/" + pid + "/context/objects"
	status, _ := rawRequest(t, http.MethodGet, base+"?dir=log", "", nil)
	assert.Equal(t, http.StatusBadRequest, status, "a directory is named with its slash")
}

// A writer id is held by the account that pushed its first segment: another
// member's push under it is refused with 403 and writes nothing, while the
// holder pushes on under it and the other member under a writer id of their
// own.
func TestContextObjectRoutes_AWriterIDIsHeldByOneAccount_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	pid := seedContextObjectProject(t, cs)
	perms := platauth.PermViewContent | contextObjectWritePermission
	aURL := contextObjectSQLiteServer(t, cs, "member-a", perms)
	bURL := contextObjectSQLiteServer(t, cs, "member-b", perms)
	a := contextRemote(t, aURL, "ws", pid, "unused")
	b := contextRemote(t, bURL, "ws", pid, "unused")
	seg := func(writer, id, text string) workspace.Object {
		return workspace.Object{Name: workspace.SegmentName(writer, id), Data: workspacetest.Segment("prj", id, text)}
	}

	require.NoError(t, a.Put(ctx, seg("w1", "000000000000000000000001", "one")))

	forged := seg("w1", "000000000000000000000002", "two")
	body, err := json.Marshal(contextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: forged.Name, Data: forged.Data}}})
	require.NoError(t, err)
	status, raw := rawRequest(t, http.MethodPost, bURL+"/api/v1/ws/"+pid+"/context/objects", "", body)
	require.Equal(t, http.StatusForbidden, status, string(raw))
	var refused ErrorResponse
	require.NoError(t, json.Unmarshal(raw, &refused))
	assert.Equal(t, apiclient.ContextWriterAccountCode, refused.Code)
	assert.Contains(t, refused.Error, "w1", "the refusal names the writer id")
	assert.Contains(t, refused.Error, "set KAPI_DATA_DIR to a new, empty directory", "the refusal says how to recover")
	_, err = cs.GetContextObject(ctx, pid, forged.Name)
	require.ErrorIs(t, err, platstore.ErrNoContextObject, "a refused push writes nothing")

	require.NoError(t, b.Put(ctx, seg("w2", "000000000000000000000003", "three")), "another account pushes under a writer id of its own")
	require.NoError(t, a.Put(ctx, seg("w1", "000000000000000000000004", "four")), "the holder pushes on under its writer id")
}

// A checkout writes each project under a writer id of its own, so a member
// who reads one project's log and pushes under the writer id found there to
// another project holds nothing the checkout pushes to that project under.
func TestContextObjectRoutes_AWriterIDCopiedFromOneProjectBlocksNoOther_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	pidA := seedContextObjectProject(t, cs)
	b := &platstore.Project{
		Name: "ctx-b", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, b))
	pidB := b.ID
	perms := platauth.PermViewContent | contextObjectWritePermission
	aURL := contextObjectSQLiteServer(t, cs, "member-a", perms)
	bURL := contextObjectSQLiteServer(t, cs, "member-b", perms)

	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	const keyA, keyB = workspace.ProjectKey("prj_a"), workspace.ProjectKey("prj_b")
	push := func(key workspace.ProjectKey, pid string) {
		t.Helper()
		_, err := ws.Record(ctx, workspace.Op{Project: key, Kind: "context.observe", Payload: []byte(`{"subject":{"kind":"note","text":"seen"}}`)})
		require.NoError(t, err)
		_, err = ws.NewSync(contextRemote(t, aURL, "ws", pid, "unused"), key, nopApplier{}, workspace.SyncOptions{}).Push(ctx)
		require.NoError(t, err)
	}
	push(keyA, pidA)

	// Member B reads project A's log and takes the writer id from it.
	names, err := contextRemote(t, bURL, "ws", pidA, "unused").List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	require.Len(t, names, 1)
	copied := workspace.SegmentWriter(names[0])
	require.NotEmpty(t, copied)
	id := "000000000000000000000001"
	require.NoError(t, contextRemote(t, bURL, "ws", pidB, "unused").Put(ctx,
		workspace.Object{Name: workspace.SegmentName(copied, id), Data: workspacetest.Segment(keyB, id, "first")}),
		"member B holds the copied writer id in project B")

	push(keyB, pidB)
	names, err = contextRemote(t, aURL, "ws", pidB, "unused").List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	writers := map[string]bool{}
	for _, name := range names {
		writers[workspace.SegmentWriter(name)] = true
	}
	assert.Len(t, writers, 2, "the checkout pushed project B under a writer id of its own")
	writerB, err := ws.WriterID(ctx, keyB, contextRemote(t, aURL, "ws", pidB, "unused").Describe())
	require.NoError(t, err)
	assert.NotEqual(t, copied, writerB)
	assert.True(t, writers[writerB])
}

// The conflict answer carries the code the client maps to ErrObjectExists.
func TestContextObjectRoutes_ConflictBody_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	server := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	pid := seedContextObjectProject(t, cs)
	r := contextRemote(t, server, "ws", pid, "unused")
	name := workspace.SegmentName("w1", "000000000000000000000001")
	require.NoError(t, r.Put(ctx, workspace.Object{Name: name, Data: workspacetest.Segment("prj", "000000000000000000000001", "one")}))
	err := r.Put(ctx, workspace.Object{Name: name, Data: workspacetest.Segment("prj", "000000000000000000000001", "two")})
	require.ErrorIs(t, err, workspace.ErrObjectExists)

	body, err := json.Marshal(contextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: name, Data: workspacetest.Segment("prj", "000000000000000000000001", "two")}}})
	require.NoError(t, err)
	status, raw := rawRequest(t, http.MethodPost, server+"/api/v1/ws/"+pid+"/context/objects", "", body)
	require.Equal(t, http.StatusConflict, status)
	var e2 ErrorResponse
	require.NoError(t, json.Unmarshal(raw, &e2))
	assert.Equal(t, "object_exists", e2.Code)
	assert.Equal(t, name, e2.Details, "the body names the refused object alone")
}

// A blob whose name is not the address of its bytes is refused with 400, so
// it can never take the name its real bytes would need.
func TestContextObjectRoutes_BlobNameMustMatchBytes_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	server := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	pid := seedContextObjectProject(t, cs)
	r := contextRemote(t, server, "ws", pid, "unused")
	name := workspace.BlobObjectName(workspace.BlobAddress([]byte("right")))
	body, err := json.Marshal(contextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: name, Data: []byte("wrong")}}})
	require.NoError(t, err)
	status, raw := rawRequest(t, http.MethodPost, server+"/api/v1/ws/"+pid+"/context/objects", "", body)
	require.Equal(t, http.StatusBadRequest, status)
	var e2 ErrorResponse
	require.NoError(t, json.Unmarshal(raw, &e2))
	assert.Equal(t, "invalid_name", e2.Code)
	assert.Equal(t, name, e2.Details)
	require.NoError(t, r.Put(ctx, workspace.Object{Name: name, Data: []byte("right")}),
		"the blob's real bytes still land under its name")
}

// A push to a project id the store does not hold answers 404, which the
// client reports with the project to check.
func TestContextObjectRoutes_UnknownProject_SQLite(t *testing.T) {
	cs := newContextObjectSQLiteStore(t)
	server := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	r := contextRemote(t, server, "ws", "no-such-project", "unused")
	err := r.Put(t.Context(), workspace.Object{Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: workspacetest.Segment("prj", "000000000000000000000001", "x")})
	require.Error(t, err)
	require.NotErrorIs(t, err, workspace.ErrRemoteUnreachable)
	assert.Contains(t, err.Error(), "holds no project ws/no-such-project")
}

// The routes on the full server, behind its real auth middleware and over
// PostgreSQL, pass the conformance suite through the client remote, and a
// workspace viewer reads and cannot push.
func TestContextObjectRoutes_RemoteConformance_Postgres(t *testing.T) {
	srv, token := newTestServer(t)
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	// Projects are stored directly: the free plan's project limit would stop
	// the API's create after three.
	createProject := func(t *testing.T) string {
		p := &platstore.Project{
			Name: "ctx", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
			WorkspaceID: "test-ws", Properties: map[string]string{},
		}
		require.NoError(t, srv.ContentStore.CreateProject(t.Context(), p))
		return p.ID
	}

	workspacetest.RunRemoteConformance(t, func(t *testing.T) func(t *testing.T) workspace.Remote {
		pid := createProject(t)
		return func(t *testing.T) workspace.Remote { return contextRemote(t, hs.URL, "test", pid, token) }
	})

	t.Run("pushed by and permissions", func(t *testing.T) {
		ctx := t.Context()
		pid := createProject(t)
		name := workspace.SegmentName("w1", "000000000000000000000001")
		owner := contextRemote(t, hs.URL, "test", pid, token)
		require.NoError(t, owner.Put(ctx, workspace.Object{Name: name, Data: workspacetest.Segment("prj", "000000000000000000000001", "one")}))
		cos, ok := platstore.ContextObjects(srv.ContentStore)
		require.True(t, ok)
		obj, err := cos.GetContextObject(ctx, pid, name)
		require.NoError(t, err)
		assert.Equal(t, platstore.Member("test-user"), obj.PushedBy)

		viewer := &platauth.User{ID: "viewer-user", Email: "viewer@example.com", Name: "Viewer"}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, viewer))
		require.NoError(t, srv.AuthStore.AddMember(ctx, "test-ws", viewer.ID, platauth.RoleViewer))
		vt, err := platauth.GenerateToken(viewer, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		reader := contextRemote(t, hs.URL, "test", pid, vt)
		got, err := reader.Get(ctx, name)
		require.NoError(t, err)
		assert.Equal(t, workspacetest.Segment("prj", "000000000000000000000001", "one"), got)
		err = reader.Put(ctx, workspace.Object{Name: workspace.SegmentName("w2", "000000000000000000000002"), Data: workspacetest.Segment("prj", "000000000000000000000002", "x")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 403")
	})

	t.Run("a listing from a position", func(t *testing.T) {
		ctx := t.Context()
		pid := createProject(t)
		base := hs.URL + "/api/v1/test/" + pid + "/context/objects?dir=log/"
		list := func(query string) (map[string]any, apiclient.ContextObjectList) {
			t.Helper()
			status, body := rawRequest(t, http.MethodGet, base+query, token, nil)
			require.Equal(t, http.StatusOK, status, string(body))
			var fields map[string]any
			var out apiclient.ContextObjectList
			require.NoError(t, json.Unmarshal(body, &fields))
			require.NoError(t, json.Unmarshal(body, &out))
			return fields, out
		}
		owner := contextRemote(t, hs.URL, "test", pid, token)
		first := workspace.SegmentName("w2", "000000000000000000000001")
		require.NoError(t, owner.Put(ctx, workspace.Object{Name: first, Data: workspacetest.Segment("prj", "000000000000000000000001", "one")}))

		fields, plain := list("")
		assert.Len(t, fields, 1, "a client that sends no since is answered with the names alone")
		assert.Contains(t, plain.Names, first)
		_, whole := list("&since=")
		assert.Equal(t, plain.Names, whole.Names)
		assert.False(t, whole.Changes)
		require.NotEmpty(t, whole.Position)

		second := workspace.SegmentName("w1", "000000000000000000000002")
		require.NoError(t, owner.Put(ctx, workspace.Object{Name: second, Data: workspacetest.Segment("prj", "000000000000000000000002", "two")}))
		_, since := list("&since=" + whole.Position)
		assert.True(t, since.Changes)
		assert.Contains(t, since.Names, second)
		_, unknown := list("&since=not-a-position")
		assert.False(t, unknown.Changes, "a position the server cannot read lists every name")
		assert.Subset(t, unknown.Names, []string{first, second})

		outsider := &platauth.User{ID: "listing-outsider", Email: "outsider@example.com", Name: "Outsider"}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, outsider))
		ot, err := platauth.GenerateToken(outsider, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		status, _ := rawRequest(t, http.MethodGet, base+"&since="+whole.Position, ot, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = rawRequest(t, http.MethodGet, base+"&since="+whole.Position, "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)
	})

	t.Run("a project in another workspace is not found", func(t *testing.T) {
		ctx := t.Context()
		ws := &platauth.Workspace{ID: "other-ws", Name: "Other", Slug: "other", Type: platauth.WorkspaceTypePersonal}
		require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
		p := &platstore.Project{
			Name: "theirs", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
			WorkspaceID: ws.ID, Properties: map[string]string{},
		}
		require.NoError(t, srv.ContentStore.CreateProject(ctx, p))
		status, _ := rawRequest(t, http.MethodGet, hs.URL+"/api/v1/test/"+p.ID+"/context/objects?dir=log/", token, nil)
		assert.Equal(t, http.StatusNotFound, status)
		r := contextRemote(t, hs.URL, "test", p.ID, token)
		err := r.Put(ctx, workspace.Object{Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: workspacetest.Segment("prj", "000000000000000000000001", "x")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 404")
		cos, ok := platstore.ContextObjects(srv.ContentStore)
		require.True(t, ok)
		names, err := cos.ListContextObjects(ctx, p.ID, workspace.RemoteLogDir)
		require.NoError(t, err)
		assert.Empty(t, names, "nothing reached the other workspace's project")
	})
}

// A push whose objects exceed what one request body carries is split across
// requests, and every object lands.
func TestContextObjectRoutes_LargePushLands_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	server := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	pid := seedContextObjectProject(t, cs)
	r := contextRemote(t, server, "ws", pid, "unused")
	var objs []workspace.Object
	for i := range 4 {
		blob := bytes.Repeat([]byte{byte('a' + i)}, 12<<20)
		objs = append(objs, workspace.Object{Name: workspace.BlobObjectName(workspace.BlobAddress(blob)), Data: blob})
	}
	require.NoError(t, r.Put(ctx, objs...))
	names, err := r.List(ctx, workspace.RemoteBlobDir)
	require.NoError(t, err)
	assert.Len(t, names, 4)
	got, err := r.Get(ctx, objs[3].Name)
	require.NoError(t, err)
	assert.Equal(t, objs[3].Data, got)
}

// readFrames sends a read to the route and returns its status and the
// objects of its answer by name; an answer that is not a complete stream
// fails the test.
func readFrames(t *testing.T, base string, names []string) (int, map[string][]byte, []string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/read?names="+url.QueryEscape(strings.Join(names, ",")), nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, nil
	}
	assert.Equal(t, apiclient.ContextObjectStreamType, resp.Header.Get(echo.HeaderContentType))
	got := map[string][]byte{}
	var order []string
	require.NoError(t, apiclient.ReadContextObjectFrames(resp.Body, workspace.MaxBlobSize, func(name string, data []byte) error {
		got[name] = data
		order = append(order, name)
		return nil
	}))
	return resp.StatusCode, got, order
}

// The read route answers the objects it is asked for in name order, passes
// over a name the project does not hold, and refuses a name outside the
// layout or a read of too many names before it answers anything.
func TestContextObjectRoutes_ReadSeveral_SQLite(t *testing.T) {
	ctx := t.Context()
	cs := newContextObjectSQLiteStore(t)
	pid := seedContextObjectProject(t, cs)
	srvURL := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	r := contextRemote(t, srvURL, "ws", pid, "unused")
	blob := []byte("payload")
	blobName := workspace.BlobObjectName(workspace.BlobAddress(blob))
	seg1 := workspace.SegmentName("w1", "000000000000000000000001")
	seg2 := workspace.SegmentName("w2", "000000000000000000000002")
	require.NoError(t, r.Put(ctx,
		workspace.Object{Name: blobName, Data: blob},
		workspace.Object{Name: seg2, Data: workspacetest.Segment("prj", "000000000000000000000002", "two")},
		workspace.Object{Name: seg1, Data: workspacetest.Segment("prj", "000000000000000000000001", "one")},
	))
	base := srvURL + "/api/v1/ws/" + pid + "/context/objects"

	missing := workspace.SegmentName("w3", "000000000000000000000003")
	status, got, order := readFrames(t, base, []string{seg2, missing, blobName, seg1, seg1})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []string{blobName, seg1, seg2}, order, "in name order, each once, the missing one passed over")
	assert.Equal(t, blob, got[blobName])
	assert.Equal(t, workspacetest.Segment("prj", "000000000000000000000001", "one"), got[seg1])

	status, _, _ = readFrames(t, base, []string{seg1, "../escape"})
	assert.Equal(t, http.StatusBadRequest, status, "a name outside the layout")
	many := make([]string, apiclient.ContextObjectReadMax+1)
	for i := range many {
		many[i] = seg1
	}
	status, _, _ = readFrames(t, base, many)
	assert.Equal(t, http.StatusBadRequest, status, "too many names")
	status, _, order = readFrames(t, base, nil)
	assert.Equal(t, http.StatusOK, status)
	assert.Empty(t, order, "a read of nothing is an empty stream")

	viewerURL := contextObjectSQLiteServer(t, cs, "viewer", 0)
	status, _, _ = readFrames(t, viewerURL+"/api/v1/ws/"+pid+"/context/objects", []string{seg1})
	assert.Equal(t, http.StatusForbidden, status, "reading takes the view permission")
}

// countingHandler counts the requests it passes on, by method and path.
type countingHandler struct {
	h  http.Handler
	mu sync.Mutex
	n  map[string]int
}

func (c *countingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	key := r.Method + " " + r.URL.Path
	if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/context/objects/") && !strings.HasSuffix(r.URL.Path, "/read") {
		key = "GET object"
	}
	c.n[key]++
	c.mu.Unlock()
	c.h.ServeHTTP(w, r)
}

func (c *countingHandler) count(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[key]
}

// contextObjectCountingServer is contextObjectSQLiteServer counting its
// requests; without the read route when old is set, as a server older than
// it answers.
func contextObjectCountingServer(t *testing.T, cs *sqlitestore.SQLiteStore, old bool) (string, *countingHandler) {
	t.Helper()
	srv := &Server{ContentStore: cs, wsStores: newWorkspaceStores(), Accounts: matrixAccounts}
	e := echo.New()
	e.Use(middleware.BodyLimit(requestBodyLimit))
	g := e.Group("/api/v1/:ws", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("user_id", "member-a")
			setCallerPermissions(c, platauth.PermViewContent|contextObjectWritePermission)
			return next(c)
		}
	})
	if old {
		g.GET("/:id/context/objects", srv.HandleListContextObjects)
		g.GET("/:id/context/objects/*", srv.HandleGetContextObject)
		g.POST("/:id/context/objects", srv.HandlePutContextObjects)
	} else {
		srv.registerContextObjectRoutes(g)
	}
	ch := &countingHandler{h: e, n: map[string]int{}}
	hs := httptest.NewServer(ch)
	t.Cleanup(hs.Close)
	return hs.URL, ch
}

// A pull reads the segments it lacks in one request, and from a server older
// than the read route, one request each.
func TestContextObjectRoutes_PullReadsSegmentsTogether_SQLite(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(map[bool]string{false: "current", true: "older server"}[old], func(t *testing.T) {
			ctx := t.Context()
			cs := newContextObjectSQLiteStore(t)
			pid := seedContextObjectProject(t, cs)
			srvURL, counted := contextObjectCountingServer(t, cs, old)
			r := contextRemote(t, srvURL, "ws", pid, "unused")
			var names []string
			for n := 1; n <= 6; n++ {
				id := fmt.Sprintf("%024d", n)
				name := workspace.SegmentName(fmt.Sprintf("w%d", n), id)
				require.NoError(t, r.Put(ctx, workspace.Object{Name: name, Data: workspacetest.Segment("prj", id, "x")}))
				names = append(names, name)
			}
			var got []string
			require.NoError(t, workspace.GetEach(ctx, contextRemote(t, srvURL, "ws", pid, "unused"), names, func(name string, _ []byte) error {
				got = append(got, name)
				return nil
			}))
			assert.Equal(t, names, got)
			read := "GET /api/v1/ws/" + pid + "/context/objects/read"
			if old {
				assert.Equal(t, 6, counted.count("GET object"), "one request per object from an older server")
				return
			}
			assert.Equal(t, 1, counted.count(read), "one read")
			assert.Zero(t, counted.count("GET object"), "no object read alone")
		})
	}
}

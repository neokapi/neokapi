package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errNoAnswer is a store that does not answer. No answer to a client holds it.
var errNoAnswer = errors.New("the database does not answer")

// policyUnread is an auth store whose separation-of-duties policy cannot be
// read while unread is set.
type policyUnread struct {
	auth.AuthStore
	unread bool
}

func (s *policyUnread) GetSoDMode(ctx context.Context, wsID string) (platauth.SoDMode, error) {
	if s.unread {
		return "", errNoAnswer
	}
	return s.AuthStore.GetSoDMode(ctx, wsID)
}

// An approval waits until the separation-of-duties policy can be read: one
// block's, a selection's, a pass over the stream and a publication answer 503
// and approve nothing.
func TestAnApprovalWaitsForThePolicyToBeRead(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	require.NoError(t, s.AuthStore.SetSoDMode(t.Context(), wsID, platauth.SoDBlock))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	bid := ids["Hello"]
	store := &policyUnread{AuthStore: s.AuthStore, unread: true}
	s.AuthStore = store

	person := changeCaller{user: owner, perms: platauth.PermAll, ws: wsID}
	routes := map[string]func() *httptest.ResponseRecorder{
		"a block": func() *httptest.ResponseRecorder {
			return callReviewBlockGoverned(t, s, wsID, projID, bid, approveBody("fr"), platauth.PermAll, owner)
		},
		"a selection": func() *httptest.ResponseRecorder {
			return failedReadCall(t, s, s.HandleBulkReviewBlocks, person, projID, http.MethodPost,
				`{"block_ids":["`+bid+`"],"target_locale":"fr","approve":true}`)
		},
		"a pass": func() *httptest.ResponseRecorder {
			return failedReadCall(t, s, s.HandleApprovePassing, person, projID, http.MethodPost, `{"locales":["fr"]}`)
		},
		"a publication": func() *httptest.ResponseRecorder {
			return failedReadCall(t, s, s.HandleSetBlockAccess, person, projID, http.MethodPut,
				`{"access":"published","locale":"fr"}`, [2]string{"bid", bid})
		},
	}
	for name, call := range routes {
		rec := call()
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s: %s", name, rec.Body)
		assert.NotContains(t, rec.Body.String(), errNoAnswer.Error(), name)
		assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, projID, bid, "fr"), name)
	}

	store.unread = false
	rec := routes["a block"]()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body)
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, bid, "fr"))
}

// failedReadCall calls a project handler on main and renders the error it
// returns, as the server does.
func failedReadCall(t *testing.T, s *Server, h echo.HandlerFunc, who changeCaller, projectID, method, body string, params ...[2]string) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	e.HTTPErrorHandler = s.httpErrorHandler
	req := httptest.NewRequestWithContext(t.Context(), method, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	names, values := []string{"ws", "id", "ref"}, []string{"test", projectID, "main"}
	for _, p := range params {
		names, values = append(names, p[0]), append(values, p[1])
	}
	c.SetPathValues(pathValuesOf(names, values))
	c.Set("workspace_id", who.ws)
	c.Set("user_id", who.user)
	setCallerPermissions(c, who.perms)
	if err := h(c); err != nil {
		s.httpErrorHandler(c, err)
	}
	return rec
}

// projectUnread is a content store whose projects cannot be read while unread
// is set.
type projectUnread struct {
	*bstore.PostgresStore
	unread bool
}

func (s *projectUnread) GetProject(ctx context.Context, id string) (*platstore.Project, error) {
	if s.unread {
		return nil, errNoAnswer
	}
	return s.PostgresStore.GetProject(ctx, id)
}

// A request for a project that cannot be read answers 503 with one body, for
// its member and for a member of another workspace, whether or not the project
// exists. So the answer tells nobody which it is.
func TestProjectAccess_WaitsForTheProjectToBeRead(t *testing.T) {
	s, member := newTestServer(t)
	outsider := addWorkspaceWithOwner(t, s, "other-ws", "other", "other-user", "other@example.com")
	cs := &projectUnread{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	s.ContentStore = cs
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{ID: "p-there", Name: "There", DefaultSourceLanguage: "en", WorkspaceID: "test-ws"}))
	get := func(token, target string) (int, string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/"+target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		body := map[string]any{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body)
		delete(body, "reference") // names the request
		said, err := json.Marshal(body)
		require.NoError(t, err)
		return rec.Code, string(said)
	}

	code, _ := get(member, "test/p-there")
	assert.Equal(t, http.StatusOK, code)
	for _, target := range []string{"other/p-there", "other/p-absent"} {
		code, _ = get(outsider, target)
		assert.Equal(t, http.StatusNotFound, code, target)
	}

	cs.unread = true
	_, want := get(member, "test/p-there")
	for _, tc := range []struct{ token, target string }{
		{member, "test/p-there"}, {member, "test/p-absent"}, {outsider, "other/p-there"}, {outsider, "other/p-absent"},
	} {
		code, said := get(tc.token, tc.target)
		assert.Equal(t, http.StatusServiceUnavailable, code, tc.target)
		assert.Equal(t, want, said, tc.target)
	}
	for _, known := range []string{"p-there", "There", "test-ws", errNoAnswer.Error()} {
		assert.NotContains(t, want, known)
	}
}

// itemUnread is a content store whose items or collections cannot be read while
// the matching flag is set.
type itemUnread struct {
	*sqlitestore.SQLiteStore
	item, collection bool
}

func (s *itemUnread) GetItem(ctx context.Context, projectID, stream, name string) (*platstore.Item, error) {
	if s.item {
		return nil, errNoAnswer
	}
	return s.SQLiteStore.GetItem(ctx, projectID, stream, name)
}

func (s *itemUnread) GetCollection(ctx context.Context, projectID, id string) (*platstore.Collection, error) {
	if s.collection {
		return nil, errNoAnswer
	}
	return s.SQLiteStore.GetCollection(ctx, projectID, id)
}

func (s *itemUnread) GetDefaultCollection(ctx context.Context, projectID string) (*platstore.Collection, error) {
	if s.collection {
		return nil, errNoAnswer
	}
	return s.SQLiteStore.GetDefaultCollection(ctx, projectID)
}

// closedConnectors is a connector store whose database is closed.
func closedConnectors(t *testing.T) *bstore.ConnectorConfigStore {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "closed.db"))
	require.NoError(t, err)
	require.NoError(t, cs.Close())
	return bstore.NewConnectorConfigStore(cs.DB(), nil)
}

// A change to the source waits until it can be read who owns it: an upload, a
// deletion and an edit are refused for now and write nothing. The answers that
// say who owns the source wait as well.
func TestASourceChangeWaitsForItsOwnerToBeRead(t *testing.T) {
	srv, sqlite, connectors := newOriginTestServer(t)
	cs := &itemUnread{SQLiteStore: sqlite}
	srv.ContentStore = cs
	proj := seedOriginProject(t, sqlite, "owner-unread")
	require.NoError(t, EnsureDefaultCollection(t.Context(), cs, proj.ID))
	def, err := cs.GetDefaultCollection(t.Context(), proj.ID)
	require.NoError(t, err)
	require.NoError(t, cs.StoreItem(t.Context(), proj.ID, "main", &platstore.Item{
		Name: "app.json", Format: "json", ItemType: "file", CollectionID: def.ID, Properties: map[string]string{}}))

	e := echo.New()
	e.HTTPErrorHandler = srv.httpErrorHandler
	call := func(method, target string, h echo.HandlerFunc, files map[string]string) int {
		var req *http.Request
		if files != nil {
			body, contentType := multipartFiles(t, files)
			req = httptest.NewRequestWithContext(t.Context(), method, target, body)
			req.Header.Set("Content-Type", contentType)
		} else {
			req = httptest.NewRequestWithContext(t.Context(), method, target, nil)
		}
		rec := httptest.NewRecorder()
		c := originCtx(e, req, rec, proj.ID, [2]string{"ref", "main"}, [2]string{"cid", def.ID})
		if err := h(c); err != nil {
			srv.httpErrorHandler(c, err)
		}
		assert.NotContains(t, rec.Body.String(), "database", target)
		if rec.Code == http.StatusServiceUnavailable {
			assert.Contains(t, rec.Body.String(), "Where this source is edited could not be read just now. This is temporary, so try again.", target)
		}
		return rec.Code
	}
	upload := func() int {
		return call(http.MethodPost, "/items/main", srv.HandleUploadFiles, map[string]string{"extra.json": `{"a":"b"}`})
	}
	uploadTo := func() int {
		return call(http.MethodPost, "/collections/main/items", srv.HandleUploadToCollection, map[string]string{"extra.json": `{"a":"b"}`})
	}
	remove := func() int {
		return call(http.MethodDelete, "/items/main?item="+url.QueryEscape("app.json"), srv.HandleRemoveFile, nil)
	}
	policy := &streamPolicy{ctx: t.Context(), s: srv, proj: proj, stream: "main", wsID: originTestWS}
	unchanged := func(why string) {
		items, err := sqlite.ListItems(t.Context(), proj.ID, "main")
		require.NoError(t, err)
		require.Len(t, items, 1, why)
		assert.Equal(t, "app.json", items[0].Name, why)
		refused := policy.sourceSynced("app.json")
		require.NotNil(t, refused, why)
		assert.Equal(t, change.CodeUnreachable, refused.Code, why)
		assert.NotContains(t, refused.Message, "database", why)
	}

	srv.ConnectorConfigStore = closedConnectors(t)
	for name, code := range map[string]int{
		"an upload": upload(), "an upload to a collection": uploadTo(), "a deletion": remove(),
		"the project":     call(http.MethodGet, "/", srv.HandleGetEditorProject, nil),
		"the collections": call(http.MethodGet, "/collections/main", srv.HandleListCollections, nil),
	} {
		assert.Equal(t, http.StatusServiceUnavailable, code, name)
	}
	unchanged("the connectors")

	srv.ConnectorConfigStore = connectors
	cs.item = true
	assert.Equal(t, http.StatusServiceUnavailable, remove())
	unchanged("the item")

	cs.item, cs.collection = false, true
	assert.Equal(t, http.StatusServiceUnavailable, remove())
	assert.Equal(t, http.StatusServiceUnavailable, upload())
	unchanged("the collection")

	cs.collection = false
	assert.Nil(t, policy.sourceSynced("app.json"), "a failed read is not remembered")
	assert.Nil(t, policy.sourceSynced("no-such-file.json"))
	assert.Equal(t, http.StatusOK, uploadTo())
	assert.Equal(t, http.StatusOK, remove())
}

// A passage whose owner cannot be read is shown, says so, and offers no fix of
// the source. A translation is written here whoever owns the source.
func TestAPassageSaysThatItsOwnerCouldNotBeRead(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	connectors := s.ConnectorConfigStore
	s.ConnectorConfigStore = closedConnectors(t)
	request := passage.Request{Ref: addressOf(plansDoc, "", ""), Extent: passage.ExtentDocument}

	p := readPassage(t, s, wsID, projID, request)
	assert.NotEmpty(t, p.Units)
	assert.Equal(t, &passage.Owner{Kind: passage.OwnerUnread}, p.Document.Owner)
	assert.Empty(t, fixesIn(t, s, wsID, projID, ""))
	assert.Len(t, fixesIn(t, s, wsID, projID, "fr"), 1)

	s.ConnectorConfigStore = connectors
	assert.Nil(t, readPassage(t, s, wsID, projID, request).Document.Owner)
	assert.NotEmpty(t, fixesIn(t, s, wsID, projID, ""))
}

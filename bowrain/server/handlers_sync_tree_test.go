package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type treeItemJSON struct {
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Keys    []string `json:"keys"`
	Content []string `json:"content"`
	Record  []string `json:"record"`
}

type treeJSON struct {
	RootHash string         `json:"root_hash"`
	Items    []treeItemJSON `json:"items"`
}

func fetchTree(t *testing.T, e http.Handler, projectID, authHeader, query string) (treeJSON, *httptest.ResponseRecorder) {
	t.Helper()
	url := "/api/v1/projects/" + projectID + "/sync/main/tree" + query
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", authHeader)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	var out treeJSON
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return out, rec
}

// The tree is the fetch a push is built on: one request answers what the venue
// holds for the whole scope, which is what replaced a negotiation that
// descended one item at a time.
func TestSyncTree_AnswersForTheWholeStream(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)

	a1 := &model.Block{ID: "a1", Translatable: true}
	a1.SetSourceText("Hello")
	a2 := &model.Block{ID: "a2", Translatable: true}
	a2.SetSourceText("World")
	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Elsewhere")

	ctx := t.Context()
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "docs/a.json", []*model.Block{a1, a2}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "web/b.json", []*model.Block{b1}))

	tree, rec := fetchTree(t, e, pid, authHeader, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, tree.Items, 2)

	byPath := map[string]treeItemJSON{}
	for _, item := range tree.Items {
		byPath[item.Path] = item
	}

	docs := byPath["docs/a.json"]
	assert.Len(t, docs.Keys, 2)
	assert.Len(t, docs.Content, 2, "a content hash per block, so a rename can be recognised by what is inside the file")
	assert.Len(t, docs.Record, 2, "a transfer hash per block, so a producer can tell what is missing")
	assert.NotEmpty(t, docs.ID, "the venue names each item, because identity is the venue's to assign")

	assert.NotEmpty(t, tree.RootHash)
	assert.NotEmpty(t, rec.Header().Get("ETag"))
}

// A scope narrows the answer, so a `kapi push <subdir>` fetches what it is
// about to speak for rather than the whole project.
func TestSyncTree_ScopeNarrowsTheAnswer(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)

	inside := &model.Block{ID: "i1", Translatable: true}
	inside.SetSourceText("Inside")
	outside := &model.Block{ID: "o1", Translatable: true}
	outside.SetSourceText("Outside")

	ctx := t.Context()
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "docs/a.json", []*model.Block{inside}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "web/b.json", []*model.Block{outside}))

	tree, rec := fetchTree(t, e, pid, authHeader, "?scope=docs")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, tree.Items, 1)
	assert.Equal(t, "docs/a.json", tree.Items[0].Path)
}

// The POST form carries the scope in the body, for a scope too long for a URL.
func TestSyncTree_ScopeInAPostBody(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	pid := createProject(t, srv, token)

	inside := &model.Block{ID: "i1", Translatable: true}
	inside.SetSourceText("Inside")
	outside := &model.Block{ID: "o1", Translatable: true}
	outside.SetSourceText("Outside")

	ctx := t.Context()
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "docs/a.json", []*model.Block{inside}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "web/b.json", []*model.Block{outside}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/sync/main/tree",
		strings.NewReader(`{"scope":["docs"]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var tree treeJSON
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tree))
	require.Len(t, tree.Items, 1)
	assert.Equal(t, "docs/a.json", tree.Items[0].Path)
}

// A warm producer revalidates in one conditional request instead of reading the
// whole tree back.
func TestSyncTree_RevalidatesAgainstItsTag(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)

	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", "a.json", []*model.Block{b}))

	_, first := fetchTree(t, e, pid, authHeader, "")
	require.Equal(t, http.StatusOK, first.Code)
	etag := first.Header().Get("ETag")
	require.NotEmpty(t, etag)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/main/tree", nil)
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("If-None-Match", etag)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotModified, rec.Code)

	// And a tree that moved is served afresh, tag and all.
	b2 := &model.Block{ID: "b2", Translatable: true}
	b2.SetSourceText("World")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", "a.json", []*model.Block{b, b2}))

	req = httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/main/tree", nil)
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.NotEqual(t, etag, rec.Header().Get("ETag"))
}

// An overlay holds only what its preview changed, and its tree reads as main
// beneath it: a file only main holds is served from main, a file the overlay
// holds is served from the overlay, and a file the change removes is not
// served. A preview producer then sends only what main lacks.
func TestSyncTree_OverlayReadsMainBeneathIt(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	pid := createProject(t, srv, token)
	ctx := t.Context()

	kept := &model.Block{ID: "k1", Translatable: true}
	kept.SetSourceText("Unchanged")
	before := &model.Block{ID: "c1", Translatable: true}
	before.SetSourceText("Before")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "kept.json", []*model.Block{kept}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "changed.json", []*model.Block{before}))
	gone := &model.Block{ID: "g1", Translatable: true}
	gone.SetSourceText("Removed")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "gone.json", []*model.Block{gone}))
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok, "the test server's store makes streams")
	require.NoError(t, branches.CreateStream(ctx, &platstore.Stream{
		ProjectID: pid, Name: "pr/3", Parent: "main", Kind: platstore.StreamKindOverlay,
		Properties: map[string]string{platstore.StreamPropertyRemoved: `["gone.json"]`},
	}))
	after := &model.Block{ID: "c1", Translatable: true}
	after.SetSourceText("After")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "pr/3", "changed.json", []*model.Block{after}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/pr%2F3/tree", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var overlay treeJSON
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &overlay))

	main, rec := fetchTree(t, e, pid, "Bearer "+token, "")
	require.Equal(t, http.StatusOK, rec.Code)

	byPath := func(tree treeJSON) map[string]treeItemJSON {
		out := map[string]treeItemJSON{}
		for _, it := range tree.Items {
			out[it.Path] = it
		}
		return out
	}
	o, m := byPath(overlay), byPath(main)
	require.Len(t, m, 3)
	require.Len(t, o, 2, "the overlay's tree holds main's files, less the one it removes")
	assert.NotContains(t, o, "gone.json")
	assert.Equal(t, m["kept.json"].Content, o["kept.json"].Content, "a file the overlay does not hold reads as main's")
	assert.NotEqual(t, m["changed.json"].Content, o["changed.json"].Content, "a file the overlay holds reads as the overlay's")

	// Before its first preview an overlay has no row. A producer about to
	// preview into it asks for the overlay reading, which is main's tree; any
	// other request reads the empty stream it names.
	unbornTree := func(query string) treeJSON {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/try-x/tree"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var tree treeJSON
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tree))
		return tree
	}
	assert.Equal(t, main.RootHash, unbornTree("?overlay=1").RootHash)
	assert.Empty(t, unbornTree("").Items)
}

// A producer that names languages learns which texts have no translation in
// each, and which of them it may not translate into. The answer says which
// languages it covers, and covers none for an overlay or a request that names
// none.
func TestSyncTree_NamesTheTextsWithNoTranslation(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ctx := t.Context()
	hello := model.NewBlock("a", "Hello")
	hello.SetTargetText("nb", "Hei")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "docs/a.json", []*model.Block{hello, model.NewBlock("b", "World")}))
	require.NoError(t, srv.ContentStore.(platstore.StreamBranchStore).CreateStream(ctx, &platstore.Stream{
		ProjectID: pid, Name: "pr/4", Parent: "main", Kind: platstore.StreamKindOverlay,
	}))

	type answer struct {
		Items     []venue.TreeItem `json:"items"`
		Languages []string         `json:"languages"`
		Refused   []string         `json:"refused_languages"`
	}
	ask := func(who changeCaller, stream, body string) (answer, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/acme/"+pid+"/sync/"+stream+"/tree", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(r, rec)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: pid}, {Name: "stream", Value: stream}})
		setCallerPermissions(c, who.perms)
		if who.langs != nil {
			setCallerLanguages(c, who.langs)
		}
		require.NoError(t, srv.HandleSyncTree(c))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out answer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out, rec.Header().Get("ETag")
	}

	// The two blocks have no position, so the store lists them in either order.
	// The answer is read as a push reads it, by the key of each text.
	lacking := func(got answer) map[string][]string {
		t.Helper()
		require.Len(t, got.Items, 1)
		require.ElementsMatch(t, []string{"a", "b"}, got.Items[0].Keys)
		lacks := venue.Tree{"docs/a.json": got.Items[0]}.Lacking()
		out := map[string][]string{}
		for _, language := range []string{"nb", "fr"} {
			for _, key := range []string{"a", "b"} {
				if lacks("docs/a.json", key, language) {
					out[language] = append(out[language], key)
				}
			}
		}
		return out
	}

	got, tag := ask(fullCaller, "main", `{"languages":["nb","fr"]}`)
	assert.Equal(t, []string{"nb", "fr"}, got.Languages)
	assert.Empty(t, got.Refused)
	assert.Equal(t, map[string][]string{"nb": {"b"}, "fr": {"a", "b"}}, lacking(got))

	norwegian := changeCaller{perms: platauth.PermViewContent | platauth.PermManageFiles | platauth.PermTranslate, langs: []string{"nb"}}
	got, _ = ask(norwegian, "main", `{"languages":["nb","fr"]}`)
	assert.Equal(t, []string{"fr"}, got.Refused)
	assert.Equal(t, map[string][]string{"nb": {"b"}, "fr": {"a", "b"}}, lacking(got), "the gap is named all the same, so a push can say what it leaves out")

	filesOnly := changeCaller{perms: platauth.PermViewContent | platauth.PermManageFiles}
	got, _ = ask(filesOnly, "main", `{"languages":["nb"]}`)
	assert.Equal(t, []string{"nb"}, got.Refused)

	got, plain := ask(fullCaller, "main", `{}`)
	assert.Nil(t, got.Languages)
	assert.Nil(t, got.Items[0].Lacks)
	assert.NotEqual(t, plain, tag)

	got, _ = ask(fullCaller, "pr/4", `{"languages":["nb"]}`)
	assert.Nil(t, got.Languages)
	assert.Nil(t, got.Items[0].Lacks)
}

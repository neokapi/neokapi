package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// createTag makes a tag of kind on the main stream and returns its response.
func createTag(t *testing.T, e *echo.Echo, authHeader, pid, name, kind string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/tags",
		strings.NewReader(fmt.Sprintf(`{"name":%q,"stream":"main","kind":%q}`, name, kind)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

// pullAt pages through a pull at tag, limit blocks per page, and returns the
// Norwegian translation each block arrived with, by source text.
func pullAt(t *testing.T, e *echo.Echo, authHeader, pid, tag string, limit int) (map[string]string, int) {
	t.Helper()
	got := map[string]string{}
	cursor := int64(0)
	for page := 1; ; page++ {
		require.Less(t, page, 100, "the pull ends")
		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/v1/projects/%s/sync/main/pull?at=%s&cursor=%d&limit=%d", pid, tag, cursor, limit), nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp apiclient.RichPullResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, tag, resp.At, "the page names the tag it was read at")
		assert.Empty(t, resp.Decisions, "a pull at a tag carries no ledger")
		assert.Nil(t, resp.Ref, "a pull at a tag carries no freshness ref")
		for _, sb := range resp.Blocks {
			_, dup := got[sb.SourceText]
			require.False(t, dup, "block %q arrived twice", sb.SourceText)
			edition, ok := apiclient.SyncBlockToBlock(sb).TargetEdition("nb")
			if ok {
				got[sb.SourceText] = model.RunsText(edition.Runs)
			}
		}
		cursor = resp.Cursor
		if !resp.HasMore {
			return got, page
		}
	}
}

// A pull at a release tag gives the translations as they stood when the tag
// was made, however the stream moves on: a translation changed, a block
// deleted and the change log compacted after the tag leave it as it was. A
// plain pull gives the live ones.
func TestSyncPullAt_GivesTheTaggedTranslations(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)

	var items []pushBlockItem
	for i := 1; i <= 7; i++ {
		items = append(items, pushBlockItem{ID: fmt.Sprintf("t%02d", i), Text: fmt.Sprintf("Line %d.", i), ItemName: "en.json"})
	}
	items = append(items, pushBlockItem{ID: "untranslated", Text: "Not yet.", ItemName: "en.json"})
	pushBlocks(t, srv, e, authHeader, pid, items)
	writeBackTargets(t, srv, pid, func(sb *venue.StoredBlock) bool { return sb.Block.SourceText() != "Not yet." },
		func(b *model.Block) { b.SetTargetText("nb", "v1 "+b.SourceText()) })

	code, tag := createTag(t, e, authHeader, pid, "v1.0", "release")
	require.Equal(t, http.StatusCreated, code, tag)
	assert.Equal(t, true, tag["snapshot"], "a release tag holds a snapshot")

	// The stream moves on: every translation changes, one block goes, and
	// the change log is compacted.
	writeBackTargets(t, srv, pid, func(*venue.StoredBlock) bool { return true },
		func(b *model.Block) { b.SetTargetText("nb", "v2 "+b.SourceText()) })
	stored, err := srv.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", Limit: 100})
	require.NoError(t, err)
	for _, sb := range stored {
		if sb.Block.SourceText() == "Line 7." {
			require.NoError(t, srv.ContentStore.DeleteBlock(t.Context(), pid, "main", sb.Block.ID))
		}
	}
	_, err = srv.ContentStore.(*bstore.PostgresStore).CompactChangeLog(t.Context(), pid, "main", 0)
	require.NoError(t, err)

	got, pages := pullAt(t, e, authHeader, pid, "v1.0", 3)
	assert.Equal(t, 3, pages, "seven translated blocks come in pages of three")
	want := map[string]string{}
	for i := 1; i <= 7; i++ {
		want[fmt.Sprintf("Line %d.", i)] = fmt.Sprintf("v1 Line %d.", i)
	}
	assert.Equal(t, want, got, "the tag gives the translations it was made with, the deleted block's included")

	live := map[string]string{}
	pageThroughPull(t, e, authHeader, pid, "", 100, func(_ int, blocks []apiclient.SyncBlock) {
		for _, sb := range blocks {
			if ed, ok := apiclient.SyncBlockToBlock(sb).TargetEdition("nb"); ok {
				live[sb.SourceText] = model.RunsText(ed.Runs)
			}
		}
	})
	assert.Equal(t, "v2 Line 1.", live["Line 1."], "a plain pull gives the live translations")
	assert.NotContains(t, live, "Line 7.")
}

// A pull at a tag the stream lacks is a 404, and one at a tag that holds no
// snapshot is a 409: neither falls back to the live translations.
func TestSyncPullAt_RefusesATagWithNoSnapshot(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)
	pushBlocks(t, srv, e, authHeader, pid, []pushBlockItem{{ID: "b1", Text: "Hello", ItemName: "en.json"}})

	code, tag := createTag(t, e, authHeader, pid, "m1", "milestone")
	require.Equal(t, http.StatusCreated, code, tag)
	assert.Equal(t, false, tag["snapshot"])

	for name, want := range map[string]int{"m1": http.StatusConflict, "nope": http.StatusNotFound} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/main/pull?at="+name, nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Code, "%s: %s", name, rec.Body.String())
	}
}

// A tag name names one state, so a second tag of the same name on the stream
// is refused in words.
func TestCreateStreamTag_RefusesANameInUse(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)
	pushBlocks(t, srv, e, authHeader, pid, []pushBlockItem{{ID: "b1", Text: "Hello", ItemName: "en.json"}})

	code, tag := createTag(t, e, authHeader, pid, "v1", "release")
	require.Equal(t, http.StatusCreated, code, tag)

	code, body := createTag(t, e, authHeader, pid, "v1", "release")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "stream main already has a tag v1; choose another name", body["error"])
}

// A stream or a tag records the state it is made at. When that state cannot be
// read nothing is stored, and a second request makes it at the right state.
func TestAStreamAndATagRecordTheStateTheyAreMadeAt(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)
	pushBlocks(t, srv, e, authHeader, pid, []pushBlockItem{{ID: "b1", Text: "Hello", ItemName: "en.json"}})
	latest, err := srv.ContentStore.LatestCursor(t.Context(), pid, "main")
	require.NoError(t, err)
	require.Positive(t, latest)

	mend := hideTable(t, srv, "change_log")
	code, body := createTag(t, e, authHeader, pid, "v1", "custom")
	assert.Equal(t, http.StatusServiceUnavailable, code, body)
	assert.Equal(t, codeStreamLookupFailed, body["error"])
	code, body = postJSON(t, e, token, "/api/v1/test/"+pid+"/streams", `{"name":"feature"}`)
	assert.GreaterOrEqual(t, code, http.StatusInternalServerError, body)
	mend()
	_, err = srv.ContentStore.GetStreamTag(t.Context(), pid, "main", "v1")
	require.ErrorIs(t, err, store.ErrTagNotFound, "no tag is stored")
	_, err = srv.ContentStore.GetStream(t.Context(), pid, "feature")
	require.ErrorIs(t, err, sql.ErrNoRows, "no stream is stored")

	code, body = createTag(t, e, authHeader, pid, "v1", "custom")
	require.Equal(t, http.StatusCreated, code, body)
	tag, err := srv.ContentStore.GetStreamTag(t.Context(), pid, "main", "v1")
	require.NoError(t, err)
	assert.Equal(t, latest, tag.Cursor)
	code, body = postJSON(t, e, token, "/api/v1/test/"+pid+"/streams", `{"name":"feature"}`)
	require.Equal(t, http.StatusCreated, code, body)
	assert.EqualValues(t, latest, body["base_cursor"])
	stream, err := srv.ContentStore.GetStream(t.Context(), pid, "feature")
	require.NoError(t, err)
	assert.Equal(t, latest, stream.BaseCursor)
}

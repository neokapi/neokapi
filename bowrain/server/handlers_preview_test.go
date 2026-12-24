package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderDocumentPreview_PreviewHTMLFallback(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)
	ctx := t.Context()

	// Preview routes are workspace-scoped: /api/v1/:ws/:pid/preview/main?item=...
	// The test workspace slug is "test" (created by newTestServer).
	previewURL := func(filename string) string {
		return "/api/v1/test/" + pid + "/preview/main?item=" + filename
	}

	t.Run("returns PreviewHTML directly when set", func(t *testing.T) {
		item := &store.Item{
			Name:        "rich.html",
			Format:      "html",
			ItemType:    "file",
			PreviewHTML: "<html><body><h1>Rich Preview</h1></body></html>",
			BlockIndex:  `{"blocks":[{"id":"b1","source_html":"<p>fallback</p>"}]}`,
		}
		require.NoError(t, srv.ContentStore.StoreItem(ctx, pid, "main", item))

		req := httptest.NewRequest(http.MethodGet, previewURL("rich.html"), nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "<html><body><h1>Rich Preview</h1></body></html>", rec.Body.String())
	})

	t.Run("falls back to BlockIndex preview when no PreviewHTML", func(t *testing.T) {
		item := &store.Item{
			Name:       "fallback.json",
			Format:     "json",
			ItemType:   "file",
			BlockIndex: `{"blocks":[{"id":"b1","source_html":"<p>generated</p>"}],"skeleton":["<p>","b1","</p>"]}`,
		}
		require.NoError(t, srv.ContentStore.StoreItem(ctx, pid, "main", item))

		req := httptest.NewRequest(http.MethodGet, previewURL("fallback.json"), nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		// The generated preview should be non-empty (built from the BlockIndex).
		assert.NotEmpty(t, rec.Body.String())
	})

	t.Run("returns OK with default BlockIndex when no PreviewHTML", func(t *testing.T) {
		// StoreItem defaults BlockIndex to "{}" when not provided.
		// BuildPreviewFromBlockIndex("{}") returns minimal boilerplate.
		item := &store.Item{
			Name:     "empty.txt",
			Format:   "plaintext",
			ItemType: "file",
		}
		require.NoError(t, srv.ContentStore.StoreItem(ctx, pid, "main", item))

		req := httptest.NewRequest(http.MethodGet, previewURL("empty.txt"), nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		// Should succeed; the response contains boilerplate from BuildPreviewFromBlockIndex.
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	})

	t.Run("returns 404 for nonexistent item", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, previewURL("nonexistent.json"), nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

// The preview shows the edition it is asked for: each block marked in the
// document's own rendering holds that edition's words, a block nobody has
// translated keeps the document's, and the markup around them stays.
func TestRenderDocumentPreview_ShowsTheEditionAskedFor(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ctx := t.Context()
	proj, err := srv.ContentStore.GetProject(ctx, pid)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"nb"}
	require.NoError(t, srv.ContentStore.UpdateProject(ctx, proj))

	done := &model.Block{ID: "u-1", Key: "u-1", Translatable: true}
	done.SetSourceText("Install & run")
	done.SetTargetRuns("nb", []model.Run{
		model.TextR("Installer <b> & "),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "**"}), model.TextR("kjør"), model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "**"}),
	})
	left := &model.Block{ID: "u-2", Key: "u-2", Translatable: true}
	left.SetSourceText("Restart.")
	const page = `<h1 class="top"><kat-block id="u-1">Install &amp; run</kat-block></h1><p><kat-block id="u-2">Restart.</kat-block></p>`
	require.NoError(t, srv.ContentStore.StoreItem(ctx, pid, "main", &store.Item{Name: "guide.md", Format: "markdown", ItemType: "file", PreviewHTML: page}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "guide.md", []*model.Block{done, left}))

	get := func(locale string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/preview/main?item=guide.md&locale="+url.QueryEscape(locale), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		assert.Contains(t, rec.Header().Get("Content-Security-Policy"), "sandbox")
		return rec
	}
	for _, own := range []string{"", "en"} {
		assert.Equal(t, page, get(own).Body.String(), "the document's own edition: %q", own)
	}
	nb := get("nb")
	require.Equal(t, http.StatusOK, nb.Code)
	assert.Equal(t, `<h1 class="top"><kat-block id="u-1">Installer &lt;b&gt; &amp; <strong>kjør</strong></kat-block></h1><p><kat-block id="u-2">Restart.</kat-block></p>`, nb.Body.String())
	assert.Equal(t, http.StatusNotFound, get("de").Code)
	assert.Equal(t, http.StatusBadRequest, get("nb;tone").Code)
}

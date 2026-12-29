package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestServerWithBlob(t *testing.T) (*Server, string) {
	t.Helper()
	srv, token := newTestServer(t)

	bs, err := localblob.New(t.TempDir())
	require.NoError(t, err)
	srv.BlobStore = bs

	return srv, token
}

// storeTestBlob stores content in the server's blob store and returns its key,
// so an asset or variant can be registered on it.
func storeTestBlob(t *testing.T, srv *Server, content string) string {
	t.Helper()
	ref, err := srv.BlobStore.Upload(t.Context(), []byte(content), corestorage.UploadOptions{})
	require.NoError(t, err)
	return ref.Key
}

func createTestProjectForAssets(t *testing.T, e http.Handler, token string) string {
	t.Helper()
	body := `{"name":"Asset Test","default_source_language":"en","target_languages":["fr"]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp["id"].(string)
}

func TestAssetUploadURL(t *testing.T) {
	srv, token := newTestServerWithBlob(t)
	e := srv.GetEcho()
	auth := "Bearer " + token
	pid := createTestProjectForAssets(t, e, token)

	// A folder has no upload URLs, so the grant is the server's own route.
	body := `{"blob_key":"aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff6666aaaa1111bbbb2222","content_type":"image/png"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main/upload-url", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var resp UploadURLResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.False(t, resp.Exists)
	assert.Equal(t, "/api/v1/test/"+pid+"/sync/main/blobs/aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff6666aaaa1111bbbb2222", resp.UploadURL)
}

func TestAssetCRUDEndpoints(t *testing.T) {
	srv, token := newTestServerWithBlob(t)
	e := srv.GetEcho()
	auth := "Bearer " + token
	pid := createTestProjectForAssets(t, e, token)
	blob1 := storeTestBlob(t, srv, "diagram")

	// Create asset (workspace-scoped: /api/v1/:ws/:pid/assets/:ref).
	body := `{"blob_key":"` + blob1 + `","mime_type":"image/png","filename":"diagram.png","size_bytes":1024,"item_name":"doc.docx"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusCreated, rec.Code)

	var asset AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &asset))
	assert.NotEmpty(t, asset.ID)
	assert.Equal(t, blob1, asset.BlobKey)
	assert.Equal(t, "image/png", asset.MimeType)
	assert.Equal(t, "diagram.png", asset.Filename)
	assetID := asset.ID

	// List assets.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/assets/main?item_name=doc.docx", nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var listResp map[string][]AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	assert.Len(t, listResp["assets"], 1)

	// Get single asset.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/assets/main/"+assetID, nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var gotAsset AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &gotAsset))
	assert.Equal(t, assetID, gotAsset.ID)

	// Delete asset.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/test/"+pid+"/assets/main/"+assetID, nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNoContent, rec.Code)

	// Verify deleted.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/assets/main/"+assetID, nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestAssetVariantEndpoints(t *testing.T) {
	srv, token := newTestServerWithBlob(t)
	e := srv.GetEcho()
	auth := "Bearer " + token
	pid := createTestProjectForAssets(t, e, token)
	blob2, blob3 := storeTestBlob(t, srv, "logo"), storeTestBlob(t, srv, "logo fr")

	// Create asset first (workspace-scoped).
	body := `{"blob_key":"` + blob2 + `","mime_type":"image/png","filename":"logo.png"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	var asset AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &asset))
	assetID := asset.ID

	// Create variant.
	body = `{"locale":"fr-FR","blob_key":"` + blob3 + `","mime_type":"image/png","status":"draft","size_bytes":512}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main/"+assetID+"/variants", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusCreated, rec.Code)

	var variant AssetVariantResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &variant))
	assert.Equal(t, "fr-FR", variant.Locale)
	assert.Equal(t, "draft", variant.Status)

	// List variants.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/assets/main/"+assetID+"/variants", nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var listResp map[string][]AssetVariantResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	assert.Len(t, listResp["variants"], 1)
	assert.Equal(t, "fr-FR", listResp["variants"][0].Locale)
}

func TestAssetValidation(t *testing.T) {
	srv, token := newTestServerWithBlob(t)
	e := srv.GetEcho()
	auth := "Bearer " + token
	pid := createTestProjectForAssets(t, e, token)

	// Missing blob_key.
	body := `{"mime_type":"image/png"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Missing mime_type.
	body = `{"blob_key":"abc123"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Missing blob_key on upload-url.
	body = `{"content_type":"image/png"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main/upload-url", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Missing locale on variant.
	body = `{"blob_key":"abc"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main/fake-id/variants", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAssetNoBlobStore(t *testing.T) {
	srv, token := newTestServer(t)
	srv.BlobStore = nil // explicitly clear to test missing blob store
	e := srv.GetEcho()
	auth := "Bearer " + token
	pid := createTestProjectForAssets(t, e, token)

	// Upload URL should fail when no blob store.
	body := `{"blob_key":"test","content_type":"image/png"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main/upload-url", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestAssetStreamScopedRoutes(t *testing.T) {
	srv, token := newTestServerWithBlob(t)
	e := srv.GetEcho()
	auth := "Bearer " + token
	pid := createTestProjectForAssets(t, e, token)
	blob4 := storeTestBlob(t, srv, "stream")

	// Create asset via workspace-scoped ref route (ref=main).
	body := `{"blob_key":"` + blob4 + `","mime_type":"image/png","filename":"stream.png"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusCreated, rec.Code)

	var asset AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &asset))
	assetID := asset.ID

	// List via workspace-scoped ref route.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/assets/main", nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var listResp map[string][]AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	assert.Len(t, listResp["assets"], 1)

	// Get via workspace-scoped ref route.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/assets/main/"+assetID, nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Delete via workspace-scoped ref route.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/test/"+pid+"/assets/main/"+assetID, nil)
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNoContent, rec.Code)
}

// slowBlobStore blocks GenerateDownloadURL until its context is cancelled. It
// embeds the BlobStore interface (nil) so only the one method under test is
// implemented; any other call would panic, which is the intent.
type slowBlobStore struct {
	corestorage.BlobStore
	reached chan struct{}
}

func (s *slowBlobStore) GenerateDownloadURL(ctx context.Context, _ string, _ corestorage.SignOptions) (string, error) {
	close(s.reached)
	<-ctx.Done()
	return "", ctx.Err()
}

// TestGenerateDownloadURL_HonorsRequestCancellation locks the context-threading
// contract for the asset handlers: generateDownloadURL runs the blob-store call
// on the request's context (the handlers pass c.Request().Context()), so a
// client disconnect — modelled here by cancelling the context — aborts the
// store call instead of blocking forever on a detached context.Background().
func TestGenerateDownloadURL_HonorsRequestCancellation(t *testing.T) {
	bs := &slowBlobStore{reached: make(chan struct{})}
	srv := &Server{BlobStore: bs}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan string, 1)
	go func() { done <- srv.generateDownloadURL(ctx, "blob-key") }()

	// The handler helper must actually reach the blob store first.
	select {
	case <-bs.reached:
	case <-time.After(2 * time.Second):
		t.Fatal("generateDownloadURL never reached the blob store")
	}

	cancel() // the client disconnects mid-request

	select {
	case url := <-done:
		assert.Empty(t, url, "a cancelled request must not yield a download URL")
	case <-time.After(2 * time.Second):
		t.Fatal("generateDownloadURL ignored request cancellation — the blob-store call ran on a detached context")
	}
}

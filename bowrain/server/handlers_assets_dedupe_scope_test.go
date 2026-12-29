package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
)

// An upload-url request answers that a blob exists only when an asset or
// variant of the caller's own workspace names it. A blob stored for another
// workspace's asset gets an upload grant like a blob nobody stored.
func TestAssetUploadURL_ExistsOnlyForTheCallersWorkspace(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	ctx := t.Context()
	addWorkspaceWithOwner(t, s, "ws-far", "far", "user-far", "far@example.com")
	for _, p := range []*platstore.Project{
		{ID: "p-near", Name: "Near", WorkspaceID: "test-ws", DefaultSourceLanguage: "en"},
		{ID: "p-far", Name: "Far", WorkspaceID: "ws-far", DefaultSourceLanguage: "en"},
	} {
		require.NoError(t, s.ContentStore.CreateProject(ctx, p))
	}
	store := func(content string) string {
		ref, err := s.BlobStore.Upload(ctx, []byte(content), corestorage.UploadOptions{ContentType: "image/png"})
		require.NoError(t, err)
		return ref.Key
	}
	farKey, nearKey := store("far image"), store("near image")
	farAsset := &venue.Asset{BlobKey: farKey, MimeType: "image/png"}
	require.NoError(t, s.ContentStore.StoreAsset(ctx, "p-far", "main", farAsset))
	nearAsset := &venue.Asset{BlobKey: nearKey, MimeType: "image/png"}
	require.NoError(t, s.ContentStore.StoreAsset(ctx, "p-near", "main", nearAsset))

	fresh := hashOf([]byte("an image nobody stored"))
	exists := func(path, key string) bool {
		t.Helper()
		rec := memoryReq(t, s, http.MethodPost, path, token, `{"blob_key":"`+key+`","content_type":"image/png"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp UploadURLResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, resp.Exists, resp.UploadURL == "", "an upload grant for every blob the workspace does not have")
		return resp.Exists
	}
	assetPath := "/api/v1/test/p-near/assets/main/upload-url"
	variantPath := "/api/v1/test/p-near/assets/main/" + nearAsset.ID + "/variants/upload-url"
	for _, path := range []string{assetPath, variantPath} {
		assert.False(t, exists(path, farKey), "%s: another workspace's blob", path)
		assert.False(t, exists(path, fresh), "%s: a blob nobody stored", path)
		assert.True(t, exists(path, nearKey), "%s: the workspace's own blob", path)
	}
}

// A store that signs checksums grants an asset upload only bound to the
// blob's digest: a client without the checksum headers is told to upgrade,
// so no plain URL can let other bytes replace a stored blob. A store that
// presigns without checksums grants no URL for a stored blob. Registration
// refuses a key that names no stored blob, and a stored blob stays as it was.
func TestAssetUploadURL_AStoredBlobGetsNoPlainURL(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	ctx := t.Context()
	addWorkspaceWithOwner(t, s, "ws-far", "far", "user-far", "far@example.com")
	for _, p := range []*platstore.Project{
		{ID: "p-near", Name: "Near", WorkspaceID: "test-ws", DefaultSourceLanguage: "en"},
		{ID: "p-far", Name: "Far", WorkspaceID: "ws-far", DefaultSourceLanguage: "en"},
	} {
		require.NoError(t, s.ContentStore.CreateProject(ctx, p))
	}
	farBytes := []byte("far image")
	ref, err := s.BlobStore.Upload(ctx, farBytes, corestorage.UploadOptions{ContentType: "image/png"})
	require.NoError(t, err)
	require.NoError(t, s.ContentStore.StoreAsset(ctx, "p-far", "main", &venue.Asset{BlobKey: ref.Key, MimeType: "image/png"}))
	backing := s.BlobStore

	ask := func(body string, want int) UploadURLResponse {
		t.Helper()
		rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/p-near/assets/main/upload-url", token, body)
		require.Equal(t, want, rec.Code, rec.Body.String())
		var resp UploadURLResponse
		if want == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		}
		return resp
	}
	fresh := hashOf([]byte("a blob nobody stored"))

	t.Run("a store that signs checksums", func(t *testing.T) {
		signing := &presigningStore{BlobStore: backing}
		s.BlobStore = signing
		ask(`{"blob_key":"`+ref.Key+`","content_type":"image/png"}`, http.StatusUpgradeRequired)
		ask(`{"blob_key":"`+fresh+`","content_type":"image/png"}`, http.StatusUpgradeRequired)
		assert.Empty(t, signing.granted, "nothing is signed for a client without the checksum headers")

		bound := ask(`{"blob_key":"`+ref.Key+`","content_type":"image/png","checksum":"sha256"}`, http.StatusOK)
		assert.False(t, bound.Exists)
		assert.NotEmpty(t, bound.UploadURL)
		assert.NotEmpty(t, bound.UploadHeaders, "the URL is bound to the blob's digest")
	})
	t.Run("a store that presigns without checksums", func(t *testing.T) {
		plain := &plainPresigningStore{BlobStore: backing}
		s.BlobStore = plain
		resp := ask(`{"blob_key":"`+ref.Key+`","content_type":"image/png"}`, http.StatusOK)
		assert.False(t, resp.Exists)
		assert.Empty(t, resp.UploadURL, "a stored blob gets no plain URL")
		assert.NotEmpty(t, ask(`{"blob_key":"`+fresh+`","content_type":"image/png"}`, http.StatusOK).UploadURL,
			"a blob nobody stored gets one")
	})

	s.BlobStore = backing
	rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/p-near/assets/main", token,
		`{"blob_key":"`+fresh+`","mime_type":"image/png"}`)
	assert.Equal(t, http.StatusConflict, rec.Code, "a key that names no stored blob is not registered: "+rec.Body.String())
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/p-near/assets/main", token,
		`{"blob_key":"`+ref.Key+`","mime_type":"image/png"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rc, err := s.BlobStore.Download(ctx, ref.Key)
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, farBytes, got, "the stored blob is unchanged")
}

// plainPresigningStore presigns uploads without checksums, wrapping a store
// that cannot presign.
type plainPresigningStore struct {
	corestorage.BlobStore
}

func (p *plainPresigningStore) GenerateUploadURL(_ context.Context, key string, _ corestorage.SignOptions) (string, error) {
	return "https://objects.example/" + key + "?signature=stub", nil
}

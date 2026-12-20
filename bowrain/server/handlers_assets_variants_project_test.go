package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
)

// The variants of an asset are read and written through the asset's own
// project. An asset of another project is not found there, and its variants
// stay as they are.
func TestAssetVariants_BelongToTheAssetsProject(t *testing.T) {
	srv, ownerJWT, wsSlug, _, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	bs, err := localblob.New(t.TempDir())
	require.NoError(t, err)
	srv.BlobStore = bs

	other := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, other))
	elsewhere := mustCreateProject(t, srv, "Elsewhere", other.ID).ID

	theirs := &venue.Asset{BlobKey: "aaaa0001", MimeType: "image/png"}
	require.NoError(t, srv.ContentStore.StoreAsset(ctx, elsewhere, "main", theirs))
	require.NoError(t, srv.ContentStore.StoreAssetVariant(ctx, elsewhere,
		&venue.AssetVariant{AssetID: theirs.ID, Locale: "fr", BlobKey: "aaaa0002", MimeType: "image/png"}))
	own := &venue.Asset{BlobKey: "bbbb0001", MimeType: "image/png"}
	require.NoError(t, srv.ContentStore.StoreAsset(ctx, pid, "main", own))

	call := func(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/"+wsSlug+"/"+pid+"/assets/main/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownerJWT)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	listed := func(t *testing.T, assetID string) []AssetVariantResponse {
		t.Helper()
		rec := call(t, http.MethodGet, assetID+"/variants", "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp map[string][]AssetVariantResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp["variants"]
	}
	variantRef, err := bs.Upload(ctx, []byte("the French image"), storage.UploadOptions{})
	require.NoError(t, err)
	variant := `{"locale":"fr","blob_key":"` + variantRef.Key + `","mime_type":"image/png"}`

	t.Run("an asset of another project", func(t *testing.T) {
		assert.Empty(t, listed(t, theirs.ID))
		assert.Equal(t, http.StatusNotFound, call(t, http.MethodPost, theirs.ID+"/variants", variant).Code)

		stored, err := srv.ContentStore.GetAssetVariant(ctx, elsewhere, theirs.ID, "fr")
		require.NoError(t, err)
		assert.Equal(t, "aaaa0002", stored.BlobKey, "the other project's variant is unchanged")
	})
	t.Run("an asset that does not exist", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound, call(t, http.MethodPost, "no-such-asset/variants", variant).Code)
	})
	t.Run("an asset of the project", func(t *testing.T) {
		assert.Equal(t, http.StatusCreated, call(t, http.MethodPost, own.ID+"/variants", variant).Code)
		got := listed(t, own.ID)
		require.Len(t, got, 1)
		assert.Equal(t, variantRef.Key, got[0].BlobKey)
	})
	t.Run("a blob the workspace stores already is not signed for upload", func(t *testing.T) {
		ref, err := bs.Upload(ctx, []byte("stored content"), storage.UploadOptions{})
		require.NoError(t, err)
		require.NoError(t, srv.ContentStore.StoreAsset(ctx, pid, "main", &venue.Asset{BlobKey: ref.Key, MimeType: "image/png"}))
		rec := call(t, http.MethodPost, own.ID+"/variants/upload-url", `{"blob_key":"`+ref.Key+`"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp UploadURLResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.True(t, resp.Exists)
		assert.Empty(t, resp.UploadURL)
	})
}

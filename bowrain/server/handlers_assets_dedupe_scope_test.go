package server

import (
	"encoding/json"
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

	exists := func(path, key string) bool {
		t.Helper()
		rec := memoryReq(t, s, http.MethodPost, path, token, `{"blob_key":"`+key+`","content_type":"image/png"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp UploadURLResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.Exists
	}
	assetPath := "/api/v1/test/p-near/assets/main/upload-url"
	variantPath := "/api/v1/test/p-near/assets/main/" + nearAsset.ID + "/variants/upload-url"
	for _, path := range []string{assetPath, variantPath} {
		assert.False(t, exists(path, farKey), "%s: another workspace's blob", path)
		assert.True(t, exists(path, nearKey), "%s: the workspace's own blob", path)
	}
}

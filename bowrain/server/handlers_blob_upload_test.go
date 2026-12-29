package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/host/venue/client"
)

// storedBlob is what the server's file storage holds under key, and nil when it
// holds nothing.
func storedBlob(t *testing.T, s *Server, key string) []byte {
	t.Helper()
	rc, err := s.BlobStore.Download(t.Context(), key)
	if err != nil {
		require.ErrorIs(t, err, corestorage.ErrBlobNotFound)
		return nil
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	return data
}

// A client stores a picture on a server that keeps its files in a folder, and
// reads it back, with the calls a push and a pull make.
func TestBlobUpload_APictureIsStoredInAFolder(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	pid := createTestProjectForAssets(t, s.GetEcho(), token)
	hs := httptest.NewServer(s.GetEcho())
	defer hs.Close()
	c := client.NewWorkspaceClient(hs.URL, "test", pid, token)
	for name, size := range map[string]int{
		"a picture": 12_000,
		"a video over the limit of other requests": requestBodyLimit + 1_000_000,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			data := bytes.Repeat([]byte("picture "), size/8)
			key := hashOf(data)

			grant, err := c.GetAssetUploadURL(ctx, key, "image/png", int64(len(data)))
			require.NoError(t, err)
			require.False(t, grant.Exists)
			require.NoError(t, c.UploadBlob(ctx, grant.UploadURL, grant.UploadHeaders, data, "image/png"))
			_, err = c.PushAsset(ctx, client.AssetInput{BlobKey: key, ItemName: "guide.docx", SourceID: "image1", MimeType: "image/png"})
			require.NoError(t, err)

			got, err := c.DownloadBlob(ctx, "/api/v1/test/"+pid+"/sync/main/blobs/"+key)
			require.NoError(t, err)
			assert.True(t, bytes.Equal(data, got), "the bytes come back whole")
			again, err := c.GetAssetUploadURL(ctx, key, "image/png", int64(len(data)))
			require.NoError(t, err)
			assert.True(t, again.Exists, "a second push sends nothing")
		})
	}
}

// Only the bytes that a key names are stored, so no upload changes a stored blob.
func TestBlobUpload_OtherBytesAreNotStored(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	path := "/api/v1/test/" + createTestProjectForAssets(t, s.GetEcho(), token) + "/sync/main/blobs/"
	put := func(key, body string) int { return memoryReq(t, s, http.MethodPut, path+key, token, body).Code }
	key := hashOf([]byte("the picture"))

	assert.Equal(t, http.StatusBadRequest, put(key, "another picture"))
	assert.Nil(t, storedBlob(t, s, key))
	assert.Equal(t, http.StatusBadRequest, put("not-a-digest", "the picture"))

	require.Equal(t, http.StatusNoContent, put(key, "the picture"))
	assert.Equal(t, http.StatusBadRequest, put(key, "another picture"))
	assert.Equal(t, "the picture", string(storedBlob(t, s, key)))
	assert.Equal(t, http.StatusNoContent, put(key, "the picture"), "a second upload of the same picture changes nothing")
}

func TestBlobUpload_NeedsThePermissionOfTheOtherAssetRoutes(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	pid := createTestProjectForAssets(t, s.GetEcho(), token)
	outsider := addWorkspaceWithOwner(t, s, "ws-far", "far", "user-far", "far@example.com")
	key := hashOf([]byte("the picture"))
	upload := "/api/v1/test/" + pid + "/sync/main/blobs/" + key
	for name, tc := range map[string]struct {
		token, path string
		want        int
	}{
		"a viewer":                      {memberToken(t, s, "user-viewer", platauth.RoleViewer), upload, http.StatusForbidden},
		"an outsider":                   {outsider, upload, http.StatusForbidden},
		"an outsider's own workspace":   {outsider, "/api/v1/far/" + pid + "/sync/main/blobs/" + key, http.StatusNotFound},
		"nobody":                        {"", upload, http.StatusUnauthorized},
		"a project without a workspace": {token, "/api/v1/projects/" + pid + "/sync/main/blobs/" + key, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			rec := memoryReq(t, s, http.MethodPut, tc.path, tc.token, "the picture")
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			assert.Nil(t, storedBlob(t, s, key))
		})
	}
}

// takesAnything reads every upload to its end and stores nothing.
type takesAnything struct {
	corestorage.BlobStore
	uploads int
}

func (s *takesAnything) UploadStream(_ context.Context, _ string, r io.Reader) error {
	s.uploads++
	_, err := io.Copy(io.Discard, r)
	return err
}

// zeros is an endless body.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestBlobUpload_HasALimit(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	path := "/api/v1/test/" + createTestProjectForAssets(t, s.GetEcho(), token) + "/sync/main/blobs/" + hashOf(nil)
	store := &takesAnything{BlobStore: s.BlobStore}
	s.BlobStore = store
	for name, tc := range map[string]struct {
		size     int64
		declared bool
		want     int
		uploads  int
	}{
		"at the limit":                    {blobUploadLimit, true, http.StatusNoContent, 1},
		"over the limit":                  {blobUploadLimit + 1, true, http.StatusRequestEntityTooLarge, 0},
		"over the limit, size not stated": {blobUploadLimit + 1, false, http.StatusRequestEntityTooLarge, 1},
	} {
		t.Run(name, func(t *testing.T) {
			store.uploads = 0
			req := httptest.NewRequest(http.MethodPut, path, io.LimitReader(zeros{}, tc.size))
			req.ContentLength = -1
			if tc.declared {
				req.ContentLength = tc.size
			}
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			s.GetEcho().ServeHTTP(rec, req)
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			assert.Equal(t, tc.uploads, store.uploads)
		})
	}
}

// A store that signs upload URLs takes no bytes through the server.
func TestBlobUpload_NotForAStoreWithItsOwnAddresses(t *testing.T) {
	s, token := newTestServerWithBlob(t)
	path := "/api/v1/test/" + createTestProjectForAssets(t, s.GetEcho(), token) + "/sync/main/blobs/"
	s.BlobStore = &presigningStore{BlobStore: s.BlobStore}
	assert.Equal(t, http.StatusNotFound, memoryReq(t, s, http.MethodPut, path+hashOf([]byte("x")), token, "x").Code)
}

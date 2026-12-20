package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corestorage "github.com/neokapi/neokapi/core/storage"
)

// keyRecordingStore records every key a blob store call names.
type keyRecordingStore struct {
	corestorage.BlobStore
	mu   sync.Mutex
	keys []string
}

func (k *keyRecordingStore) saw(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys = append(k.keys, key)
}

func (k *keyRecordingStore) seen() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.keys...)
}

func (k *keyRecordingStore) Download(ctx context.Context, key string) (io.ReadCloser, error) {
	k.saw(key)
	return k.BlobStore.Download(ctx, key)
}

func (k *keyRecordingStore) Delete(ctx context.Context, key string) error {
	k.saw(key)
	return k.BlobStore.Delete(ctx, key)
}

func (k *keyRecordingStore) Exists(ctx context.Context, key string) (bool, error) {
	k.saw(key)
	return k.BlobStore.Exists(ctx, key)
}

func (k *keyRecordingStore) GenerateUploadURL(ctx context.Context, key string, opts corestorage.SignOptions) (string, error) {
	k.saw(key)
	return k.BlobStore.GenerateUploadURL(ctx, key, opts)
}

// A key that is not a SHA-256 digest is refused with 400 on every route that
// names a blob, before any blob store call, so it can neither read nor
// remove an object.
func TestBlobKeys_RefuseANonDigestKeyBeforeTheStore(t *testing.T) {
	srv, token := newTestServerWithBlob(t)
	e := srv.GetEcho()
	pid := createTestProjectForAssets(t, e, token)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// An asset to hang variants on, registered on a stored blob.
	assets := "/api/v1/test/" + pid + "/assets/main"
	stored, err := srv.BlobStore.Upload(t.Context(), []byte("an image"), corestorage.UploadOptions{})
	require.NoError(t, err)
	rec := call(http.MethodPost, assets, `{"blob_key":"`+stored.Key+`","mime_type":"image/png","filename":"a.png"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var asset AssetResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &asset))

	store := &keyRecordingStore{BlobStore: srv.BlobStore}
	srv.BlobStore = store

	const refused = `{"error":"blob_key is not a sha256 digest"}`
	for _, key := range []string{"../other", "other-workspace/" + strings.Repeat("b", 64), strings.Repeat("B", 64), "manifest-1.json"} {
		k, err := json.Marshal(key)
		require.NoError(t, err)
		for _, tc := range []struct{ name, path, body string }{
			{"asset", assets, `{"blob_key":` + string(k) + `,"mime_type":"image/png","filename":"a.png"}`},
			{"asset upload-url", assets + "/upload-url", `{"blob_key":` + string(k) + `,"content_type":"image/png","checksum":"sha256"}`},
			{"variant", assets + "/" + asset.ID + "/variants", `{"locale":"fr","blob_key":` + string(k) + `,"mime_type":"image/png"}`},
			{"variant upload-url", assets + "/" + asset.ID + "/variants/upload-url", `{"locale":"fr","blob_key":` + string(k) + `,"content_type":"image/png"}`},
		} {
			rec := call(http.MethodPost, tc.path, tc.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, "%s %q", tc.name, key)
			assert.JSONEq(t, refused, rec.Body.String(), "%s %q", tc.name, key)
		}
	}
	assert.Empty(t, store.seen(), "no blob store call names a refused key")
}

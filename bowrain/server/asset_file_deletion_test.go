package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
)

// goneStore is a store whose files are deleted after somebody has read them.
type goneStore struct{ corestorage.BlobStore }

func (goneStore) Exists(context.Context, string) (bool, error) { return false, nil }

// A file can be deleted with the last project that had it, after the server has read it
// for a registration. The registration is rejected, and the client uploads the file again.
func TestRegisterAsset_FileDeletedMeanwhile(t *testing.T) {
	e := newAddressEnv(t)
	e.workspace(t, e.ada, "fernwell")
	files, err := localblob.New(t.TempDir())
	require.NoError(t, err)
	e.one.BlobStore = files
	var project string
	require.NoError(t, e.db.QueryRowContext(t.Context(), `SELECT id FROM projects`).Scan(&project))
	ref, err := files.Upload(t.Context(), []byte("a picture"), corestorage.UploadOptions{})
	require.NoError(t, err)
	asset := &venue.Asset{BlobKey: ref.Key, MimeType: "image/png"}
	require.NoError(t, e.one.ContentStore.StoreAsset(t.Context(), project, "main", asset))

	for path, body := range map[string]string{
		"/assets/main":                           `{"blob_key":"` + ref.Key + `","mime_type":"image/png"}`,
		"/assets/main/" + asset.ID + "/variants": `{"blob_key":"` + ref.Key + `","mime_type":"image/png","locale":"nb"}`,
	} {
		e.one.BlobStore = goneStore{files}
		code, answer := e.call(t, e.one, e.ada, http.MethodPost, "fernwell/"+project+path, body)
		assert.Equal(t, http.StatusConflict, code, answer)
		assert.Contains(t, answer, errNoStoredContent)

		e.one.BlobStore = files
		code, answer = e.call(t, e.one, e.ada, http.MethodPost, "fernwell/"+project+path, body)
		assert.Equal(t, http.StatusCreated, code, answer)
	}
}

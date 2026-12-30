package fileuse_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// refusing is a file store that rejects every deletion. there and lookErr are what it
// returns when somebody looks for a file.
type refusing struct {
	corestorage.BlobStore
	there   bool
	lookErr error
	deleted []string
}

var errRefused = errors.New("not now")

func (r *refusing) Delete(_ context.Context, key string) error {
	r.deleted = append(r.deleted, key)
	return errRefused
}

func (r *refusing) Exists(context.Context, string) (bool, error) { return r.there, r.lookErr }

func TestDelete(t *testing.T) {
	key := strings.Repeat("a", 64)

	t.Run("a file that is still there is an error", func(t *testing.T) {
		require.ErrorIs(t, fileuse.Delete(t.Context(), &refusing{there: true}, key), errRefused)
	})
	t.Run("a file that is gone is none", func(t *testing.T) {
		require.NoError(t, fileuse.Delete(t.Context(), &refusing{}, key))
	})
	t.Run("a look that fails leaves the error", func(t *testing.T) {
		require.ErrorIs(t, fileuse.Delete(t.Context(), &refusing{lookErr: errors.New("no answer")}, key), errRefused)
	})
	t.Run("a key of another form has no file", func(t *testing.T) {
		files := &refusing{there: true}
		require.NoError(t, fileuse.Delete(t.Context(), files, "not a key"))
		assert.Empty(t, files.deleted)
	})
}

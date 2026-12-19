package blobverify

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/storage"
)

// untouchable is a tagged blob store that fails the test on any call.
type untouchable struct {
	storage.BlobStore
	t *testing.T
}

func (u untouchable) Download(context.Context, string) (io.ReadCloser, error) {
	u.t.Error("Download called")
	return nil, storage.ErrBlobNotFound
}

func (u untouchable) DownloadTagged(context.Context, string) (io.ReadCloser, string, error) {
	u.t.Error("DownloadTagged called")
	return nil, "", storage.ErrBlobNotFound
}

func (u untouchable) DeleteTagged(context.Context, string, string) error {
	u.t.Error("DeleteTagged called")
	return nil
}

// A key that is not a SHA-256 digest is refused before the store is read, so
// a verified read can never delete an object outside the content tree.
func TestReadAndVerify_RefuseANonDigestKey(t *testing.T) {
	bs := untouchable{t: t}
	for _, key := range []string{"../x", "ws/" + strings.Repeat("a", 64), strings.Repeat("A", 64), strings.Repeat("a", 63), ""} {
		_, err := Read(t.Context(), bs, key)
		require.ErrorIs(t, err, ErrNotContentKey, "Read %q", key)
		require.ErrorIs(t, Verify(t.Context(), bs, key), ErrNotContentKey, "Verify %q", key)
	}
}

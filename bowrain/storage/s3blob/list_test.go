package s3blob

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/core/storage"
)

func TestListReturnsEveryObjectWithItsKey(t *testing.T) {
	s := newS3Store(t)
	content, err := s.Upload(t.Context(), []byte("content"), storage.UploadOptions{})
	require.NoError(t, err)
	part, err := s.Upload(t.Context(), []byte("a part"), storage.UploadOptions{
		Key: staging.ChunkKey("ws-1", "prj-1", keyOf([]byte("a part"))),
	})
	require.NoError(t, err)
	put := func(name string) {
		_, err := s.client.PutObject(t.Context(), &s3.PutObjectInput{
			Bucket: aws.String(s.bucket), Key: aws.String(name), Body: bytes.NewReader([]byte("stray")),
		})
		require.NoError(t, err)
	}
	put("blobs/ab/cd/" + content.Key)
	put("blobs/notes.txt")
	put("other/" + content.Key)
	put("blobs-of-another-store/" + content.Key)

	found := map[string]blobverify.File{}
	list := func(f blobverify.File) error {
		assert.WithinDuration(t, time.Now(), f.Stored, 10*time.Minute)
		f.Stored = time.Time{}
		found[f.Name] = f
		return nil
	}
	require.NoError(t, s.List(t.Context(), list))
	name := "blobs/" + content.Key[:2] + "/" + content.Key[2:4] + "/" + content.Key
	assert.Equal(t, map[string]blobverify.File{
		name:                         {Name: name, Key: content.Key, Size: 7},
		"blobs/" + part.Key:          {Name: "blobs/" + part.Key, Key: part.Key, Size: 6},
		"blobs/ab/cd/" + content.Key: {Name: "blobs/ab/cd/" + content.Key, Size: 5},
		"blobs/notes.txt":            {Name: "blobs/notes.txt", Size: 5},
	}, found)

	stop := errors.New("enough")
	require.ErrorIs(t, s.List(t.Context(), func(blobverify.File) error { return stop }), stop)

	// The store returns at most 1,000 objects in one answer.
	puts, ctx := errgroup.WithContext(t.Context())
	puts.SetLimit(16)
	for i := range 1100 {
		puts.Go(func() error {
			_, err := s.Upload(ctx, fmt.Appendf(nil, "object %d", i), storage.UploadOptions{})
			return err
		})
	}
	require.NoError(t, puts.Wait())
	require.NoError(t, s.List(t.Context(), list))
	assert.Len(t, found, 1104)
}

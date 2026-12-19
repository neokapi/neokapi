package s3blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/core/storage"
)

func keyOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// putRaw writes bytes under key without any check, as an unsigned direct
// upload could.
func putRaw(t *testing.T, s *Store, key string, data []byte) {
	t.Helper()
	objKey, err := s.objectKey(key)
	require.NoError(t, err)
	_, err = s.client.PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(objKey), Body: bytes.NewReader(data),
	})
	require.NoError(t, err)
}

func readAll(t *testing.T, s *Store, key string) []byte {
	t.Helper()
	rc, err := s.Download(t.Context(), key)
	require.NoError(t, err)
	defer rc.Close()
	b, err := io.ReadAll(rc)
	require.NoError(t, err)
	return b
}

// A checksum-signed URL takes the bytes its key names, with the headers it
// was signed with, and nothing else.
func TestChecksumUploadURL_TakesOnlyTheNamedBytes(t *testing.T) {
	s := newS3Store(t)
	ctx := t.Context()
	good := []byte("the bytes this key names")
	key := keyOf(good)

	url, headers, err := s.GenerateChecksumUploadURL(ctx, key, storage.SignOptions{ExpiresIn: 5 * time.Minute})
	require.NoError(t, err)
	require.NotEmpty(t, headers, "the client is told which headers to send")

	put := func(data []byte, withHeaders bool) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(data))
		require.NoError(t, err)
		if withHeaders {
			for k, v := range headers {
				req.Header.Set(k, v)
			}
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	assert.NotEqual(t, http.StatusOK, put([]byte("other bytes"), true), "other bytes are refused")
	exists, err := s.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, exists, "nothing was stored under the key")
	assert.NotEqual(t, http.StatusOK, put(good, false), "the signed headers are required")
	assert.Equal(t, http.StatusOK, put(good, true))
	assert.Equal(t, good, readAll(t, s, key))

	_, _, err = s.GenerateChecksumUploadURL(ctx, "not-a-digest", storage.SignOptions{})
	assert.Error(t, err)
}

// A tagged delete removes only the object that was read. When a correct copy
// replaced it after the read, the delete is refused and the copy stays.
func TestDeleteTagged_LeavesAnObjectWrittenAfterTheRead(t *testing.T) {
	s := newS3Store(t)
	ctx := t.Context()
	good := []byte("correct content")
	key := keyOf(good)

	putRaw(t, s, key, []byte("wrong content"))
	rc, tag, err := s.DownloadTagged(ctx, key)
	require.NoError(t, err)
	_ = rc.Close()
	require.NotEmpty(t, tag)

	putRaw(t, s, key, good) // the owner's upload lands between read and delete
	require.ErrorIs(t, s.DeleteTagged(ctx, key, tag), blobverify.ErrBlobChanged)
	assert.Equal(t, good, readAll(t, s, key), "the correct copy is still there")

	_, current, err := s.DownloadTagged(ctx, key)
	require.NoError(t, err)
	require.NoError(t, s.DeleteTagged(ctx, key, current))
	exists, err := s.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, exists)
}

// Read returns matching bytes, and removes an object whose bytes do not match
// its key so the next upload can store the right ones.
func TestVerifyRead_RemovesAMismatchedObject(t *testing.T) {
	s := newS3Store(t)
	ctx := t.Context()
	good := []byte("verified content")
	key := keyOf(good)

	putRaw(t, s, key, []byte("not what the key names"))
	_, err := blobverify.Read(ctx, s, key)
	require.ErrorIs(t, err, blobverify.ErrContentMismatch)
	exists, err := s.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, exists, "the mismatched object is gone")

	putRaw(t, s, key, good)
	got, err := blobverify.Read(ctx, s, key)
	require.NoError(t, err)
	assert.Equal(t, good, got)
}

// landsAfterRead is the real store with one more write between Read's read
// and its delete: the owner's correct upload arriving in that gap.
type landsAfterRead struct {
	*Store
	land func()
}

func (l *landsAfterRead) DownloadTagged(ctx context.Context, key string) (io.ReadCloser, string, error) {
	rc, tag, err := l.Store.DownloadTagged(ctx, key)
	if err == nil {
		data, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			return nil, "", readErr
		}
		l.land()
		rc = io.NopCloser(bytes.NewReader(data))
	}
	return rc, tag, err
}

// When a correct copy lands after the mismatched bytes were read, Read refuses
// what it read and leaves the correct copy in place.
func TestVerifyRead_LeavesACorrectCopyThatLandsDuringTheCheck(t *testing.T) {
	s := newS3Store(t)
	ctx := t.Context()
	good := []byte("the owner's bytes")
	key := keyOf(good)

	putRaw(t, s, key, []byte("bytes that do not match"))
	racing := &landsAfterRead{Store: s, land: func() { putRaw(t, s, key, good) }}

	_, err := blobverify.Read(ctx, racing, key)
	require.ErrorIs(t, err, blobverify.ErrContentMismatch)
	assert.Equal(t, good, readAll(t, s, key), "the correct copy written during the check is kept")
}

// Every store call refuses a key that is not a SHA-256 digest, so no caller
// can name an object outside the content-addressed tree; the verified read
// refuses one before reading or deleting anything.
func TestStore_RefusesANonDigestKey(t *testing.T) {
	s := newS3Store(t)
	ctx := t.Context()
	good := []byte("an object beside the one a bad key would reach")
	key := keyOf(good)
	putRaw(t, s, key, good)

	for _, bad := range []string{"../" + key, "x/../" + key, strings.ToUpper(key), "manifest-1.json", ""} {
		_, err := s.Download(ctx, bad)
		require.ErrorIs(t, err, blobverify.ErrNotContentKey, "Download %q", bad)
		_, _, err = s.DownloadTagged(ctx, bad)
		require.ErrorIs(t, err, blobverify.ErrNotContentKey, "DownloadTagged %q", bad)
		_, err = s.Exists(ctx, bad)
		require.ErrorIs(t, err, blobverify.ErrNotContentKey, "Exists %q", bad)
		require.ErrorIs(t, s.Delete(ctx, bad), blobverify.ErrNotContentKey, "Delete %q", bad)
		require.ErrorIs(t, s.DeleteTagged(ctx, bad, "etag"), blobverify.ErrNotContentKey, "DeleteTagged %q", bad)
		_, err = s.GenerateUploadURL(ctx, bad, storage.SignOptions{})
		require.ErrorIs(t, err, blobverify.ErrNotContentKey, "GenerateUploadURL %q", bad)
		_, err = s.GenerateDownloadURL(ctx, bad, storage.SignOptions{})
		require.ErrorIs(t, err, blobverify.ErrNotContentKey, "GenerateDownloadURL %q", bad)
		_, err = blobverify.Read(ctx, s, bad)
		require.ErrorIs(t, err, blobverify.ErrNotContentKey, "blobverify.Read %q", bad)
		require.ErrorIs(t, blobverify.Verify(ctx, s, bad), blobverify.ErrNotContentKey, "blobverify.Verify %q", bad)
	}
	assert.Equal(t, good, readAll(t, s, key), "nothing was deleted")
}

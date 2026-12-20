package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/neokapi/neokapi/bowrain/storage/s3blob"
	"github.com/neokapi/neokapi/bowrain/testutil/testimage"
	"github.com/neokapi/neokapi/core/storage"
)

// newRealS3BlobStore starts an S3-compatible store and returns the blob store
// the server uses in production, over it.
func newRealS3BlobStore(t *testing.T) *s3blob.Store {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping S3 container test in -short mode")
	}
	const access, secret, bucket = "assetaccess", "assetsecret", "assets"
	ctx := context.Background()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		Image:        testimage.S3,
		Cmd:          []string{"--access", access, "--secret", secret, "posix", "/tmp"},
		ExposedPorts: []string{"7070/tcp"},
		WaitingFor:   wait.ForListeningPort("7070/tcp").WithStartupTimeout(60 * time.Second),
		Started:      true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })
	host, err := container.Host(ctx)
	require.NoError(t, err)
	port, err := container.MappedPort(ctx, "7070/tcp")
	require.NoError(t, err)
	endpoint := fmt.Sprintf("http://%s:%s", host, port.Port())

	admin := s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(endpoint), UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(access, secret, ""),
	})
	_, err = admin.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)

	bs, err := s3blob.New(ctx, s3blob.Options{
		Region: "us-east-1", Bucket: bucket, Endpoint: endpoint, UsePathStyle: true,
		AccessKeyID: access, SecretAccessKey: secret,
	})
	require.NoError(t, err)
	return bs
}

// An asset's blob holds the bytes its key names. A client without checksum
// support is told to upgrade. Bytes stored under the key that it does not name
// are refused when the asset is registered and removed, so the owner's next
// upload stores the right ones; a checksum-signed URL takes only those.
func TestAssetBlob_HoldsTheBytesItsKeyNames(t *testing.T) {
	srv, token := newTestServer(t)
	bs := newRealS3BlobStore(t)
	srv.BlobStore = bs
	e := srv.GetEcho()
	pid := createTestProjectForAssets(t, e, token)
	ctx := t.Context()

	good := []byte("the image the owner pushes")
	key := hashOf(good)

	call := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/assets/main"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	grant := func() UploadURLResponse {
		body := map[string]any{"blob_key": key, "content_type": "image/png", "checksum": "sha256"}
		b, err := json.Marshal(body)
		require.NoError(t, err)
		rec := call("/upload-url", string(b))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out UploadURLResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	put := func(g UploadURLResponse, data []byte) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, g.UploadURL, bytes.NewReader(data))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "image/png")
		for k, v := range g.UploadHeaders {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	register := func() int {
		return call("", `{"blob_key":"`+key+`","mime_type":"image/png","filename":"a.png","item_name":"doc.docx"}`).Code
	}

	// A client without checksum support gets no URL.
	rec := call("/upload-url", `{"blob_key":"`+key+`","content_type":"image/png"}`)
	assert.Equal(t, http.StatusUpgradeRequired, rec.Code, rec.Body.String())

	// Bytes stored under the key that it does not name, as an unsigned URL
	// can write them, are found wrong at registration and removed.
	unsignedURL, err := bs.GenerateUploadURL(ctx, key, storage.SignOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, put(UploadURLResponse{UploadURL: unsignedURL}, []byte("other bytes")))
	assert.Equal(t, http.StatusConflict, register())
	exists, err := bs.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, exists, "the mismatched object was removed")

	// A checksum-signed URL refuses other bytes and takes the named ones.
	signed := grant()
	require.NotEmpty(t, signed.UploadHeaders)
	assert.NotEqual(t, http.StatusOK, put(signed, []byte("other bytes")))
	require.Equal(t, http.StatusOK, put(signed, good))
	assert.Equal(t, http.StatusCreated, register())
	assert.True(t, grant().Exists)

	// A key that is not a content digest gets no URL.
	rec = call("/upload-url", `{"blob_key":"../other","content_type":"image/png","checksum":"sha256"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

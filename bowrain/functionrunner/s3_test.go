package functionrunner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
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

	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
	"github.com/neokapi/neokapi/bowrain/storage/s3blob"
	"github.com/neokapi/neokapi/bowrain/testutil/testimage"
	"github.com/neokapi/neokapi/core/storage"
)

// TestBlobsThroughRealS3 moves a blob in and out through SigV4 presigned URLs
// minted by the platform's own S3 store (bowrain/storage/s3blob) against a
// real S3 API, the Versity gateway the storage tests use.
func TestBlobsThroughRealS3(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping S3 container test in -short mode")
	}
	t.Parallel()
	const access, secret, bucket = "runneraccess", "runnersecret", "function-exchange"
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
		Region:       "us-east-1",
		BaseEndpoint: aws.String(endpoint),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(access, secret, ""),
	})
	_, err = admin.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)

	exchange, err := s3blob.New(ctx, s3blob.Options{
		Region: "us-east-1", Bucket: bucket, Endpoint: endpoint, UsePathStyle: true,
		AccessKeyID: access, SecretAccessKey: secret,
	})
	require.NoError(t, err)

	data := []byte(strings.Repeat("presigned ", 50<<10)) // 500 KiB
	in, err := exchange.Upload(ctx, data, storage.UploadOptions{ContentType: "text/plain"})
	require.NoError(t, err)
	getURL, err := exchange.GenerateDownloadURL(ctx, in.Key, storage.SignOptions{ExpiresIn: 5 * time.Minute})
	require.NoError(t, err)
	// The exchange is the content-addressed blob store, so the output slot is
	// named by the SHA-256 of the bytes the module is expected to write.
	outSum := sha256.Sum256(bytes.ToUpper(data))
	outKey := hex.EncodeToString(outSum[:])
	putURL, err := exchange.GenerateUploadURL(ctx, outKey, storage.SignOptions{ExpiresIn: 5 * time.Minute})
	require.NoError(t, err)
	require.Contains(t, getURL, "X-Amz-Signature")

	wasm := moduleBytes(t, hostileModule)
	client := shared(t)
	req := checkRequest("blobcopy", map[string]string{"mode": "blobcopy"})
	req.Inputs = map[string]*runnerv1.InputBlob{"in": {GetUrl: getURL, MediaType: "text/plain", Size: int64(len(data))}}
	req.Outputs = []*runnerv1.OutputSlot{{Id: outKey, PutUrl: putURL}}

	resp, err := client.InvokeModule(t.Context(), req, wasm)
	require.NoError(t, err)
	require.Equal(t, runnerv1.Status_STATUS_OK, resp.GetStatus(), "error: %s\nlog: %s", resp.GetError(), resp.GetLog())
	require.Equal(t, outKey, resp.GetOutputs()["out"].GetSlotId())

	rc, err := exchange.Download(ctx, outKey)
	require.NoError(t, err)
	defer rc.Close()
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Equal(t, bytes.ToUpper(data), got)

	// A URL presigned for one object authorizes nothing else: the runner's
	// GET of another key with the same signature is refused.
	forged := strings.Replace(getURL, in.Key, outKey, 1)
	forgedReq, err := http.NewRequestWithContext(ctx, http.MethodGet, forged, nil)
	require.NoError(t, err)
	r, err := http.DefaultClient.Do(forgedReq)
	require.NoError(t, err)
	_ = r.Body.Close()
	assert.Equal(t, http.StatusForbidden, r.StatusCode)
}

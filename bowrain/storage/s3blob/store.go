// Package s3blob provides an Amazon S3 (and S3-compatible: MinIO, LocalStack)
// implementation of storage.BlobStore.
//
// Credentials come from the default AWS chain — the ECS/EKS task role in
// production, static keys from the environment for local dev and tests — so no
// secret is ever passed through config. An optional endpoint override plus
// path-style addressing lets the *same* code target MinIO or LocalStack in
// docker-compose, which is what gives local/prod parity: identical code path,
// only the endpoint and credentials differ.
//
// Blobs are content-addressed (SHA-256) and laid out with git-like sharding
// {prefix}/{key[0:2]}/{key[2:4]}/{key}, matching the local and Azure backends so
// a bucket populated by one is readable by another.
//
// Pre-signed PUT/GET URLs are real here (unlike the local filesystem backend),
// so the asset upload/download path goes directly to S3 and never proxies bytes
// through the server. When the server's internal S3 endpoint differs from the
// host a browser can reach (MinIO/LocalStack in compose), PublicEndpoint signs
// URLs against the browser-reachable host.
package s3blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithy "github.com/aws/smithy-go"
	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/core/storage"
)

// Store implements storage.BlobStore using Amazon S3 or an S3-compatible service.
type Store struct {
	client        *s3.Client
	presignClient *s3.PresignClient
	bucket        string
	prefix        string
}

// Options configures an S3 blob store.
type Options struct {
	Region string // AWS region, e.g. "eu-north-1"
	Bucket string // target bucket (required)
	Prefix string // key prefix within the bucket (default "blobs")

	// Endpoint overrides the S3 endpoint the server talks to. Empty in
	// production (the SDK resolves the regional endpoint); set to e.g.
	// "http://localstack:4566" or "http://minio:9000" for compose.
	Endpoint string

	// PublicEndpoint is the S3 host used when signing URLs, i.e. the host a
	// browser or CLI can reach. Empty in production (presigned URLs already
	// carry the public regional host). In compose set it to the host the
	// browser uses, e.g. "http://localhost:4566", so a URL signed by the
	// server (which uses the in-network Endpoint) still resolves client-side.
	PublicEndpoint string

	// UsePathStyle forces path-style addressing (bucket in the path, not the
	// host). Required by MinIO/LocalStack; leave false for real AWS.
	UsePathStyle bool

	// Static credentials for local dev / tests. Empty in production, where the
	// default chain resolves the task role.
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// New constructs an S3 blob store. It validates that a bucket is configured but
// does not verify connectivity — the first Upload/Download surfaces auth or
// endpoint errors.
func New(ctx context.Context, opts Options) (*Store, error) {
	if opts.Bucket == "" {
		return nil, errors.New("s3blob: bucket is required")
	}
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "blobs"
	}

	loadOpts := []func(*config.LoadOptions) error{}
	if opts.Region != "" {
		loadOpts = append(loadOpts, config.WithRegion(opts.Region))
	}
	if opts.AccessKeyID != "" {
		loadOpts = append(loadOpts, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(opts.AccessKeyID, opts.SecretAccessKey, opts.SessionToken)))
	}
	awsCfg, err := config.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return nil, fmt.Errorf("s3blob: load aws config: %w", err)
	}

	applyEndpoint := func(endpoint string) func(*s3.Options) {
		return func(o *s3.Options) {
			if endpoint != "" {
				o.BaseEndpoint = aws.String(endpoint)
			}
			o.UsePathStyle = opts.UsePathStyle
		}
	}

	client := s3.NewFromConfig(awsCfg, applyEndpoint(opts.Endpoint))

	// Sign URLs against the browser-reachable host when it differs from the
	// server's internal endpoint (compose). In production both are empty and
	// the presign client is the same as the main client.
	presignSource := client
	if opts.PublicEndpoint != "" {
		presignSource = s3.NewFromConfig(awsCfg, applyEndpoint(opts.PublicEndpoint))
	}

	return &Store{
		client:        client,
		presignClient: s3.NewPresignClient(presignSource),
		bucket:        opts.Bucket,
		prefix:        prefix,
	}, nil
}

// objectKey maps a key to its S3 object key: a content-addressed key to
// {prefix}/{key[0:2]}/{key[2:4]}/{key}, and a staging key (staging.Parse) to
// {prefix}/staging/{owner}/{digest}. Every blob this store holds is named by
// the SHA-256 of its bytes, alone or under a staging owner, so any other key
// is refused before it can name an object.
func (s *Store) objectKey(key string) (string, error) {
	if owner, digest, ok := staging.Parse(key); ok {
		return path.Join(s.prefix, "staging", owner, digest), nil
	}
	if !blobverify.IsContentKey(key) {
		return "", fmt.Errorf("s3blob: %w", blobverify.ErrNotContentKey)
	}
	return path.Join(s.prefix, key[0:2], key[2:4], key), nil
}

// List lists the objects under the store's prefix (blobverify.Lister).
func (s *Store) List(ctx context.Context, each func(blobverify.File) error) error {
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
		Prefix: aws.String(s.prefix + "/"),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("s3blob: list: %w", err)
		}
		for _, object := range page.Contents {
			name := aws.ToString(object.Key)
			err := each(blobverify.File{
				Name:   name,
				Key:    s.keyOf(name),
				Size:   aws.ToInt64(object.Size),
				Stored: aws.ToTime(object.LastModified),
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// keyOf is the key that objectKey maps to name, or "" when no key has this name.
func (s *Store) keyOf(name string) string {
	for _, key := range []string{path.Base(name), strings.TrimPrefix(name, s.prefix+"/")} {
		if object, err := s.objectKey(key); err == nil && object == name {
			return key
		}
	}
	return ""
}

// Upload stores binary content and returns a content-addressed BlobRef, or
// one for opts.Key when it is a staging key whose digest is the content's
// SHA-256. If a blob with the same key already exists, the existing ref is
// returned without re-uploading.
func (s *Store) Upload(ctx context.Context, data []byte, opts storage.UploadOptions) (*storage.BlobRef, error) {
	hash := sha256.Sum256(data)
	key := hex.EncodeToString(hash[:])
	if opts.Key != "" {
		_, digest, ok := staging.Parse(opts.Key)
		if !ok || digest != key {
			return nil, fmt.Errorf("s3blob: %w", blobverify.ErrNotContentKey)
		}
		key = opts.Key
	}
	objKey, err := s.objectKey(key)
	if err != nil {
		return nil, err
	}

	exists, err := s.Exists(ctx, key)
	if err != nil {
		return nil, err
	}
	if exists {
		return &storage.BlobRef{Key: key, Size: int64(len(data)), ContentType: opts.ContentType}, nil
	}

	in := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(objKey),
		Body:          bytes.NewReader(data),
		ContentLength: aws.Int64(int64(len(data))),
	}
	if opts.ContentType != "" {
		in.ContentType = aws.String(opts.ContentType)
	}
	if _, err := s.client.PutObject(ctx, in); err != nil {
		return nil, fmt.Errorf("s3blob: put object: %w", err)
	}

	return &storage.BlobRef{Key: key, Size: int64(len(data)), ContentType: opts.ContentType}, nil
}

// Download retrieves binary content by storage key. The caller must close the
// returned reader.
func (s *Store) Download(ctx context.Context, key string) (io.ReadCloser, error) {
	objKey, err := s.objectKey(key)
	if err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objKey),
	})
	if err != nil {
		if isNotFound(err) {
			return nil, storage.ErrBlobNotFound
		}
		return nil, fmt.Errorf("s3blob: get object: %w", err)
	}
	return out.Body, nil
}

// GenerateUploadURL returns a pre-signed PUT URL for direct client upload.
func (s *Store) GenerateUploadURL(ctx context.Context, key string, opts storage.SignOptions) (string, error) {
	objKey, err := s.objectKey(key)
	if err != nil {
		return "", err
	}
	req, err := s.presignClient.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objKey),
	}, s3.WithPresignExpires(signExpiry(opts)))
	if err != nil {
		return "", fmt.Errorf("s3blob: presign put: %w", err)
	}
	return req.URL, nil
}

// GenerateChecksumUploadURL returns a pre-signed PUT URL that the object store
// accepts only for bytes whose SHA-256 is the digest the key names, with the
// headers the client must send beside it. The key must be a SHA-256 hex
// digest or a staging key.
func (s *Store) GenerateChecksumUploadURL(ctx context.Context, key string, opts storage.SignOptions) (string, map[string]string, error) {
	objKey, err := s.objectKey(key)
	if err != nil {
		return "", nil, err
	}
	digest, _ := staging.Digest(key)
	sum, err := hex.DecodeString(digest)
	if err != nil || len(sum) != sha256.Size {
		return "", nil, fmt.Errorf("s3blob: %q is not a sha256 digest", key)
	}
	req, err := s.presignClient.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:         aws.String(s.bucket),
		Key:            aws.String(objKey),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum)),
	}, s3.WithPresignExpires(signExpiry(opts)))
	if err != nil {
		return "", nil, fmt.Errorf("s3blob: presign put: %w", err)
	}
	headers := map[string]string{}
	for name, values := range req.SignedHeader {
		if strings.EqualFold(name, "Host") || len(values) == 0 {
			continue
		}
		headers[name] = values[0]
	}
	return req.URL, headers, nil
}

var (
	_ blobverify.ChecksumUploader = (*Store)(nil)
	_ blobverify.TaggedStore      = (*Store)(nil)
)

// DownloadTagged retrieves a blob with the ETag of the object read, so a
// caller that finds the bytes wrong can delete exactly that object.
func (s *Store) DownloadTagged(ctx context.Context, key string) (io.ReadCloser, string, error) {
	objKey, err := s.objectKey(key)
	if err != nil {
		return nil, "", err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objKey),
	})
	if err != nil {
		if isNotFound(err) {
			return nil, "", storage.ErrBlobNotFound
		}
		return nil, "", fmt.Errorf("s3blob: get object: %w", err)
	}
	return out.Body, aws.ToString(out.ETag), nil
}

// DeleteTagged removes the blob only while it is still the object with etag.
// When another write has replaced it since, the store refuses the delete and
// DeleteTagged returns blobverify.ErrBlobChanged. A missing key is not an error.
func (s *Store) DeleteTagged(ctx context.Context, key, etag string) error {
	objKey, err := s.objectKey(key)
	if err != nil {
		return err
	}
	if etag == "" {
		return blobverify.ErrBlobChanged
	}
	_, err = s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:  aws.String(s.bucket),
		Key:     aws.String(objKey),
		IfMatch: aws.String(etag),
	})
	if err == nil || isNotFound(err) {
		return nil
	}
	if apiErr, ok := errors.AsType[smithy.APIError](err); ok && apiErr.ErrorCode() == "PreconditionFailed" {
		return blobverify.ErrBlobChanged
	}
	return fmt.Errorf("s3blob: delete object: %w", err)
}

// GenerateDownloadURL returns a pre-signed GET URL for direct client download.
func (s *Store) GenerateDownloadURL(ctx context.Context, key string, opts storage.SignOptions) (string, error) {
	objKey, err := s.objectKey(key)
	if err != nil {
		return "", err
	}
	req, err := s.presignClient.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objKey),
	}, s3.WithPresignExpires(signExpiry(opts)))
	if err != nil {
		return "", fmt.Errorf("s3blob: presign get: %w", err)
	}
	return req.URL, nil
}

// Delete removes a blob by storage key. Deleting a missing key is not an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	objKey, err := s.objectKey(key)
	if err != nil {
		return err
	}
	_, err = s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objKey),
	})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("s3blob: delete object: %w", err)
	}
	return nil
}

// Exists reports whether a blob with the given key exists.
func (s *Store) Exists(ctx context.Context, key string) (bool, error) {
	objKey, err := s.objectKey(key)
	if err != nil {
		return false, err
	}
	_, err = s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objKey),
	})
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("s3blob: head object: %w", err)
	}
	return true, nil
}

func signExpiry(opts storage.SignOptions) time.Duration {
	if opts.ExpiresIn <= 0 {
		return time.Hour
	}
	return opts.ExpiresIn
}

// isNotFound reports whether an S3 error means the object (or bucket key) was
// absent. HeadObject surfaces a bare *types.NotFound; GetObject a *types.NoSuchKey;
// some S3-compatible servers only set the smithy API error code.
func isNotFound(err error) bool {
	var nsk *s3types.NoSuchKey
	var nf *s3types.NotFound
	if errors.As(err, &nsk) || errors.As(err, &nf) {
		return true
	}
	if apiErr, ok := errors.AsType[smithy.APIError](err); ok {
		switch apiErr.ErrorCode() {
		case "NoSuchKey", "NotFound", "404":
			return true
		}
	}
	return false
}

// Store is a plain BlobStore, not a ChunkedBlobStore: the sync push path uploads
// each ≤2 MiB chunk as its own content-addressed object (S3 multipart requires
// ≥5 MiB parts, so per-chunk multipart is not applicable), and the only
// ChunkedBlobStore method the server actually calls, GenerateChunkUploadURLs, is
// tied to a per-chunk-hash "direct" transport that is a separate follow-up.
var _ storage.BlobStore = (*Store)(nil)

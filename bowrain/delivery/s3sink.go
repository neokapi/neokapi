package delivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// Environment a server reads its delivery bucket from.
const (
	// EnvBucket names the delivery bucket: the CDN's origin bucket.
	EnvBucket = "CONTENT_DELIVERY_BUCKET"
	// EnvDistribution names the CloudFront distribution in front of it, whose
	// cache a moved pointer is invalidated in. Empty invalidates nothing.
	EnvDistribution = "CONTENT_DELIVERY_DISTRIBUTION_ID"
	// EnvEndpoint names an S3-compatible endpoint other than AWS, for a local
	// stack; addressing is then path-style.
	EnvEndpoint = "CONTENT_DELIVERY_S3_ENDPOINT"
	// EnvBaseURL is the public base the bucket is served under, for example
	// https://cdn.example.com, reported with each publication.
	EnvBaseURL = "CONTENT_DELIVERY_BASE_URL"
)

// Configured reports whether the environment names a delivery bucket.
func Configured() bool { return os.Getenv(EnvBucket) != "" }

// S3Sink writes to an S3 bucket and invalidates a CloudFront distribution.
type S3Sink struct {
	client       *s3.Client
	cf           *cloudfront.Client
	bucket       string
	distribution string
}

// NewS3SinkFromEnv returns the sink the environment names. Credentials come
// from the default AWS chain: the task role in production.
func NewS3SinkFromEnv(ctx context.Context) (*S3Sink, error) {
	bucket := os.Getenv(EnvBucket)
	if bucket == "" {
		return nil, fmt.Errorf("delivery: %s is not set", EnvBucket)
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("delivery: load aws config: %w", err)
	}
	endpoint := os.Getenv(EnvEndpoint)
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
		}
	})
	sink := &S3Sink{client: client, bucket: bucket, distribution: os.Getenv(EnvDistribution)}
	if sink.distribution != "" {
		sink.cf = cloudfront.NewFromConfig(cfg)
	}
	return sink, nil
}

// Exists reports whether key is written.
func (s *S3Sink) Exists(ctx context.Context, key string) (bool, error) {
	_, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		if notFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Get reads key, or returns nil when it is not written.
func (s *S3Sink) Get(ctx context.Context, key string) ([]byte, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		if notFound(err) {
			return nil, nil
		}
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(io.LimitReader(out.Body, 32<<20))
}

// Put writes body at key.
func (s *S3Sink) Put(ctx context.Context, key string, body []byte, contentType, cacheControl string) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))),
		ContentType:   aws.String(contentType),
		CacheControl:  aws.String(cacheControl),
	})
	return err
}

// List returns up to limit keys under prefix, in key order.
func (s *S3Sink) List(ctx context.Context, prefix string, limit int) ([]string, error) {
	out, err := s.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.bucket),
		Prefix:  aws.String(prefix),
		MaxKeys: aws.Int32(int32(min(limit, 1000))),
	})
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(out.Contents))
	for _, o := range out.Contents {
		keys = append(keys, aws.ToString(o.Key))
	}
	return keys, nil
}

// Delete removes keys, up to a thousand at a time. In a versioned bucket each
// delete leaves a delete marker, which the CDN serves as missing.
func (s *S3Sink) Delete(ctx context.Context, keys []string) error {
	for batch := range slices.Chunk(keys, 1000) {
		ids := make([]s3types.ObjectIdentifier, len(batch))
		for i, k := range batch {
			ids[i] = s3types.ObjectIdentifier{Key: aws.String(k)}
		}
		out, err := s.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(s.bucket),
			Delete: &s3types.Delete{Objects: ids, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return err
		}
		if len(out.Errors) > 0 {
			e := out.Errors[0]
			return fmt.Errorf("delete %s: %s: %s (and %d more)", aws.ToString(e.Key), aws.ToString(e.Code), aws.ToString(e.Message), len(out.Errors)-1)
		}
	}
	return nil
}

// Invalidate drops paths from the distribution's caches. With no
// distribution configured it does nothing.
func (s *S3Sink) Invalidate(ctx context.Context, paths []string) error {
	if s.cf == nil || len(paths) == 0 {
		return nil
	}
	_, err := s.cf.CreateInvalidation(ctx, &cloudfront.CreateInvalidationInput{
		DistributionId: aws.String(s.distribution),
		InvalidationBatch: &cftypes.InvalidationBatch{
			CallerReference: aws.String(strconv.FormatInt(time.Now().UnixNano(), 10)),
			Paths:           &cftypes.Paths{Quantity: aws.Int32(int32(len(paths))), Items: paths},
		},
	})
	return err
}

func notFound(err error) bool {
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

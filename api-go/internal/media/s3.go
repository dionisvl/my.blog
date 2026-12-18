package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// S3Config describes an S3-compatible service. The endpoint is optional: empty means AWS. It is injected, so tests can
// point it at a local MinIO. Credentials are never printed by this package.
type S3Config struct {
	Endpoint      string
	Region        string
	PublicBucket  string
	PrivateBucket string
	AccessKey     string
	SecretKey     string
	PathStyle     bool
}

// S3Store keeps public and private objects in two buckets, so a public bucket policy cannot expose originals.
type S3Store struct {
	client        *s3.Client
	publicBucket  string
	privateBucket string
}

var immutableRe = regexp.MustCompile(`_[0-9a-f]{16}\.webp$`)

// NewS3Store validates the configuration and creates the client. It makes no network call.
func NewS3Store(cfg S3Config) (*S3Store, error) {
	switch {
	case cfg.Region == "":
		return nil, errors.New("media: S3 region is required")
	case cfg.PublicBucket == "" || cfg.PrivateBucket == "":
		return nil, errors.New("media: S3 public and private buckets are required")
	case cfg.PublicBucket == cfg.PrivateBucket:
		return nil, errors.New("media: S3 public and private buckets must differ")
	case cfg.AccessKey == "" || cfg.SecretKey == "":
		return nil, errors.New("media: S3 access key and secret are required")
	}
	opts := s3.Options{
		Region:       cfg.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		UsePathStyle: cfg.PathStyle,
	}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("media: S3 endpoint must be an http(s) URL")
		}
		opts.BaseEndpoint = aws.String(cfg.Endpoint)
	}
	return &S3Store{client: s3.New(opts), publicBucket: cfg.PublicBucket, privateBucket: cfg.PrivateBucket}, nil
}

func (s *S3Store) bucket(v Visibility) string {
	if v == Public {
		return s.publicBucket
	}
	return s.privateBucket
}

// Put uploads one object. Public WebP names carry a random suffix, so they are never overwritten in practice; hashed
// names get the immutable cache policy the PHP driver set.
func (s *S3Store) Put(ctx context.Context, v Visibility, key string, data []byte, contentType string) error {
	if err := validKey(key); err != nil {
		return err
	}
	in := &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket(v)),
		Key:         aws.String(key),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
	}
	if v == Public && immutableRe.MatchString(key) {
		in.CacheControl = aws.String("public, max-age=31536000, immutable")
	}
	if _, err := s.client.PutObject(ctx, in); err != nil {
		return fmt.Errorf("media: S3 put: %w", err)
	}
	return nil
}

// Get downloads one object. ErrNotFound when it is absent.
func (s *S3Store) Get(ctx context.Context, v Visibility, key string) ([]byte, error) {
	if err := validKey(key); err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket(v)), Key: aws.String(key)})
	if err != nil {
		if isNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("media: S3 get: %w", err)
	}
	defer func() { _ = out.Body.Close() }()
	return io.ReadAll(out.Body)
}

// Delete removes one object. Deleting a missing object is not an error.
func (s *S3Store) Delete(ctx context.Context, v Visibility, key string) error {
	if err := validKey(key); err != nil {
		return err
	}
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket(v)), Key: aws.String(key)})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("media: S3 delete: %w", err)
	}
	return nil
}

// isNotFound recognises the errors S3 services use for a missing key.
func isNotFound(err error) bool {
	var nsk *types.NoSuchKey
	var nf *types.NotFound
	return errors.As(err, &nsk) || errors.As(err, &nf)
}

package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3StoreOnAnS3CompatibleServer runs only when MEDIA_TEST_S3_ENDPOINT is set, for example a local MinIO:
//
//	MEDIA_TEST_S3_ENDPOINT=http://127.0.0.1:9000 MEDIA_TEST_S3_KEY=... MEDIA_TEST_S3_SECRET=... \
//	    go test -run S3 -v ./internal/media/
//
// Buckets get random names and are removed afterwards. The region defaults to us-east-1, which needs no location
// constraint on CreateBucket.
func TestS3StoreOnAnS3CompatibleServer(t *testing.T) {
	endpoint := os.Getenv("MEDIA_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("MEDIA_TEST_S3_ENDPOINT is not set: the S3 integration test is opt-in")
	}
	region := os.Getenv("MEDIA_TEST_S3_REGION")
	if region == "" {
		region = "us-east-1"
	}
	suffix := make([]byte, 6)
	_, err := rand.Read(suffix)
	require.NoError(t, err)
	cfg := S3Config{
		Endpoint:      endpoint,
		Region:        region,
		PublicBucket:  "media-pub-" + hex.EncodeToString(suffix),
		PrivateBucket: "media-priv-" + hex.EncodeToString(suffix),
		AccessKey:     os.Getenv("MEDIA_TEST_S3_KEY"),
		SecretKey:     os.Getenv("MEDIA_TEST_S3_SECRET"),
		PathStyle:     true,
	}
	store, err := NewS3Store(cfg)
	require.NoError(t, err)
	ctx := context.Background()

	for _, bucket := range []string{cfg.PublicBucket, cfg.PrivateBucket} {
		_, err := store.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		for _, bucket := range []string{cfg.PublicBucket, cfg.PrivateBucket} {
			list, err := store.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
			if err == nil {
				for _, o := range list.Contents {
					_, _ = store.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: o.Key})
				}
			}
			_, _ = store.client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
		}
	})

	svc, err := NewService(store, "https://cdn.example.test/media", 1)
	require.NoError(t, err)
	p, err := svc.Prepare(ctx, TargetPost, pngFixture(t, 32, 24))
	require.NoError(t, err)
	require.NoError(t, svc.Put(ctx, Private, p.OriginalKey, p.Original, p.OriginalType))
	require.NoError(t, svc.Put(ctx, Public, p.Key, p.WebP, "image/webp"))

	// With credentials the original reads back from the private bucket, and it is not in the public one.
	original, err := svc.Get(ctx, Private, p.OriginalKey)
	require.NoError(t, err)
	assert.Equal(t, p.Original, original)
	_, err = svc.Get(ctx, Public, p.OriginalKey)
	assert.ErrorIs(t, err, ErrNotFound)

	// Anonymous reads of the private bucket are denied: a plain GET of the original is not 200 and returns no bytes.
	anon, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(endpoint, "/")+"/"+cfg.PrivateBucket+"/"+p.OriginalKey, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(anon)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.NotEqual(t, http.StatusOK, resp.StatusCode, "an anonymous GET of a private original must not succeed")
	assert.False(t, bytes.Contains(body, p.Original[:64]), "no original bytes are returned anonymously")

	// The public WebP has the immutable cache policy.
	head, err := store.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(cfg.PublicBucket), Key: aws.String(p.Key)})
	require.NoError(t, err)
	assert.Equal(t, "public, max-age=31536000, immutable", aws.ToString(head.CacheControl))
	assert.Equal(t, "https://cdn.example.test/media/uploads/"+p.Name, svc.URL(p.Key))

	require.NoError(t, svc.Delete(ctx, Public, p.Key))
	_, err = svc.Get(ctx, Public, p.Key)
	assert.ErrorIs(t, err, ErrNotFound)
}

package media

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/gen2brain/webp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var nameShape = regexp.MustCompile(`^2026-03-04_05-06-07_[0-9a-f]{16}\.webp$`)

// testDirs are the temporary public and private directories of a test store.
type testDirs struct {
	public  string
	private string
}

// newTestService builds a service over a local store with a fixed clock.
func newTestService(t *testing.T, concurrency int) (*Service, testDirs) {
	t.Helper()
	dirs := testDirs{public: filepath.Join(t.TempDir(), "public"), private: filepath.Join(t.TempDir(), "private")}
	store, err := NewLocalStore(dirs.public, dirs.private)
	require.NoError(t, err)
	svc, err := NewService(store, "/storage", concurrency)
	require.NoError(t, err)
	svc.now = func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) }
	return svc, dirs
}

func TestPrepareReencodesToWebPAndNamesEverything(t *testing.T) {
	svc, _ := newTestService(t, 1)
	original := pngFixture(t, 40, 30)

	p, err := svc.Prepare(context.Background(), TargetPost, original)
	require.NoError(t, err)

	assert.Regexp(t, nameShape, p.Name)
	assert.Equal(t, "uploads/"+p.Name, p.Key)
	assert.Regexp(t, regexp.MustCompile(`^originals/uploads/[0-9a-f]{64}\.png$`), p.OriginalKey)
	assert.Equal(t, "image/png", p.OriginalType)
	assert.Equal(t, original, p.Original, "the original is kept byte for byte")

	decoded, err := webp.Decode(bytes.NewReader(p.WebP))
	require.NoError(t, err)
	assert.Equal(t, 40, decoded.Bounds().Dx())
	assert.Equal(t, 30, decoded.Bounds().Dy())
}

// Two uploads of the same picture get different public names, but the same original key, because the original is
// named by its content. Nothing may depend on the public name being shared.
func TestPrepareGivesEveryUploadItsOwnPublicName(t *testing.T) {
	svc, _ := newTestService(t, 1)
	data := pngFixture(t, 40, 30)
	a, err := svc.Prepare(context.Background(), TargetPost, data)
	require.NoError(t, err)
	b, err := svc.Prepare(context.Background(), TargetPost, data)
	require.NoError(t, err)

	assert.NotEqual(t, a.Name, b.Name, "public names are unique per upload")
	assert.Equal(t, a.OriginalKey, b.OriginalKey, "originals are named by their content")
}

func TestPrepareUsesTheTargetPrefixesOfThePHPDriver(t *testing.T) {
	svc, _ := newTestService(t, 1)
	p, err := svc.Prepare(context.Background(), TargetPortfolio, pngFixture(t, 16, 16))
	require.NoError(t, err)
	assert.Regexp(t, `^uploads/portfolio/2026-03-04_05-06-07_[0-9a-f]{16}\.webp$`, p.Key)
	assert.Regexp(t, `^originals/uploads/portfolio/[0-9a-f]{64}\.png$`, p.OriginalKey)
}

func TestPrepareAcceptsStaticAVIFAndReencodesIt(t *testing.T) {
	svc, _ := newTestService(t, 1)
	p, err := svc.Prepare(context.Background(), TargetPost, avifFixture(t, 40, 30))
	require.NoError(t, err)
	assert.Equal(t, "image/avif", p.OriginalType)
	assert.Regexp(t, `^originals/uploads/[0-9a-f]{64}\.avif$`, p.OriginalKey)

	decoded, err := webp.Decode(bytes.NewReader(p.WebP))
	require.NoError(t, err)
	assert.Equal(t, 40, decoded.Bounds().Dx())
	assert.Equal(t, 30, decoded.Bounds().Dy())
}

func TestPrepareRejectsBeforeTakingASlot(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want Reason
	}{
		{"empty", nil, ReasonEmpty},
		{"one byte over the file limit", make([]byte, MaxFileBytes+1), ReasonTooLarge},
		{"animated gif", gifFixture(t, 2), ReasonAnimated},
		{"avif sequence", avifSequenceFixture(t), ReasonAnimated},
		{"oversized dimensions", pngHeaderFixture(MaxSide+1, 1), ReasonDimensions},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newTestService(t, 1)
			svc.slots <- struct{}{} // the only slot is taken: a rejection must not wait for it
			defer func() { <-svc.slots }()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			_, err := svc.Prepare(ctx, TargetPost, tc.data)
			assert.Equal(t, tc.want, reasonOf(err))
		})
	}
}

func TestPrepareReturnsBusyWhenNoSlotFreesUp(t *testing.T) {
	svc, _ := newTestService(t, 1)
	svc.slots <- struct{}{}
	defer func() { <-svc.slots }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := svc.Prepare(ctx, TargetPost, pngFixture(t, 40, 30))
	assert.ErrorIs(t, err, ErrBusy)
}

func TestPrepareReleasesItsSlot(t *testing.T) {
	svc, _ := newTestService(t, 1)
	for i := 0; i < 3; i++ {
		_, err := svc.Prepare(context.Background(), TargetPost, pngFixture(t, 16, 16))
		require.NoError(t, err)
	}
}

func TestPrepareRefusesPayloadThatOnlyLooksLikeAnImage(t *testing.T) {
	svc, _ := newTestService(t, 1)
	// A valid header followed by no pixel data: the header passes, the decoder fails, and the caller gets invalid.
	_, err := svc.Prepare(context.Background(), TargetPost, pngHeaderFixture(16, 16))
	assert.Equal(t, ReasonInvalid, reasonOf(err))
}

func TestServiceRejectsUnsafeBaseURLs(t *testing.T) {
	store, err := NewLocalStore(filepath.Join(t.TempDir(), "pub"), filepath.Join(t.TempDir(), "priv"))
	require.NoError(t, err)
	for _, base := range []string{"", "storage", "//evil.example/x", "http://cdn.example.com", "https://"} {
		_, err := NewService(store, base, 1)
		assert.Error(t, err, base)
	}
	_, err = NewService(store, "/storage", 0)
	assert.Error(t, err)
}

func TestServiceURLEscapesEachSegment(t *testing.T) {
	svc, _ := newTestService(t, 1)
	assert.Equal(t, "/storage/uploads/a%20b.webp", svc.URL("uploads/a b.webp"))
	assert.Equal(t, "/storage/uploads/x.webp", svc.URL(TargetPost.Key("x.webp")))
}

func TestRemoveImageDeletesOnlyCanonicalNames(t *testing.T) {
	svc, _ := newTestService(t, 1)
	ctx := context.Background()
	keep := TargetPost.Key("keep.webp")
	ok := TargetPost.Key("ok_0123456789abcdef.webp")
	require.NoError(t, svc.Put(ctx, Public, keep, []byte("x"), "image/webp"))
	require.NoError(t, svc.Put(ctx, Public, ok, []byte("x"), "image/webp"))

	require.NoError(t, svc.RemoveImage(ctx, TargetPost, "../keep.webp"), "traversal names are ignored")
	require.NoError(t, svc.RemoveImage(ctx, TargetPost, "a b.webp"), "legacy names with spaces are ignored")
	_, err := svc.Get(ctx, Public, keep)
	require.NoError(t, err)

	require.NoError(t, svc.RemoveImage(ctx, TargetPost, "ok_0123456789abcdef.webp"))
	_, err = svc.Get(ctx, Public, ok)
	assert.ErrorIs(t, err, ErrNotFound)
}

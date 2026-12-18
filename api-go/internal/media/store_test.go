package media

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalStoreRefusesNestedOrEqualRoots(t *testing.T) {
	base := t.TempDir()
	pub := filepath.Join(base, "public")
	priv := filepath.Join(base, "private")
	require.NoError(t, os.MkdirAll(pub, 0o755))
	require.NoError(t, os.MkdirAll(priv, 0o755))

	_, err := NewLocalStore(base, base)
	assert.Error(t, err, "equal roots")
	_, err = NewLocalStore(base, filepath.Join(base, "private"))
	assert.Error(t, err, "private inside the public root")
	_, err = NewLocalStore(filepath.Join(base, "public"), base)
	assert.Error(t, err, "public inside the private root")

	// Disjoint after symlinks are resolved: a link inside the public root that points at a directory inside it.
	inner := filepath.Join(pub, "inner")
	require.NoError(t, os.MkdirAll(inner, 0o755))
	require.NoError(t, os.Symlink(inner, filepath.Join(pub, "link")))
	_, err = NewLocalStore(pub, filepath.Join(pub, "link"))
	assert.Error(t, err, "a link that resolves inside the public root is nested")

	// A public path that is a link to the private directory: equal after resolution.
	alias := filepath.Join(base, "alias")
	require.NoError(t, os.Symlink(priv, alias))
	_, err = NewLocalStore(alias, priv)
	assert.Error(t, err, "a link that resolves to the private root is the same directory")

	_, err = NewLocalStore(pub, priv)
	assert.NoError(t, err)
}

// A symlink inside the public root that points out of it must not let a write leave the root.
func TestSymlinkCannotLeadOutOfTheRoot(t *testing.T) {
	svc, dirs := newTestService(t, 1)
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(dirs.public, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(dirs.public, "uploads")))

	err := svc.Put(context.Background(), Public, TargetPost.Key("escape.webp"), []byte("x"), "image/webp")
	assert.Error(t, err, "the write is refused")
	assert.Empty(t, listFiles(t, outside), "nothing was written outside the root")
}

// Private originals must never land under the public root: after an upload the public tree holds only the WebP.
func TestPrivateObjectsAreNotReachableThroughThePublicRoot(t *testing.T) {
	svc, dirs := newTestService(t, 1)
	ctx := context.Background()
	p, err := svc.Prepare(ctx, TargetPost, pngFixture(t, 16, 16))
	require.NoError(t, err)

	require.NoError(t, svc.Put(ctx, Private, p.OriginalKey, p.Original, p.OriginalType))
	require.NoError(t, svc.Put(ctx, Public, p.Key, p.WebP, "image/webp"))

	publicFiles := listFiles(t, dirs.public)
	assert.Equal(t, []string{p.Key}, publicFiles, "the public tree holds the WebP and nothing else")
	for _, f := range publicFiles {
		assert.NotContains(t, f, "originals")
	}
	_, err = svc.Get(ctx, Public, p.OriginalKey)
	assert.ErrorIs(t, err, ErrNotFound, "a private key does not exist in the public area")

	original, err := svc.Get(ctx, Private, p.OriginalKey)
	require.NoError(t, err)
	assert.Equal(t, p.Original, original)
}

func TestLocalStorePermissionsAndAtomicWrites(t *testing.T) {
	svc, dirs := newTestService(t, 1)
	ctx := context.Background()
	require.NoError(t, svc.Put(ctx, Public, "uploads/a.webp", []byte("pub"), "image/webp"))
	require.NoError(t, svc.Put(ctx, Private, "originals/uploads/b.png", []byte("priv"), "image/png"))

	pubInfo, err := os.Stat(filepath.Join(dirs.public, "uploads", "a.webp"))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o644), pubInfo.Mode().Perm())

	privInfo, err := os.Stat(filepath.Join(dirs.private, "originals", "uploads", "b.png"))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o640), privInfo.Mode().Perm())

	for _, f := range listFiles(t, dirs.public) {
		assert.False(t, strings.HasSuffix(f, ".tmp"), "no temporary files remain")
	}
}

func TestLocalStoreGetAndDelete(t *testing.T) {
	svc, _ := newTestService(t, 1)
	ctx := context.Background()
	key := TargetPost.Key("x_0123456789abcdef.webp")

	_, err := svc.Get(ctx, Public, key)
	assert.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, svc.Put(ctx, Public, key, []byte("one"), "image/webp"))
	data, err := svc.Get(ctx, Public, key)
	require.NoError(t, err)
	assert.Equal(t, "one", string(data))

	require.NoError(t, svc.Delete(ctx, Public, key))
	require.NoError(t, svc.Delete(ctx, Public, key), "deleting twice is not an error")
	_, err = svc.Get(ctx, Public, key)
	assert.ErrorIs(t, err, ErrNotFound)
}

// Several uploads run in parallel, and one of them is rolled back. Only its own file goes: unique names mean no other
// request's file is ever the one removed.
func TestRollbackOfOneUploadKeepsTheOthers(t *testing.T) {
	svc, dirs := newTestService(t, 1)
	ctx := context.Background()
	const uploads = 8
	keys := make([]string, uploads)
	picture := pngFixture(t, 16, 16) // the same bytes for every upload: only the public names may differ
	var wg sync.WaitGroup
	for i := 0; i < uploads; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := svc.Prepare(ctx, TargetPost, picture)
			if err != nil {
				t.Error(err)
				return
			}
			if err := svc.Put(ctx, Public, p.Key, p.WebP, "image/webp"); err != nil {
				t.Error(err)
				return
			}
			keys[i] = p.Key
		}(i)
	}
	wg.Wait()

	require.NoError(t, svc.Delete(ctx, Public, keys[0]), "the rolled-back upload removes its own file")
	left := listFiles(t, dirs.public)
	assert.Len(t, left, uploads-1)
	for _, k := range keys[1:] {
		assert.Contains(t, left, k)
	}
}

func TestKeysThatEscapeTheRootAreRefused(t *testing.T) {
	svc, _ := newTestService(t, 1)
	ctx := context.Background()
	for _, key := range []string{"", "../escape.webp", "uploads/../../x", "uploads//x", "uploads/", "/abs", "uploads/a b.webp", "uploads/é.webp"} {
		err := svc.Put(ctx, Public, key, []byte("x"), "image/webp")
		assert.ErrorIs(t, err, ErrInvalidKey, key)
		_, err = svc.Get(ctx, Public, key)
		assert.ErrorIs(t, err, ErrInvalidKey, key)
	}
}

func TestCanceledContextStopsLocalWrites(t *testing.T) {
	svc, dirs := newTestService(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := svc.Put(ctx, Public, "uploads/c.webp", []byte("x"), "image/webp")
	assert.True(t, errors.Is(err, context.Canceled))
	assert.Empty(t, listFiles(t, dirs.public))
}

// listFiles returns the relative paths of regular files under root. A missing root is empty.
func listFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	require.NoError(t, err)
	return out
}

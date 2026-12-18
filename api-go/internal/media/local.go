package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// LocalStore keeps public and private files under two roots opened with os.Root. Every operation stays inside its
// root: a symlink that points out of it is an error, not a way out. The roots are checked after symlinks are resolved,
// so no name, link or relative path can make one contain the other.
type LocalStore struct {
	public  *os.Root
	private *os.Root
}

// NewLocalStore creates both directories if needed and opens them as roots.
func NewLocalStore(publicDir, privateDir string) (*LocalStore, error) {
	pubPath, err := resolveDir(publicDir)
	if err != nil {
		return nil, fmt.Errorf("media: public directory: %w", err)
	}
	privPath, err := resolveDir(privateDir)
	if err != nil {
		return nil, fmt.Errorf("media: private directory: %w", err)
	}
	if pubPath == privPath || within(privPath, pubPath) || within(pubPath, privPath) {
		return nil, errors.New("media: public and private directories must not be the same or nested")
	}
	pub, err := os.OpenRoot(pubPath)
	if err != nil {
		return nil, fmt.Errorf("media: open public directory: %w", err)
	}
	priv, err := os.OpenRoot(privPath)
	if err != nil {
		_ = pub.Close()
		return nil, fmt.Errorf("media: open private directory: %w", err)
	}
	return &LocalStore{public: pub, private: priv}, nil
}

// resolveDir creates the directory and returns its absolute path with every symlink resolved.
func resolveDir(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return filepath.Abs(real)
}

// within reports whether p lies strictly inside dir.
func within(p, dir string) bool {
	return strings.HasPrefix(p, dir+string(filepath.Separator))
}

func (l *LocalStore) root(v Visibility) *os.Root {
	if v == Public {
		return l.public
	}
	return l.private
}

// Put writes to a random temporary file in the key's directory and renames it into place, so readers see whole
// files only. Missing directories are created one segment at a time, inside the root.
func (l *LocalStore) Put(ctx context.Context, v Visibility, key string, data []byte, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validKey(key); err != nil {
		return err
	}
	root := l.root(v)
	dir := path.Dir(key)
	if dir != "." {
		if err := mkdirAll(root, dir); err != nil {
			return fmt.Errorf("media: create directory: %w", err)
		}
	}
	tmp := path.Join(dir, ".upload-"+randomHex(8)+".tmp")
	f, err := root.Create(tmp)
	if err != nil {
		return fmt.Errorf("media: create: %w", err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("media: write: %w", err)
	}
	mode := fs.FileMode(0o640)
	if v == Public {
		mode = 0o644
	}
	if err := root.Chmod(tmp, mode); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("media: chmod: %w", err)
	}
	if err := root.Rename(tmp, key); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("media: publish: %w", err)
	}
	return nil
}

// mkdirAll creates each segment of dir inside the root. An existing entry is accepted; the later file operations still
// stay inside the root, whatever the entry points to.
func mkdirAll(root *os.Root, dir string) error {
	cur := ""
	for _, seg := range strings.Split(dir, "/") {
		if cur == "" {
			cur = seg
		} else {
			cur += "/" + seg
		}
		if err := root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// Get reads one file. ErrNotFound when it is absent.
func (l *LocalStore) Get(ctx context.Context, v Visibility, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validKey(key); err != nil {
		return nil, err
	}
	f, err := l.root(v).Open(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// Delete removes one file. A missing file is not an error.
func (l *LocalStore) Delete(ctx context.Context, v Visibility, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validKey(key); err != nil {
		return err
	}
	if err := l.root(v).Remove(key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Package media stores entity images. An upload is checked from its header, re-encoded to WebP, and kept in two areas:
// the public WebP under the target's prefix, and the untouched original under originals/ in the private area, which is
// never served and never deleted.
//
// The package does no database work. The caller decides when a new public object becomes visible and when an old one
// may go.
package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Limits. Side and pixel limits are checked from the header, before any pixel is decoded.
const (
	MaxFileBytes = 5 << 20 // the uploaded file, as the PHP FileValidator allowed
	MaxSide      = 4000
	MaxPixels    = 8_000_000
	WebPQuality  = 80
	// DefaultConcurrency is the number of decodes and encodes at once. One until memory is measured on the target.
	DefaultConcurrency = 1
)

// ErrBusy means no preparation slot freed up before the request ended.
var ErrBusy = errors.New("media: busy")

// ErrNotFound means an object is absent.
var ErrNotFound = errors.New("media: object not found")

// ErrInvalidKey means a key is not a safe relative path.
var ErrInvalidKey = errors.New("media: invalid key")

// Visibility selects the public or the private area. Private objects are never reachable through a public key.
type Visibility int

const (
	Public Visibility = iota
	Private
)

// Target is the area of one entity's images. The values are the PHP MediaTarget values, so keys and names match the
// files already stored.
type Target string

const (
	TargetPost      Target = "uploads"
	TargetPortfolio Target = "uploads/portfolio"
)

// Key is the public key of a file name in this target.
func (t Target) Key(name string) string {
	return string(t) + "/" + name
}

// Store is the storage port. Keys are relative paths such as "uploads/2026-01-02_03-04-05_0123456789abcdef.webp".
// Implementations check keys themselves. Put overwrites; Delete of a missing key is not an error.
type Store interface {
	Put(ctx context.Context, v Visibility, key string, data []byte, contentType string) error
	Get(ctx context.Context, v Visibility, key string) ([]byte, error)
	Delete(ctx context.Context, v Visibility, key string) error
}

// Service prepares uploads and serves the store.
type Service struct {
	Store
	baseURL string
	origin  string
	slots   chan struct{}
	now     func() time.Time
}

// NewService wraps a store. baseURL is the public prefix of media URLs: a site path such as "/storage", or https://.
func NewService(store Store, baseURL string, concurrency int) (*Service, error) {
	if store == nil {
		return nil, errors.New("media: store is required")
	}
	if concurrency < 1 {
		return nil, errors.New("media: concurrency must be at least 1")
	}
	base := strings.TrimRight(baseURL, "/")
	switch {
	case strings.HasPrefix(base, "//"):
		return nil, errors.New("media: base URL must be a site path or an https:// URL")
	case strings.HasPrefix(base, "/"):
	case strings.HasPrefix(base, "https://") && len(base) > len("https://"):
	default:
		return nil, errors.New("media: base URL must be a site path or an https:// URL")
	}
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(base, " 	\r\n;*") {
		return nil, errors.New("media: invalid base URL")
	}
	origin := ""
	if u.IsAbs() {
		if u.Scheme != "https" || u.Hostname() == "" {
			return nil, errors.New("media: invalid media origin")
		}
		origin = u.Scheme + "://" + u.Host
	}
	return &Service{Store: store, baseURL: base, origin: origin, slots: make(chan struct{}, concurrency), now: time.Now}, nil
}

// Origin is the configured HTTPS image origin, or empty for same-origin paths.
func (s *Service) Origin() string { return s.origin }

// URL is the public address of a public key, with each path segment escaped.
func (s *Service) URL(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return s.baseURL + "/" + strings.Join(parts, "/")
}

// RemoveImage deletes the public WebP of a file name. Names that are not canonical are left alone, so a legacy
// file with odd characters is never removed by this code.
func (s *Service) RemoveImage(ctx context.Context, t Target, name string) error {
	if !validName(name) {
		return nil
	}
	return s.Delete(ctx, Public, t.Key(name))
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// validName accepts a bare file name: no directory and nothing unusual.
func validName(name string) bool {
	return len(name) <= 200 && nameRe.MatchString(name) && !strings.Contains(name, "..")
}

var keyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// validKey is the rule of the PHP MediaKey: relative, no empty segments, no traversal, at most 255 bytes.
func validKey(key string) error {
	if key == "" || len(key) > 255 || !keyRe.MatchString(key) || strings.Contains(key, "..") ||
		strings.Contains(key, "//") || strings.HasSuffix(key, "/") {
		return fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}
	return nil
}

// randomHex returns n random bytes as hex. A failing system random source is a programming error for this use.
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("media: random source failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

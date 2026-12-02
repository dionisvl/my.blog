package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

var testLikeKey = []byte("test-like-hash-secret")

// hashOf is the value the handler must pass instead of the raw IP.
func hashOf(ip string) string {
	mac := hmac.New(sha256.New, testLikeKey)
	mac.Write([]byte("7|" + ip))
	return hex.EncodeToString(mac.Sum(nil))
}

type fakeLikes struct {
	byIP map[string]bool // keyed by the IP hash the handler passes
}

func (f *fakeLikes) EraseOldHashes(context.Context) (int64, error) { return 0, nil }

func (f *fakeLikes) Toggle(_ context.Context, _ int, ipHash string) (bool, error) {
	f.byIP[ipHash] = !f.byIP[ipHash]
	return f.byIP[ipHash], nil
}

func (f *fakeLikes) PostExists(context.Context, int) (bool, error) { return true, nil }

func like(t *testing.T, h http.Handler, ip string) string {
	t.Helper()
	return likeVia(t, middleware.ClientIPFromRemoteAddr(h), ip, "")
}

func likeVia(t *testing.T, h http.Handler, peer, xff string) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/postlike/7", strings.NewReader("{}"))
	r.RemoteAddr = peer + ":1234"
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("postId", "7")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if c := w.Result().Cookies(); len(c) != 0 {
		t.Fatalf("likes must not set cookies, got %+v", c)
	}
	return w.Body.String()
}

func TestPostLikeTogglesPerIPWithoutCookies(t *testing.T) {
	h := NewPostLikeHandler(&fakeLikes{byIP: map[string]bool{}}, testLikeKey, slog.New(slog.DiscardHandler))

	for i, want := range []string{"liked", "unliked", "liked"} {
		if got := like(t, h, "203.0.113.7"); !strings.Contains(got, `"`+want+`"`) {
			t.Fatalf("click %d from the same IP: want %s, got %s", i+1, want, got)
		}
	}
	if got := like(t, h, "198.51.100.9"); !strings.Contains(got, `"liked"`) {
		t.Fatalf("another IP must like independently, got %s", got)
	}
}

func TestPostLikeUsesTheVisitorIPBehindTrustedProxies(t *testing.T) {
	repo := &fakeLikes{byIP: map[string]bool{}}
	h := middleware.ClientIPFromXFF("10.0.0.0/8", "172.64.0.0/13")(NewPostLikeHandler(repo, testLikeKey, slog.New(slog.DiscardHandler)))

	likeVia(t, h, "10.0.0.5", "203.0.113.7, 172.64.1.1") // Cloudflare -> Traefik/Astro
	likeVia(t, h, "198.51.100.9", "203.0.113.99")        // untrusted peer: its forged header is ignored
	if !repo.byIP[hashOf("203.0.113.7")] || !repo.byIP[hashOf("198.51.100.9")] || repo.byIP[hashOf("203.0.113.99")] {
		t.Fatalf("unexpected client IPs: %v", repo.byIP)
	}
}

func TestPostLikePassesKeyedHashToRepository(t *testing.T) {
	repo := &fakeLikes{byIP: map[string]bool{}}
	like(t, NewPostLikeHandler(repo, testLikeKey, slog.New(slog.DiscardHandler)), "203.0.113.7")

	if len(repo.byIP) != 1 {
		t.Fatalf("want one stored key, got %v", repo.byIP)
	}
	for key := range repo.byIP {
		if strings.Contains(key, "203.0.113.7") || len(key) != 64 {
			t.Fatalf("stored key must be a 64-char hex HMAC, got %q", key)
		}
		if key != hashOf("203.0.113.7") {
			t.Fatalf("stored key is not HMAC-SHA256(key, post|ip): %q", key)
		}
	}
	other := NewPostLikeHandler(&fakeLikes{byIP: map[string]bool{}}, []byte("another-key"), slog.New(slog.DiscardHandler))
	if other.ipHash(7, "203.0.113.7") == hashOf("203.0.113.7") {
		t.Fatal("the hash must depend on the key")
	}
	h := NewPostLikeHandler(&fakeLikes{byIP: map[string]bool{}}, testLikeKey, slog.New(slog.DiscardHandler))
	if h.ipHash(8, "203.0.113.7") == hashOf("203.0.113.7") {
		t.Fatal("the hash must depend on the post")
	}
}

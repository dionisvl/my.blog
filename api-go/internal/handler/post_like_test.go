package handler

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type fakeLikes struct {
	byIP map[string]bool
}

func (f *fakeLikes) Toggle(_ context.Context, _ int, ip string, _ *int) (bool, error) {
	f.byIP[ip] = !f.byIP[ip]
	return f.byIP[ip], nil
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
	h := NewPostLikeHandler(&fakeLikes{byIP: map[string]bool{}}, slog.New(slog.DiscardHandler))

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
	h := middleware.ClientIPFromXFF("10.0.0.0/8", "172.64.0.0/13")(NewPostLikeHandler(repo, slog.New(slog.DiscardHandler)))

	likeVia(t, h, "10.0.0.5", "203.0.113.7, 172.64.1.1") // Cloudflare -> Traefik/Astro
	likeVia(t, h, "198.51.100.9", "203.0.113.99")        // untrusted peer: its forged header is ignored
	if !repo.byIP["203.0.113.7"] || !repo.byIP["198.51.100.9"] || repo.byIP["203.0.113.99"] {
		t.Fatalf("unexpected client IPs: %v", repo.byIP)
	}
}

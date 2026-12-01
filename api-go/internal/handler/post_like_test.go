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

	"api-go/internal/model"
)

type fakeLikes struct {
	byIP map[string]bool
}

func (f *fakeLikes) Create(_ context.Context, postID int, ip *string, _ *int) (*model.PostLike, error) {
	if ip != nil {
		f.byIP[*ip] = true
	}
	return &model.PostLike{ID: 1, PostID: postID}, nil
}

func (f *fakeLikes) DeleteRecentByIP(_ context.Context, _ int, ip string) (bool, error) {
	had := f.byIP[ip]
	delete(f.byIP, ip)
	return had, nil
}

func (f *fakeLikes) PostExists(context.Context, int) (bool, error) { return true, nil }

func like(t *testing.T, h http.Handler, ip string) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/postlike/7", strings.NewReader("{}"))
	r.RemoteAddr = ip + ":1234"
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("postId", "7")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	middleware.ClientIPFromRemoteAddr(h).ServeHTTP(w, r)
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

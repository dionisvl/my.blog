package handler

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/model"
)

type fakeSitemapRepo struct {
	sitemap *model.Sitemap
	err     error
}

func (f *fakeSitemapRepo) FindSitemap(context.Context) (*model.Sitemap, error) {
	return f.sitemap, f.err
}

func seoTestHandler(dir string, repo *fakeSitemapRepo) *SEOHandler {
	return NewSEOHandler(dir, "example.com", "abc12345", slog.New(slog.NewTextHandler(io.Discard, nil)), repo)
}

func seoGet(h http.HandlerFunc, host, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestSEORobotsPointsAtTheRequestedMirror(t *testing.T) {
	h := seoTestHandler(t.TempDir(), &fakeSitemapRepo{})
	tests := []struct{ name, host, want string }{
		{"main host", "example.com", "Sitemap: https://example.com/sitemap.xml"},
		{"www mirror", "www.example.com", "Sitemap: https://www.example.com/sitemap.xml"},
		{"unknown host falls back to the main host", "evil.example", "Sitemap: https://example.com/sitemap.xml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := seoGet(h.Robots, tt.host, "/robots.txt")
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, contentTypeText, rec.Header().Get("Content-Type"))
			assert.Contains(t, rec.Body.String(), "User-agent: *\nDisallow: /admin/\n\n")
			assert.Contains(t, rec.Body.String(), "User-agent: GPTBot\n")
			assert.Contains(t, rec.Body.String(), "User-agent: meta-externalagent\nDisallow: /\n\n")
			assert.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

func TestSEOIndexNowKey(t *testing.T) {
	h := seoTestHandler(t.TempDir(), &fakeSitemapRepo{})
	rec := seoGet(h.IndexNowKey, "example.com", "/indexnow.txt")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "abc12345", rec.Body.String())

	h.indexNowKey = ""
	assert.Equal(t, http.StatusNotFound, seoGet(h.IndexNowKey, "example.com", "/indexnow.txt").Code)
}

func TestSEOLLMsServesTheSiteFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "llms.txt"), []byte("# Site\nhttps://example.com/about\n"), 0o600))
	h := seoTestHandler(dir, &fakeSitemapRepo{})

	tests := []struct {
		name, dir, host string
		wantStatus      int
		wantBody        string
	}{
		{"main host", dir, "example.com", http.StatusOK, "# Site\nhttps://example.com/about\n"},
		{"www mirror", dir, "www.example.com", http.StatusOK, "# Site\nhttps://www.example.com/about\n"},
		{"no file", t.TempDir(), "example.com", http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h.seoDir = tt.dir
			rec := seoGet(h.LLMs, tt.host, "/llms.txt")
			require.Equal(t, tt.wantStatus, rec.Code)
			if tt.wantStatus == http.StatusOK {
				assert.Equal(t, tt.wantBody, rec.Body.String())
			}
		})
	}
}

func TestSEOSitemapListsEveryPublicPage(t *testing.T) {
	changed := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	repo := &fakeSitemapRepo{sitemap: &model.Sitemap{
		LegacyPosts: []model.SitemapPost{{Slug: "old-post", UpdatedAt: &changed}, {Slug: "no-date"}},
		Categories:  []string{"notes"},
		Tags:        []string{"devops"},
		Articles: []model.PublishedSitemapLocale{
			{Slug: "cards", Locale: "ru", PublishedAt: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
			{Slug: "cards", Locale: "en", PublishedAt: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)},
			{Slug: "ru-only", Locale: "ru", PublishedAt: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)},
			{Slug: "draft", Locale: "en"},
		},
	}}
	h := seoTestHandler(t.TempDir(), repo)

	rec := seoGet(h.Sitemap, "example.com", "/sitemap.xml")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, contentTypeXML, rec.Header().Get("Content-Type"))
	assert.Equal(t, "public, max-age=300", rec.Header().Get("Cache-Control"))
	body := rec.Body.String()
	for _, want := range []string{
		"<loc>https://example.com/</loc>",
		"<loc>https://example.com/contacts</loc>",
		"<loc>https://example.com/category/notes</loc>",
		"<loc>https://example.com/tag/devops</loc>",
		"<loc>https://example.com/post/old-post</loc><lastmod>2026-10-05T08:00:00Z</lastmod>",
		"<loc>https://example.com/post/no-date</loc></url>",
		"<loc>https://example.com/ru/post/cards</loc><lastmod>2026-12-01T10:00:00Z</lastmod>",
		"<loc>https://example.com/en/post/cards</loc>",
		"<loc>https://example.com/ru/post/ru-only</loc>",
		`hreflang="x-default" href="https://example.com/en/post/cards"`,
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, `hreflang="x-default" href="https://example.com/en/post/ru-only"`)
	assert.NotContains(t, body, "draft")
	assert.NotContains(t, body, "https://example.com/post/cards", "a modular article is listed per locale only")

	decoder := xml.NewDecoder(strings.NewReader(body))
	for {
		_, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
	}

	www := seoGet(h.Sitemap, "www.example.com", "/sitemap.xml").Body.String()
	assert.Contains(t, www, "<loc>https://www.example.com/en/post/cards</loc>")
	assert.NotContains(t, www, "https://example.com/", "the www sitemap is self-referencing")
}

func TestSEOSitemapFailsWhenTheQueryFails(t *testing.T) {
	h := seoTestHandler(t.TempDir(), &fakeSitemapRepo{err: errors.New("database unavailable")})
	rec := seoGet(h.Sitemap, "example.com", "/sitemap.xml")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

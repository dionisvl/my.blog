package handler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/repository"
	"api-go/internal/repository/testhelper"
	"api-go/migrations"
)

// The publisher tests run on a disposable PostgreSQL with the real publisher and the real repository, so the
// generated URLs are the ones a crawler gets after publish, withdraw and a second request on the other host.

const seoPubHost = "example.com"

func seoPubDB(t *testing.T) *testhelper.TestDB {
	t.Helper()
	tdb := testhelper.NewBareTestDB(t)
	provider, err := goose.NewProvider(goose.DialectPostgres, tdb.SQLDB(), migrations.FS)
	require.NoError(t, err)
	_, err = provider.Up(context.Background())
	require.NoError(t, err)
	return tdb
}

func seoPubHandler(db *bun.DB) *SEOHandler {
	return NewSEOHandler("", seoPubHost, "", slog.New(slog.NewTextHandler(io.Discard, nil)), repository.NewSitemapRepository(db))
}

func seoPubAuthor(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	email := "seo-" + strings.ReplaceAll(t.Name(), "/", "-") + "@example.test"
	var id int64
	require.NoError(t, db.NewRaw(`INSERT INTO users (name, email, is_admin) VALUES ('Author', ?, FALSE) RETURNING id`,
		email).Scan(context.Background(), &id))
	return id
}

// seoPubSave stores a one-block draft of a locale through the publisher.
func seoPubSave(t *testing.T, svc *article.Service, id int64, locale string, author int64) {
	t.Helper()
	doc, err := article.Parse([]byte(`{"schema_version":1,"locale":"` + locale +
		`","blocks":[{"id":"body","type":"richText","props":{"html":"<p>Text</p>"}}]}`))
	require.NoError(t, err)
	require.NoError(t, svc.SaveDraft(context.Background(), id, locale,
		article.LocaleDraft{Title: "Title " + locale, Summary: "Summary", Document: doc}, &author))
}

// seoPubSitemap returns the sitemap as one request host sees it.
func seoPubSitemap(t *testing.T, h *SEOHandler, host string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.Sitemap(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

// seoPubCount counts <url> entries whose <loc> is exactly loc.
func seoPubCount(body, loc string) int {
	return strings.Count(body, "<loc>"+loc+"</loc>")
}

func TestSEOSitemapFollowsThePublisher(t *testing.T) {
	ctx := context.Background()
	tdb := seoPubDB(t)
	svc := article.NewService(tdb.DB)
	author := seoPubAuthor(t, tdb.DB)
	h := seoPubHandler(tdb.DB)

	ru := "https://example.com/ru/post/seo-cards"
	en := "https://example.com/en/post/seo-cards"
	id, err := svc.CreateAnchor(ctx, article.AnchorInput{Slug: "seo-cards", PrimaryLocale: "ru", WorkingTitle: "Cards", AuthorID: author})
	require.NoError(t, err)

	// A hidden anchor with only a draft is not listed.
	seoPubSave(t, svc, id, "ru", author)
	body := seoPubSitemap(t, h, seoPubHost)
	assert.NotContains(t, body, "seo-cards", "a draft must not reach the sitemap")

	// Publishing RU lists RU only, with the stored publication time.
	require.NoError(t, svc.Publish(ctx, id, "ru"))
	body = seoPubSitemap(t, h, seoPubHost)
	assert.Equal(t, 1, seoPubCount(body, ru))
	assert.Contains(t, body, "<loc>"+ru+"</loc><lastmod>")
	assert.NotContains(t, body, en)

	// A draft EN while RU is public is still not listed.
	seoPubSave(t, svc, id, "en", author)
	body = seoPubSitemap(t, h, seoPubHost)
	assert.NotContains(t, body, en, "an unpublished locale must not be listed")

	// Publishing EN adds it once, with mutual hreflang and x-default on EN.
	require.NoError(t, svc.Publish(ctx, id, "en"))
	body = seoPubSitemap(t, h, seoPubHost)
	assert.Equal(t, 1, seoPubCount(body, ru))
	assert.Equal(t, 1, seoPubCount(body, en))
	assert.Contains(t, body, `hreflang="x-default" href="`+en+`"`)
	assert.NotContains(t, body, "https://example.com/post/seo-cards", "the neutral URL is never listed")

	// Withdrawing RU keeps EN and drops RU everywhere in the entry.
	require.NoError(t, svc.Unpublish(ctx, id, "ru"))
	body = seoPubSitemap(t, h, seoPubHost)
	assert.Zero(t, seoPubCount(body, ru), "a withdrawn locale leaves the sitemap")
	assert.NotContains(t, body, `href="`+ru+`"`, "no hreflang points at a withdrawn locale")
	assert.Equal(t, 1, seoPubCount(body, en))

	// Withdrawing the last language hides the article altogether.
	require.NoError(t, svc.Unpublish(ctx, id, "en"))
	body = seoPubSitemap(t, h, seoPubHost)
	assert.NotContains(t, body, "seo-cards")
}

// Legacy posts, categories and tags come from the database: only public posts and the taxonomy they use are listed.
func TestSEOSitemapListsLegacyPostsCategoriesAndTags(t *testing.T) {
	ctx := context.Background()
	tdb := seoPubDB(t)
	db := tdb.DB

	insertID := func(query string, args ...any) int64 {
		var id int64
		require.NoError(t, db.NewRaw(query+" RETURNING id", args...).Scan(ctx, &id))
		return id
	}
	used := insertID(`INSERT INTO categories (title, slug) VALUES ('Used', 'used-category')`)
	unused := insertID(`INSERT INTO categories (title, slug) VALUES ('Unused', 'unused-category')`)
	tag := insertID(`INSERT INTO tags (title, slug) VALUES ('Used', 'used-tag')`)
	hiddenTag := insertID(`INSERT INTO tags (title, slug) VALUES ('Hidden', 'hidden-tag')`)
	public := insertID(`INSERT INTO posts (title, slug, content, category_id, status, is_featured, updated_at)
		VALUES ('Public', 'public-legacy', 'Text', ?, FALSE, FALSE, '2026-10-05 08:00:00+00')`, used)
	hidden := insertID(`INSERT INTO posts (title, slug, content, category_id, status, is_featured)
		VALUES ('Hidden', 'hidden-legacy', 'Text', ?, TRUE, FALSE)`, unused)
	for _, link := range [][2]int64{{public, tag}, {hidden, hiddenTag}} {
		_, err := db.NewRaw(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`, link[0], link[1]).Exec(ctx)
		require.NoError(t, err)
	}

	body := seoPubSitemap(t, seoPubHandler(db), seoPubHost)
	for _, want := range []string{
		"<loc>https://example.com/</loc>",
		"<loc>https://example.com/post/public-legacy</loc><lastmod>2026-10-05T08:00:00Z</lastmod>",
		"<loc>https://example.com/category/used-category</loc>",
		"<loc>https://example.com/tag/used-tag</loc>",
	} {
		assert.Contains(t, body, want)
	}
	for _, hiddenPage := range []string{"hidden-legacy", "unused-category", "hidden-tag"} {
		assert.NotContains(t, body, hiddenPage)
	}
}

// The www mirror is self-referencing: its sitemap lists and links www URLs, including hreflang. A later request on the
// apex host must still give apex URLs, so nothing is cached or rewritten across hosts.
func TestSEOSitemapSelfReferencesOnTheWWWMirror(t *testing.T) {
	ctx := context.Background()
	tdb := seoPubDB(t)
	svc := article.NewService(tdb.DB)
	author := seoPubAuthor(t, tdb.DB)
	h := seoPubHandler(tdb.DB)

	id, err := svc.CreateAnchor(ctx, article.AnchorInput{Slug: "seo-mirror", PrimaryLocale: "ru", WorkingTitle: "Mirror", AuthorID: author})
	require.NoError(t, err)
	for _, locale := range []string{"ru", "en"} {
		seoPubSave(t, svc, id, locale, author)
		require.NoError(t, svc.Publish(ctx, id, locale))
	}

	www := seoPubSitemap(t, h, "www."+seoPubHost)
	for _, want := range []string{
		"<loc>https://www.example.com/</loc>",
		"<loc>https://www.example.com/ru/post/seo-mirror</loc>",
		"<loc>https://www.example.com/en/post/seo-mirror</loc>",
		`<xhtml:link rel="alternate" hreflang="ru" href="https://www.example.com/ru/post/seo-mirror"/>`,
		`<xhtml:link rel="alternate" hreflang="en" href="https://www.example.com/en/post/seo-mirror"/>`,
		`<xhtml:link rel="alternate" hreflang="x-default" href="https://www.example.com/en/post/seo-mirror"/>`,
	} {
		assert.Contains(t, www, want)
	}
	assert.NotContains(t, www, "https://example.com", "no apex URL appears in the www sitemap")

	apex := seoPubSitemap(t, h, seoPubHost)
	assert.Contains(t, apex, "<loc>https://example.com/ru/post/seo-mirror</loc>")
	assert.Contains(t, apex, `<xhtml:link rel="alternate" hreflang="x-default" href="https://example.com/en/post/seo-mirror"/>`)
	assert.NotContains(t, apex, "www.example.com", "an earlier www request does not change the apex sitemap")

	assert.Equal(t, www, seoPubSitemap(t, h, "www."+seoPubHost), "www stays the same after the apex request")
}

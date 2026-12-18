package admin

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

type articleFixture struct {
	title, slug string
	modular     bool
	visible     bool
	views       int64
	created     time.Time
	locales     map[string]bool // locale -> published
	original    string          // legacy original locale; empty when unclassified
}

// insertArticle writes a legacy post or a modular anchor with its locales, through the same rules
// the database enforces: a modular anchor is inserted as a draft and then made visible.
func insertArticle(t *testing.T, db *bun.DB, a articleFixture) {
	t.Helper()
	ctx := context.Background()

	route, primary, hiddenAtInsert := "legacy_canonical", any(nil), !a.visible
	if a.modular {
		route, primary, hiddenAtInsert = "neutral", "ru", true
	}
	var original any
	if a.original != "" {
		original = a.original
	}
	var id int64
	require.NoError(t, db.NewRaw(`
		INSERT INTO posts (title, slug, content, status, is_featured, views_count, route_mode, primary_locale,
		                   original_locale, created_at, updated_at)
		VALUES (?, ?, 'body', ?, FALSE, ?, ?, ?, ?, ?, ?) RETURNING id`,
		a.title, a.slug, hiddenAtInsert, a.views, route, primary, original, a.created, a.created).Scan(ctx, &id))
	if a.modular && a.visible {
		_, err := db.NewRaw(`UPDATE posts SET status = FALSE WHERE id = ?`, id).Exec(ctx)
		require.NoError(t, err)
	}
	for loc, pub := range a.locales {
		var publishedAt any
		if pub {
			publishedAt = a.created
		}
		_, err := db.NewRaw(`
			INSERT INTO post_locales (post_id, locale, schema_version, title, summary, document, published_at)
			VALUES (?, ?, 1, ?, 'summary', ?::jsonb, ?)`,
			id, loc, a.title, fmt.Sprintf(`{"locale":"%s"}`, loc), publishedAt).Exec(ctx)
		require.NoError(t, err)
	}
}

// rowContaining returns the table row that contains marker, or "" when none does.
func rowContaining(body, marker string) string {
	for _, row := range strings.Split(body, "<tr ") {
		if strings.Contains(row, marker) {
			return row
		}
	}
	return ""
}

func TestArticleListLinksAndStates(t *testing.T) {
	tdb := migratedDB(t)
	db := tdb.DB
	seedUser(t, db, seed{"list-admin@ok.test", "correct-horse-list", "$2a$", true})
	seedUser(t, db, seed{"list-other@ok.test", "correct-horse-other", "$2a$", false})
	_, err := db.NewRaw(`INSERT INTO categories (title, slug) VALUES ('Cat', 'cat')`).Exec(context.Background())
	require.NoError(t, err)

	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, a := range []articleFixture{
		{title: "<script>alert(1)</script> Legacy", slug: "legacy-pub", visible: true, views: 42, created: base,
			original: "ru", locales: map[string]bool{"en": true}},
		{title: "Legacy draft", slug: "legacy-draft", created: base.AddDate(0, 0, 1), original: "ru"},
		{title: "Unclassified", slug: "unclassified", visible: true, created: base.AddDate(-1, 0, 0)},
		{title: "Modular both", slug: "mod-both", modular: true, visible: true, created: base.AddDate(0, 2, 0),
			locales: map[string]bool{"ru": true, "en": false}},
		{title: "Modular hidden", slug: "mod-hidden", modular: true, created: base.AddDate(0, 1, 0),
			locales: map[string]bool{"ru": true}},
		{title: "Modular missing", slug: "mod-none", modular: true, created: base.AddDate(0, 1, 14)},
	} {
		insertArticle(t, db, a)
	}

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("list-admin@ok.test", "correct-horse-list").Code)
	rec := c.send(http.MethodGet, "/admin/", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	// Titles are escaped, never raw markup.
	require.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt; Legacy")
	require.NotContains(t, body, "<script>alert(1)")

	// Public links: the canonical legacy URL for the original locale, translations under /{locale}/post,
	// and the published RU of a visible anchor. Hidden, draft and unclassified rows get none.
	require.Contains(t, body, `href="/post/legacy-pub"`)
	require.Contains(t, body, `href="/en/post/legacy-pub"`)
	require.Contains(t, body, `href="/ru/post/mod-both"`)
	require.NotContains(t, body, `href="/post/legacy-draft"`)
	require.Contains(t, body, `href="/post/unclassified"`, "the canonical link serves an unclassified visible legacy post")
	require.NotContains(t, body, `href="/en/post/mod-both"`, "draft EN must not link")
	require.NotContains(t, body, `href="/ru/post/mod-hidden"`, "hidden anchor must not link")
	require.NotContains(t, body, `href="/ru/post/mod-none"`)

	// Translation entries carry filter states; missing versions are not rendered as fake translations.
	both := rowContaining(body, `<small>mod-both</small>`)
	require.Contains(t, both, `data-locale="ru" data-state="published"`)
	require.Contains(t, both, `data-locale="en" data-state="draft"`)
	require.Contains(t, rowContaining(body, `<small>legacy-draft</small>`), `data-locale="ru" data-state="draft"`)
	require.Contains(t, rowContaining(body, `<small>mod-hidden</small>`), `data-locale="ru" data-state="hidden"`)
	require.Contains(t, rowContaining(body, `<small>mod-none</small>`), "No translations yet")
	unclassified := rowContaining(body, `<small>unclassified</small>`)
	require.Contains(t, unclassified, `data-legacy="published" data-translatable="false"`)
	require.NotContains(t, unclassified, `data-locale=`)
	require.Contains(t, body, `data-legacy="draft"`)
	require.Contains(t, body, `data-legacy="none"`)
	require.Contains(t, body, "published, hidden")
	require.Contains(t, body, "missing")
	require.Contains(t, body, `data-order="42"`)

	// Recent first; the unclassified post is the oldest.
	order := []string{"mod-both", "mod-none", "mod-hidden", "legacy-draft", "legacy-pub", "unclassified"}
	last := -1
	for _, slug := range order {
		pos := strings.Index(body, "<small>"+slug+"</small>")
		require.Greater(t, pos, last, "order of %s", slug)
		last = pos
	}

	// Summary counters, and no auth or document data.
	require.Contains(t, body, "<b>6</b><span>entries</span>")
	require.Contains(t, body, "<b>1</b><span>categories</span>")
	require.Contains(t, body, "<b>2</b><span>users</span>")
	require.NotContains(t, body, "list-admin@ok.test")
	require.NotContains(t, body, `"locale":`)

	// CSP: scripts only from self, no inline script.
	csp := rec.Header().Get("Content-Security-Policy")
	require.Contains(t, csp, "script-src 'self'")
	require.NotContains(t, csp, "unsafe-inline")
	require.Contains(t, body, `src="/admin/assets/app.js"`)
}

func TestDuplicateSlugsLinkOnlyLowestVisibleID(t *testing.T) {
	tdb := migratedDB(t)
	db := tdb.DB
	seedUser(t, db, seed{"dup-admin@ok.test", "correct-horse-dup", "$2a$", true})
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	// Inserted in this order, so the ids ascend. The modular anchor with only a draft locale is not
	// public, so it must not claim the slug; the hidden legacy row is not public either.
	insertArticle(t, db, articleFixture{title: "Modular draft", slug: "dup", modular: true, created: base,
		locales: map[string]bool{"ru": false}})
	insertArticle(t, db, articleFixture{title: "Legacy hidden", slug: "dup", created: base.AddDate(0, 0, 1), original: "ru"})
	insertArticle(t, db, articleFixture{title: "Legacy first visible", slug: "dup", visible: true, created: base.AddDate(0, 0, 2), original: "ru"})
	insertArticle(t, db, articleFixture{title: "Legacy second visible", slug: "dup", visible: true, created: base.AddDate(0, 0, 3), original: "ru"})

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("dup-admin@ok.test", "correct-horse-dup").Code)
	body := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()

	require.Equal(t, 1, strings.Count(body, `href="/post/dup"`))
	// ids: 1 modular draft, 2 legacy hidden, 3 first visible, 4 second visible.
	require.Contains(t, rowContaining(body, `data-order="3"`), `href="/post/dup"`)
	require.NotContains(t, rowContaining(body, `data-order="4"`), `href="/post/dup"`)
}

func TestEmptyAndDotSlugsNeverLink(t *testing.T) {
	tdb := migratedDB(t)
	db := tdb.DB
	seedUser(t, db, seed{"slug-admin@ok.test", "correct-horse-slug", "$2a$", true})
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for i, slug := range []string{"", ".", ".."} {
		insertArticle(t, db, articleFixture{title: "Odd slug", slug: slug, visible: true, original: "ru",
			created: base.AddDate(0, 0, i)})
	}

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("slug-admin@ok.test", "correct-horse-slug").Code)
	body := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()

	require.NotContains(t, body, `href="/post/"`)
	require.NotContains(t, body, `href="/post/."`)
	require.NotContains(t, body, `href="/post/.."`)
}

func TestTranslatedTitlesAreSearchableWithoutSummaries(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	db := tdb.DB
	seedUser(t, db, seed{"search-admin@ok.test", "correct-horse-search", "$2a$", true})
	insertArticle(t, db, articleFixture{title: "Modular search", slug: "mod-search", modular: true, visible: true,
		created: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		locales: map[string]bool{"ru": true, "en": true}})
	_, err := db.NewRaw(`UPDATE post_locales SET title = 'Translated Heading', summary = 'SECRET-SUMMARY'
		WHERE locale = 'en' AND post_id = (SELECT id FROM posts WHERE slug = 'mod-search')`).Exec(ctx)
	require.NoError(t, err)

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("search-admin@ok.test", "correct-horse-search").Code)
	body := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()

	require.Regexp(t, regexp.MustCompile(`data-search="[^"]*Translated Heading[^"]*"`), body)
	require.NotContains(t, body, "SECRET-SUMMARY")
	require.NotContains(t, body, `"locale":`)
}

func TestMobileLabelsAndSortControls(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"mobile-admin@ok.test", "correct-horse-mobile", "$2a$", true})
	insertArticle(t, db, articleFixture{title: "Mobile", slug: "mobile", visible: true, original: "ru",
		created: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)})

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("mobile-admin@ok.test", "correct-horse-mobile").Code)
	body := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()

	for _, want := range []string{`data-label="ID"`, `data-label="Translations"`, `data-label="Views"`,
		`id="sort-field"`, `id="sort-dir"`} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "dataTables_")
}

func TestArticleListEmptyState(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"empty-admin@ok.test", "correct-horse-empty", "$2a$", true})

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("empty-admin@ok.test", "correct-horse-empty").Code)
	rec := c.send(http.MethodGet, "/admin/", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "No articles yet.")
	require.NotContains(t, rec.Body.String(), "/admin/assets/vendor/jquery.min.js", "no table, no table scripts")
}

func TestAssetsServeFilesOnly(t *testing.T) {
	db := migratedDB(t).DB
	c := newClient(t, newTestServer(t, db).Handler())

	tests := []struct {
		name     string
		path     string
		wantCode int
		wantType string
	}{
		{"stylesheet is served", "/admin/assets/app.css", http.StatusOK, "text/css"},
		{"script is served", "/admin/assets/app.js", http.StatusOK, "javascript"},
		{"directory is not listed", "/admin/assets/", http.StatusNotFound, ""},
		{"traversal is refused", "/admin/assets/../login.html", http.StatusNotFound, ""},
		{"templates are not public", "/admin/assets/templates/login.html", http.StatusNotFound, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := c.send(http.MethodGet, tc.path, nil, nil)
			require.Equal(t, tc.wantCode, rec.Code)
			if tc.wantType != "" {
				require.Contains(t, rec.Header().Get("Content-Type"), tc.wantType)
			}
		})
	}
}

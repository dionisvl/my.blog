package article

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/handler"
	"api-go/internal/model"
	"api-go/internal/repository"
	"api-go/internal/repository/testhelper"
	"api-go/migrations"
)

// Integration tests on a disposable PostgreSQL, migrated by goose. Public reads go through the repository the
// public API uses, so drafts and hidden rows are checked the way a reader sees them.

func migratedDB(t *testing.T) *testhelper.TestDB {
	t.Helper()
	tdb := testhelper.NewBareTestDB(t)
	provider, err := goose.NewProvider(goose.DialectPostgres, tdb.SQLDB(), migrations.FS)
	require.NoError(t, err)
	_, err = provider.Up(context.Background())
	require.NoError(t, err)
	return tdb
}

func seedAuthor(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	email := "author-" + strings.ReplaceAll(t.Name(), "/", "-") + "@example.test"
	var id int64
	require.NoError(t, db.NewRaw(`INSERT INTO users (name, email, is_admin) VALUES ('Author', ?, FALSE) RETURNING id`,
		email).Scan(context.Background(), &id))
	return id
}

// insertLegacy writes a legacy post. A nil original means the post is unclassified.
func insertLegacy(t *testing.T, db *bun.DB, slug, title string, original *string, hidden bool) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`
		INSERT INTO posts (title, slug, content, description, status, is_featured, route_mode, original_locale,
		                   user_id, created_at, updated_at)
		VALUES (?, ?, '<p>original</p>', 'original summary', ?, FALSE, 'legacy_canonical', ?, 1, now(), now())
		RETURNING id`, title, slug, hidden, original).Scan(context.Background(), &id))
	return id
}

func strPtr(s string) *string { return &s }

// mustDoc parses a one-block document in the given locale. verifiedAt is optional.
func mustDoc(t *testing.T, locale, html, verifiedAt string) Document {
	t.Helper()
	extra := ""
	if verifiedAt != "" {
		extra = fmt.Sprintf(`,"verified_at":%q`, verifiedAt)
	}
	raw := fmt.Sprintf(`{"schema_version":1,"locale":%q%s,"blocks":[{"id":"body","type":"richText","props":{"html":%q}}]}`,
		locale, extra, html)
	doc, err := Parse([]byte(raw))
	require.NoError(t, err)
	return doc
}

func draft(t *testing.T, locale, title, summary string) LocaleDraft {
	t.Helper()
	return LocaleDraft{Title: title, Summary: summary, Document: mustDoc(t, locale, "<p>"+locale+" body text</p>", "")}
}

type anchorState struct {
	Title       string    `bun:"title"`
	Description string    `bun:"description"`
	Status      bool      `bun:"status"`
	UpdatedAt   time.Time `bun:"updated_at"`
}

func readAnchor(t *testing.T, db *bun.DB, id int64) anchorState {
	t.Helper()
	var s anchorState
	require.NoError(t, db.NewRaw(`SELECT title, description, status, updated_at FROM posts WHERE id = ?`, id).Scan(context.Background(), &s))
	return s
}

type localeState struct {
	Title         string     `bun:"title"`
	Summary       string     `bun:"summary"`
	SchemaVersion int        `bun:"schema_version"`
	PublishedAt   *time.Time `bun:"published_at"`
	UpdatedAt     time.Time  `bun:"updated_at"`
}

// readLocaleRow returns the stored row, and false when it does not exist.
func readLocaleRow(t *testing.T, db *bun.DB, id int64, locale string) (localeState, bool) {
	t.Helper()
	var s localeState
	err := db.NewRaw(`SELECT title, summary, schema_version, published_at, updated_at FROM post_locales
		WHERE post_id = ? AND locale = ?`, id, locale).Scan(context.Background(), &s)
	if errors.Is(err, sql.ErrNoRows) {
		return s, false
	}
	require.NoError(t, err)
	return s, true
}

func validationCodes(t *testing.T, err error) []string {
	t.Helper()
	var ve *ValidationError
	require.True(t, errors.As(err, &ve), "want ValidationError, got %v", err)
	return codesOf(ve.Issues)
}

func localesOf(res *model.ArticleResolution) []string {
	out := make([]string, 0, len(res.Locales))
	for _, l := range res.Locales {
		out = append(out, l.Locale)
	}
	return out
}

func TestAnchorIsHiddenUntilPublished(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	repo := repository.NewArticleRepository(tdb.DB)

	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "modular-one", PrimaryLocale: "ru", WorkingTitle: "Working", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)

	assert.True(t, readAnchor(t, tdb.DB, id).Status, "creation is hidden: posts.status = true")
	_, err = repo.ResolveBySlug(ctx, "modular-one")
	assert.ErrorIs(t, err, sql.ErrNoRows, "a hidden anchor is not public")
}

func TestCreateAnchorRefusals(t *testing.T) {
	tests := []struct {
		name      string
		slug      string
		primary   string
		title     string
		legacySlg string // when set, a legacy post with this slug already exists
		wantCode  string // ValidationError issue code, or ConflictError code
		conflict  bool
	}{
		{name: "invalid slug", slug: "Not A Slug!", primary: "en", title: "W", wantCode: "invalid_slug"},
		{name: "slug with a trailing newline", slug: "modular-newline\n", primary: "en", title: "W", wantCode: "invalid_slug"},
		{name: "unsupported primary locale", slug: "modular-x", primary: "fr", title: "W", wantCode: CodeUnsupportedLocale},
		{name: "blank working title", slug: "modular-y", primary: "en", title: "   ", wantCode: "invalid_title"},
		{name: "slug taken by a legacy post", slug: "taken-slug", primary: "en", title: "W", legacySlg: "taken-slug",
			wantCode: CodeSlugTaken, conflict: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tdb := migratedDB(t)
			svc := NewService(tdb.DB)
			if tc.legacySlg != "" {
				insertLegacy(t, tdb.DB, tc.legacySlg, "Legacy", nil, false)
			}

			_, err := svc.CreateAnchor(ctx, AnchorInput{Slug: tc.slug, PrimaryLocale: tc.primary, WorkingTitle: tc.title, AuthorID: seedAuthor(t, tdb.DB)})
			require.Error(t, err)
			if tc.conflict {
				var ce *ConflictError
				require.True(t, errors.As(err, &ce))
				assert.Equal(t, tc.wantCode, ce.Code)
				return
			}
			assert.Contains(t, validationCodes(t, err), tc.wantCode)
		})
	}
}

func TestSaveDraftNeverPublishes(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	repo := repository.NewArticleRepository(tdb.DB)

	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "draft-only", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)
	require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "Draft title", "Summary"), nil))

	view, err := svc.ReadLocale(ctx, id, "en")
	require.NoError(t, err)
	assert.False(t, view.Published)
	assert.Equal(t, "Draft title", view.Draft.Title)

	_, err = repo.FindPublishedLocale(ctx, "draft-only", "en")
	assert.ErrorIs(t, err, sql.ErrNoRows, "drafts are never served")
	assert.True(t, readAnchor(t, tdb.DB, id).Status)
}

// TestRUENSequence walks the full lifecycle and checks the public view and the anchor card after each step.
func TestRUENSequence(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	repo := repository.NewArticleRepository(tdb.DB)
	api := newPublicAPI(tdb.DB)
	const slug = "seq-article"
	author := seedAuthor(t, tdb.DB)

	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: slug, PrimaryLocale: "ru", WorkingTitle: "Working", AuthorID: author})
	require.NoError(t, err)

	require.NoError(t, svc.SaveDraft(ctx, id, "ru", draft(t, "ru", "RU title", "RU summary"), &author))
	code, _ := localeGET(api, slug, "ru")
	assert.Equal(t, http.StatusNotFound, code, "a draft is not served over HTTP")
	require.NoError(t, svc.Publish(ctx, id, "ru"))
	res, err := repo.ResolveBySlug(ctx, slug)
	require.NoError(t, err)
	assert.Equal(t, []string{"ru"}, localesOf(res))
	assert.Equal(t, "RU title", readAnchor(t, tdb.DB, id).Title)
	assert.False(t, readAnchor(t, tdb.DB, id).Status)
	code, body := localeGET(api, slug, "ru")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"title":"RU title"`)

	require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "EN title", "EN summary"), nil))
	_, err = repo.FindPublishedLocale(ctx, slug, "en")
	assert.ErrorIs(t, err, sql.ErrNoRows, "an unpublished EN draft is not public")
	code, _ = localeGET(api, slug, "en")
	assert.Equal(t, http.StatusNotFound, code, "an EN draft is not served over HTTP")
	code, body = localeGET(api, slug, "ru")
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, body, "EN title", "the RU response does not leak the EN draft")
	assert.NotContains(t, body, "EN summary")

	require.NoError(t, svc.Publish(ctx, id, "en"))
	res, err = repo.ResolveBySlug(ctx, slug)
	require.NoError(t, err)
	assert.Equal(t, []string{"ru", "en"}, localesOf(res))
	require.NotNil(t, res.XDefaultLocale)
	assert.Equal(t, "en", *res.XDefaultLocale)
	assert.Equal(t, "RU title", readAnchor(t, tdb.DB, id).Title, "the primary locale keeps the card")
	code, body = localeGET(api, slug, "en")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"title":"EN title"`)

	before, _ := readLocaleRow(t, tdb.DB, id, "ru")
	require.NoError(t, svc.SaveDraft(ctx, id, "ru", draft(t, "ru", "RU title v2", "RU summary v2"), nil))
	live, err := repo.FindPublishedLocale(ctx, slug, "ru")
	require.NoError(t, err)
	assert.Equal(t, "RU title v2", live.Title, "a published locale is edited live")
	assert.Equal(t, "RU title v2", readAnchor(t, tdb.DB, id).Title)
	code, body = localeGET(api, slug, "ru")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"title":"RU title v2"`, "the live edit is served over HTTP")

	after := readLocaleRowMeta(t, tdb.DB, id, "ru")
	assert.Equal(t, &author, after.CreatedBy, "created_by survives an edit")
	assert.Contains(t, after.SearchText, "ru body text", "search_text is recomputed on edit")
	assert.NotEqual(t, before.Title, after.Title)

	require.NoError(t, svc.Unpublish(ctx, id, "ru"))
	assert.Equal(t, "EN title", readAnchor(t, tdb.DB, id).Title, "the card follows the remaining locale")
	assert.False(t, readAnchor(t, tdb.DB, id).Status)
	_, err = repo.FindPublishedLocale(ctx, slug, "ru")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	code, _ = localeGET(api, slug, "ru")
	assert.Equal(t, http.StatusNotFound, code, "a withdrawn locale is not served over HTTP")

	require.NoError(t, svc.Unpublish(ctx, id, "en"))
	assert.True(t, readAnchor(t, tdb.DB, id).Status, "the last unpublish hides the anchor")
	_, err = repo.ResolveBySlug(ctx, slug)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	code, _ = localeGET(api, slug, "en")
	assert.Equal(t, http.StatusNotFound, code)
}

// newPublicAPI mounts the real public article handler on a chi router, over the real repositories.
func newPublicAPI(db *bun.DB) http.Handler {
	h := handler.NewArticleHandler(repository.NewPostRepository(db), repository.NewArticleRepository(db),
		repository.NewCategoryRepository(db), repository.NewAphorismRepository(db), slog.Default())
	r := chi.NewRouter()
	r.Get("/api/post/{slug}/resolve", h.Resolve)
	r.Get("/api/post/{slug}/locale/{locale}", h.Locale)
	return r
}

// localeGET calls the public locale endpoint through the router and handler.
func localeGET(api http.Handler, slug, locale string) (int, string) {
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/post/"+slug+"/locale/"+locale, nil))
	return rec.Code, rec.Body.String()
}

type localeMeta struct {
	Title      string `bun:"title"`
	SearchText string `bun:"search_text"`
	CreatedBy  *int64 `bun:"created_by"`
}

// readLocaleRowMeta returns the editor-owned columns of a locale row that an edit must preserve.
func readLocaleRowMeta(t *testing.T, db *bun.DB, id int64, locale string) localeMeta {
	t.Helper()
	var m localeMeta
	require.NoError(t, db.NewRaw(`SELECT title, search_text, created_by FROM post_locales WHERE post_id = ? AND locale = ?`,
		id, locale).Scan(context.Background(), &m))
	return m
}

// TestPublishAndWithdrawStampUpdatedAt: publishing sets published_at and updated_at to the same instant, and
// withdrawing sets updated_at to the withdrawal instant (PostLocale::publish and ::unpublish).
func TestPublishAndWithdrawStampUpdatedAt(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)

	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 2, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 3, 10, 0, 0, 0, time.UTC)

	svc.now = func() time.Time { return t1 }
	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "stamps", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)
	require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "Title", "Summary"), nil))

	svc.now = func() time.Time { return t2 }
	require.NoError(t, svc.Publish(ctx, id, "en"))
	row, _ := readLocaleRow(t, tdb.DB, id, "en")
	require.NotNil(t, row.PublishedAt)
	assert.True(t, row.PublishedAt.Equal(t2))
	assert.True(t, row.UpdatedAt.Equal(t2), "publishing stamps updated_at")
	assert.True(t, readAnchor(t, tdb.DB, id).UpdatedAt.Equal(t2), "the anchor card is stamped too")

	svc.now = func() time.Time { return t3 }
	require.NoError(t, svc.Unpublish(ctx, id, "en"))
	row, _ = readLocaleRow(t, tdb.DB, id, "en")
	assert.Nil(t, row.PublishedAt)
	assert.True(t, row.UpdatedAt.Equal(t3), "withdrawing stamps updated_at")
}

func TestPublishEscapesCardFields(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	repo := repository.NewArticleRepository(tdb.DB)

	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "escaped", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)
	require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "Card <b>title</b>", "<script>alert(1)</script> & more"), nil))
	require.NoError(t, svc.Publish(ctx, id, "en"))

	anchor := readAnchor(t, tdb.DB, id)
	assert.Equal(t, "Card <b>title</b>", anchor.Title, "titles are plain text, escaped by the renderer")
	assert.Equal(t, "&lt;script&gt;alert(1)&lt;/script&gt; &amp; more", anchor.Description)

	var content string
	require.NoError(t, tdb.DB.NewRaw(`SELECT content FROM posts WHERE id = ?`, id).Scan(ctx, &content))
	assert.Equal(t, "<p>&lt;script&gt;alert(1)&lt;/script&gt; &amp; more</p>", content)

	locale, err := repo.FindPublishedLocale(ctx, "escaped", "en")
	require.NoError(t, err)
	assert.Equal(t, "<script>alert(1)</script> & more", locale.Summary, "the locale keeps the plain summary")
}

// TestLiveEditValidationRollsBack: a refused edit to a published locale leaves the stored content untouched.
func TestLiveEditValidationRollsBack(t *testing.T) {
	tests := []struct {
		name     string
		document string
		summary  string
		wantCode string
	}{
		{"empty summary", "", "", "empty_value"},
		{"unknown block type", `{"schema_version":1,"locale":"en","blocks":[{"id":"x","type":"customScript","props":{}}]}`, "Summary", "unknown_block_type"},
		{"unknown document field", `{"schema_version":1,"locale":"en","bogus":true,"blocks":[{"id":"b","type":"richText","props":{"html":"<p>x</p>"}}]}`, "Summary", "unknown_field"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tdb := migratedDB(t)
			svc := NewService(tdb.DB)
			id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "live-rollback", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
			require.NoError(t, err)
			require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "Live title", "Live summary"), nil))
			require.NoError(t, svc.Publish(ctx, id, "en"))
			before := readAnchor(t, tdb.DB, id)

			d := LocaleDraft{Title: "Next title", Summary: tc.summary}
			if tc.document == "" {
				d.Document = mustDoc(t, "en", "<p>ok</p>", "")
			} else {
				d.Document, err = Parse([]byte(tc.document))
				require.NoError(t, err)
			}
			err = svc.SaveDraft(ctx, id, "en", d, nil)
			assert.Contains(t, validationCodes(t, err), tc.wantCode)

			row, published := readLocaleRow(t, tdb.DB, id, "en")
			require.True(t, published)
			assert.Equal(t, "Live title", row.Title)
			assert.NotNil(t, row.PublishedAt, "the live locale stays published")
			assert.Equal(t, before, readAnchor(t, tdb.DB, id), "the anchor is unchanged")
		})
	}
}

// TestPublishValidationRollsBack: a draft that fails publication validation is never published.
func TestPublishValidationRollsBack(t *testing.T) {
	tests := []struct {
		name     string
		summary  string
		document string
		wantCode string
	}{
		{"empty summary", "", `{"schema_version":1,"locale":"en","blocks":[{"id":"b","type":"richText","props":{"html":"<p>x</p>"}}]}`, "empty_value"},
		{"no blocks", "Summary", `{"schema_version":1,"locale":"en","blocks":[]}`, "no_blocks"},
		{"missing required props", "Summary", `{"schema_version":1,"locale":"en","blocks":[{"id":"f","type":"faq","props":{"heading":"F"}}]}`, "missing_field"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tdb := migratedDB(t)
			svc := NewService(tdb.DB)
			id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "publish-rollback", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
			require.NoError(t, err)

			d := LocaleDraft{Title: "Title", Summary: tc.summary}
			d.Document, err = Parse([]byte(tc.document))
			require.NoError(t, err)
			require.NoError(t, svc.SaveDraft(ctx, id, "en", d, nil), "drafts may be incomplete")

			err = svc.Publish(ctx, id, "en")
			assert.Contains(t, validationCodes(t, err), tc.wantCode)
			assert.True(t, readAnchor(t, tdb.DB, id).Status)
			row, published := readLocaleRow(t, tdb.DB, id, "en")
			assert.True(t, published)
			assert.Nil(t, row.PublishedAt)
		})
	}
}

// TestStoredSchemaVersionIsProtected: a stored locale whose schema_version this code does not know is never
// published, and never overwritten (which would silently downgrade it).
func TestStoredSchemaVersionIsProtected(t *testing.T) {
	tests := []struct {
		name      string
		published bool // publish before the schema is bumped
		action    func(t *testing.T, svc *Service, id int64) error
	}{
		{"draft save refused", false, func(t *testing.T, svc *Service, id int64) error {
			return svc.SaveDraft(context.Background(), id, "en", draft(t, "en", "Changed", "Changed"), nil)
		}},
		{"publish refused", false, func(t *testing.T, svc *Service, id int64) error {
			return svc.Publish(context.Background(), id, "en")
		}},
		{"live save refused", true, func(t *testing.T, svc *Service, id int64) error {
			return svc.SaveDraft(context.Background(), id, "en", draft(t, "en", "Changed", "Changed"), nil)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tdb := migratedDB(t)
			svc := NewService(tdb.DB)
			id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "schema-guard", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
			require.NoError(t, err)
			require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "Stored", "Stored summary"), nil))
			if tc.published {
				require.NoError(t, svc.Publish(ctx, id, "en"))
			}

			_, err = tdb.DB.NewRaw(`UPDATE post_locales SET schema_version = 2 WHERE post_id = ? AND locale = 'en'`, id).Exec(ctx)
			require.NoError(t, err)

			err = tc.action(t, svc, id)
			assert.Contains(t, validationCodes(t, err), CodeUnsupportedSchema)

			row, _ := readLocaleRow(t, tdb.DB, id, "en")
			assert.Equal(t, 2, row.SchemaVersion, "the stored version is not downgraded")
			assert.Equal(t, "Stored", row.Title, "the stored content is untouched")
			assert.Equal(t, tc.published, row.PublishedAt != nil)
		})
	}
}

// TestLegacyTranslationRules covers the classified legacy translation lifecycle and its refusals.
func TestLegacyTranslationRules(t *testing.T) {
	t.Run("unclassified legacy refuses every locale", func(t *testing.T) {
		ctx := context.Background()
		tdb := migratedDB(t)
		svc := NewService(tdb.DB)
		id := insertLegacy(t, tdb.DB, "plain-legacy", "Plain", nil, false)

		var se *StateError
		assert.True(t, errors.As(svc.SaveDraft(ctx, id, "en", draft(t, "en", "T", "S"), nil), &se))
	})

	t.Run("translation in the original locale is refused", func(t *testing.T) {
		ctx := context.Background()
		tdb := migratedDB(t)
		svc := NewService(tdb.DB)
		id := insertLegacy(t, tdb.DB, "same-locale", "Original", strPtr("ru"), false)

		var se *StateError
		assert.True(t, errors.As(svc.SaveDraft(ctx, id, "ru", draft(t, "ru", "T", "S"), nil), &se))
	})

	t.Run("hidden original refuses publication, draft allowed", func(t *testing.T) {
		ctx := context.Background()
		tdb := migratedDB(t)
		svc := NewService(tdb.DB)
		id := insertLegacy(t, tdb.DB, "hidden-original", "Original", strPtr("ru"), true)

		require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "T", "S"), nil))
		var se *StateError
		assert.True(t, errors.As(svc.Publish(ctx, id, "en"), &se))
		_, published := readLocaleRow(t, tdb.DB, id, "en")
		assert.True(t, published)
		row, _ := readLocaleRow(t, tdb.DB, id, "en")
		assert.Nil(t, row.PublishedAt)
		assert.True(t, readAnchor(t, tdb.DB, id).Status, "the legacy original stays hidden")
	})

	t.Run("ambiguous slug refuses the draft", func(t *testing.T) {
		ctx := context.Background()
		tdb := migratedDB(t)
		svc := NewService(tdb.DB)
		id := insertLegacy(t, tdb.DB, "ambiguous", "First", strPtr("ru"), false)
		insertLegacy(t, tdb.DB, "ambiguous", "Second", strPtr("ru"), false)

		var ce *ConflictError
		err := svc.SaveDraft(ctx, id, "en", draft(t, "en", "T", "S"), nil)
		require.True(t, errors.As(err, &ce))
		assert.Equal(t, CodeSlugAmbiguous, ce.Code)
		_, exists := readLocaleRow(t, tdb.DB, id, "en")
		assert.False(t, exists, "nothing is stored")
	})

	t.Run("duplicate appearing after drafting blocks publication", func(t *testing.T) {
		ctx := context.Background()
		tdb := migratedDB(t)
		svc := NewService(tdb.DB)
		id := insertLegacy(t, tdb.DB, "late-dup", "First", strPtr("ru"), false)
		require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "T", "S"), nil))
		insertLegacy(t, tdb.DB, "late-dup", "Second", strPtr("ru"), false)

		var ce *ConflictError
		require.True(t, errors.As(svc.Publish(ctx, id, "en"), &ce))
		assert.Equal(t, CodeSlugAmbiguous, ce.Code)
		row, _ := readLocaleRow(t, tdb.DB, id, "en")
		assert.Nil(t, row.PublishedAt)
	})

	t.Run("classified translation publishes and withdraws without touching the original", func(t *testing.T) {
		ctx := context.Background()
		tdb := migratedDB(t)
		svc := NewService(tdb.DB)
		repo := repository.NewArticleRepository(tdb.DB)
		id := insertLegacy(t, tdb.DB, "translated", "Original title", strPtr("ru"), false)

		require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "Translated title", "S"), nil))
		require.NoError(t, svc.Publish(ctx, id, "en"))

		live, err := repo.FindPublishedLocale(ctx, "translated", "en")
		require.NoError(t, err)
		assert.Equal(t, "Translated title", live.Title)
		res, err := repo.ResolveBySlug(ctx, "translated")
		require.NoError(t, err)
		assert.Equal(t, "/post/translated", *res.CanonicalPath)
		assert.Equal(t, []string{"en"}, localesOf(res)[1:], "the original link comes first, then the translation")

		anchor := readAnchor(t, tdb.DB, id)
		assert.Equal(t, "Original title", anchor.Title)
		assert.False(t, anchor.Status)

		require.NoError(t, svc.Unpublish(ctx, id, "en"))
		_, err = repo.FindPublishedLocale(ctx, "translated", "en")
		assert.ErrorIs(t, err, sql.ErrNoRows)
		assert.False(t, readAnchor(t, tdb.DB, id).Status, "the legacy original remains public")
	})
}

func TestDecodeDraftRefusesUnknownFields(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode string
	}{
		{"unknown top-level field", `{"title":"T","summary":"S","document":{},"publish_at":"2026-01-01"}`, CodeUnknownField},
		{"title with the wrong type", `{"title":5,"summary":"S","document":{}}`, CodeInvalidType},
		{"missing document", `{"title":"T","summary":"S"}`, CodeMissingField},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeDraft([]byte(tc.body))
			assert.Contains(t, validationCodes(t, err), tc.wantCode)
		})
	}
}

func TestDecodeDraftKeepsUnknownDocumentFieldsForValidation(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "unknown-doc", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)

	d, err := DecodeDraft([]byte(`{"title":"T","summary":"S","document":{"schema_version":1,"locale":"en","bogus":1,` +
		`"blocks":[{"id":"b","type":"richText","props":{"html":"<p>x</p>"}}]}}`))
	require.NoError(t, err)
	assert.Contains(t, validationCodes(t, svc.SaveDraft(ctx, id, "en", d, nil)), CodeUnknownField)
}

func TestVerificationWarnings(t *testing.T) {
	tests := []struct {
		name      string
		enDate    string
		wantCount int
	}{
		{"diverging dates warn", "2026-10-01", 1},
		{"equal dates are quiet", "2026-10-29", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tdb := migratedDB(t)
			svc := NewService(tdb.DB)
			id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "dates-" + tc.enDate, PrimaryLocale: "ru", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
			require.NoError(t, err)

			for locale, date := range map[string]string{"ru": "2026-10-29", "en": tc.enDate} {
				require.NoError(t, svc.SaveDraft(ctx, id, locale,
					LocaleDraft{Title: locale, Summary: "S", Document: mustDoc(t, locale, "<p>x</p>", date)}, nil))
				require.NoError(t, svc.Publish(ctx, id, locale))
			}

			warnings, err := svc.VerificationWarnings(ctx, id)
			require.NoError(t, err)
			assert.Len(t, warnings, tc.wantCount)
		})
	}
}

func TestReadLocaleReturnsCurrentDraft(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "editor-read", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)

	want := draft(t, "en", "Stored title", "Stored summary")
	require.NoError(t, svc.SaveDraft(ctx, id, "en", want, nil))

	view, err := svc.ReadLocale(ctx, id, "en")
	require.NoError(t, err)
	assert.Equal(t, "Stored title", view.Draft.Title)
	assert.Equal(t, "Stored summary", view.Draft.Summary)
	got, err := Encode(view.Draft.Document)
	require.NoError(t, err)
	expected, err := Encode(Normalize(want.Document))
	require.NoError(t, err)
	assert.JSONEq(t, string(expected), string(got), "the document comes back intact")

	_, err = svc.ReadLocale(ctx, id, "ru")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestConcurrentPublishKeepsTheAnchorConsistent(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)
	repo := repository.NewArticleRepository(tdb.DB)

	id, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "race", PrimaryLocale: "ru", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
	require.NoError(t, err)
	require.NoError(t, svc.SaveDraft(ctx, id, "ru", draft(t, "ru", "RU title", "RU summary"), nil))
	require.NoError(t, svc.SaveDraft(ctx, id, "en", draft(t, "en", "EN title", "EN summary"), nil))

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, loc := range []string{"ru", "en"} {
		wg.Add(1)
		go func(loc string) {
			defer wg.Done()
			errs <- svc.Publish(ctx, id, loc)
		}(loc)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	res, err := repo.ResolveBySlug(ctx, "race")
	require.NoError(t, err)
	assert.Len(t, res.Locales, 2)
	anchor := readAnchor(t, tdb.DB, id)
	assert.Equal(t, "RU title", anchor.Title, "the primary locale wins the card, whatever the order")
	assert.False(t, anchor.Status)
}

func TestConcurrentCreateAnchorHasOneWinner(t *testing.T) {
	ctx := context.Background()
	tdb := migratedDB(t)
	svc := NewService(tdb.DB)

	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.CreateAnchor(ctx, AnchorInput{Slug: "one-slug", PrimaryLocale: "en", WorkingTitle: "W", AuthorID: seedAuthor(t, tdb.DB)})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	winners := 0
	for err := range errs {
		var ce *ConflictError
		switch {
		case err == nil:
			winners++
		case errors.As(err, &ce) && ce.Code == CodeSlugTaken:
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	assert.Equal(t, 1, winners)
}

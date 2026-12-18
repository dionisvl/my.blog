package admin

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/handler"
	"api-go/internal/repository"
)

// legalSession signs in an administrator on a fresh migrated database that holds the required privacy text in both
// locales.
func legalSession(t *testing.T) (*Server, *client, *bun.DB) {
	t.Helper()
	db := migratedDB(t).DB
	_, err := db.NewRaw(`INSERT INTO legal_documents (slug, locale, title, body_md) VALUES
		('privacy', 'ru', 'Политика конфиденциальности', 'Текст.'), ('privacy', 'en', 'Privacy Policy', 'Text.')`).
		Exec(context.Background())
	require.NoError(t, err)
	seedUser(t, db, seed{"legal@ok.test", "correct-horse-legal", "$2a$", true})
	srv := newTestServer(t, db)
	c := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, c.login("legal@ok.test", "correct-horse-legal").Code)
	return srv, c, db
}

// legalCreateDoc posts the create form.
func legalCreateDoc(c *client, slug, locale, title, body string) *httptest.ResponseRecorder {
	return c.send(http.MethodPost, "/admin/documents", url.Values{"csrf_token": {c.csrf("/admin/documents/new")},
		"slug": {slug}, "locale": {locale}, "title": {title}, "body_md": {body}}, nil)
}

// legalSaveDoc posts the edit form of one document. The token comes from the list page, which exists even when the
// document does not.
func legalSaveDoc(c *client, slug, locale, title, body string) *httptest.ResponseRecorder {
	return c.send(http.MethodPost, legalPath(slug, locale),
		url.Values{"csrf_token": {c.csrf("/admin/documents")}, "title": {title}, "body_md": {body}}, nil)
}

func legalCount(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM legal_documents`).Scan(context.Background(), &n))
	return n
}

// legalSetStored writes a known title, text and change time into the test database.
func legalSetStored(t *testing.T, db *bun.DB, slug, locale, title, body string) {
	t.Helper()
	_, err := db.NewRaw(`UPDATE legal_documents SET title = ?, body_md = ?, version = 1,
		updated_at = '2026-01-01 00:00:00+00' WHERE slug = ? AND locale = ?`, title, body, slug, locale).Exec(context.Background())
	require.NoError(t, err)
}

// legalUpdatedAt returns the stored change time as text, and whether it is later than the seeded one.
func legalUpdatedAt(t *testing.T, db *bun.DB, slug, locale string) (string, bool) {
	t.Helper()
	var text string
	var later bool
	require.NoError(t, db.NewRaw(`SELECT updated_at::text, updated_at > '2026-01-01 00:00:00+00'::timestamptz
		FROM legal_documents WHERE slug = ? AND locale = ?`, slug, locale).Scan(context.Background(), &text, &later))
	return text, later
}

type legalPublicDoc struct {
	Title   string `json:"title"`
	BodyMD  string `json:"body_md"`
	Version int    `json:"version"`
}

// legalPublic reads a document through the public handler, the route the site uses.
func legalPublic(t *testing.T, db *bun.DB, slug, locale string) (int, legalPublicDoc) {
	t.Helper()
	h := handler.NewLegalDocumentHandler(repository.NewLegalDocumentRepository(db), slog.New(slog.NewTextHandler(io.Discard, nil)))
	router := chi.NewRouter()
	router.Get("/api/legal/{slug}", h.ServeHTTP)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/legal/"+slug+"?lang="+locale, nil))
	var doc legalPublicDoc
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &doc))
	}
	return rec.Code, doc
}

// A key that breaks the format or names an unknown locale is refused, and a key that exists is never overwritten.
func TestLegalKeyValidationAndDuplicates(t *testing.T) {
	_, c, db := legalSession(t)
	invalid := []struct {
		slug, locale string
	}{
		{"Bad Slug", "ru"}, {"-start", "ru"}, {"end-", "en"}, {"a--b", "ru"}, {"", "ru"},
		{strings.Repeat("a", 65), "ru"}, {"terms", "fr"},
	}
	for _, tc := range invalid {
		before := legalCount(t, db)
		rec := legalCreateDoc(c, tc.slug, tc.locale, "Title", "Text")
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "%q %q", tc.slug, tc.locale)
		assert.True(t, strings.Contains(rec.Body.String(), msgLegalSlug) || strings.Contains(rec.Body.String(), msgLegalLocale),
			"%q %q: the form names the field", tc.slug, tc.locale)
		assert.Equal(t, before, legalCount(t, db), "%q %q: nothing is written", tc.slug, tc.locale)
	}

	t.Run("an existing key is refused and its text is kept", func(t *testing.T) {
		before := legalCount(t, db)
		rec := legalCreateDoc(c, "privacy", "ru", "Чужой заголовок", "Чужой текст")
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assert.Contains(t, rec.Body.String(), msgLegalDuplicate)
		assert.Equal(t, before, legalCount(t, db))
		code, doc := legalPublic(t, db, "privacy", "ru")
		require.Equal(t, http.StatusOK, code)
		assert.NotEqual(t, "Чужой заголовок", doc.Title)
	})
}

// A locale with no row is absent: the public read says so, the edit and save do not create it, and a create adds it.
func TestLegalCreatePublicReadAndAbsentLocale(t *testing.T) {
	_, c, db := legalSession(t)

	code, _ := legalPublic(t, db, "terms", "ru")
	assert.Equal(t, http.StatusNotFound, code, "no document before the create")

	assert.Equal(t, http.StatusNotFound, c.send(http.MethodGet, legalPath("terms", "en"), nil, nil).Code,
		"the edit page of a missing translation is not found")
	before := legalCount(t, db)
	assert.Equal(t, http.StatusNotFound, legalSaveDoc(c, "terms", "en", "Тест", "Text").Code,
		"a save to a missing translation does not create it")
	assert.Equal(t, before, legalCount(t, db))

	rec := legalCreateDoc(c, "terms", "ru", "Условия", "Первый абзац.\r\n\r\nВторой абзац.")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/admin/documents/terms/ru?saved=1", rec.Header().Get("Location"))
	code, doc := legalPublic(t, db, "terms", "ru")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Условия", doc.Title)
	assert.Equal(t, "Первый абзац.\n\nВторой абзац.", doc.BodyMD, "CRLF is stored as LF")
	assert.Equal(t, 1, doc.Version)

	code, _ = legalPublic(t, db, "terms", "en")
	assert.Equal(t, http.StatusNotFound, code, "the other locale stays absent: no fallback")

	require.Equal(t, http.StatusSeeOther, legalCreateDoc(c, "terms", "en", "Terms", "Text").Code)
	code, doc = legalPublic(t, db, "terms", "en")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Terms", doc.Title)
}

// The version and the change time move only when the title or the text really changes.
func TestLegalEditBumpsVersionOnlyOnRealChange(t *testing.T) {
	cases := []struct {
		name, title, body string
		changed           bool
	}{
		{"same text with CRLF and a padded title", "  Политика  ", "Первый абзац.\r\n\r\nВторой абзац.", false},
		{"changed text", "Политика", "Новый текст.\r\n\r\n[Связь](mailto:info@example.com)", true},
		{"changed title only", "Новая политика", "Первый абзац.\n\nВторой абзац.", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c, db := legalSession(t)
			legalSetStored(t, db, "privacy", "ru", "Политика", "Первый абзац.\n\nВторой абзац.")
			seededText, _ := legalUpdatedAt(t, db, "privacy", "ru")

			rec := legalSaveDoc(c, "privacy", "ru", tc.title, tc.body)
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
			updated, later := legalUpdatedAt(t, db, "privacy", "ru")
			code, doc := legalPublic(t, db, "privacy", "ru")
			require.Equal(t, http.StatusOK, code)

			if tc.changed {
				assert.Equal(t, "/admin/documents/privacy/ru?saved=1", rec.Header().Get("Location"))
				assert.Equal(t, 2, doc.Version)
				assert.True(t, later, "the change time moved forward")
				assert.NotEqual(t, seededText, updated)
				assert.NotContains(t, doc.BodyMD, "\r", "the stored text has LF line breaks")
				return
			}
			assert.Equal(t, "/admin/documents/privacy/ru?unchanged=1", rec.Header().Get("Location"))
			assert.Equal(t, 1, doc.Version, "no real change keeps the version")
			assert.Equal(t, seededText, updated, "no real change keeps the change time")
			assert.False(t, later)
			assert.Equal(t, "Первый абзац.\n\nВторой абзац.", doc.BodyMD)
		})
	}
}

// The textarea keeps the stored leading newline and escapes the Markdown, which is untrusted text.
func TestLegalTextareaKeepsLeadingNewlineAndEscapes(t *testing.T) {
	_, c, db := legalSession(t)
	legalSetStored(t, db, "privacy", "ru", "Политика", "\nСтрока <b>x</b> & \"y\"\r\nВторая")

	body := c.send(http.MethodGet, legalPath("privacy", "ru"), nil, nil).Body.String()
	assert.Contains(t, body, `rows="24" spellcheck="false">`+"\n"+"\nСтрока &lt;b&gt;x&lt;/b&gt; &amp; &#34;y&#34;\r\nВторая")
	assert.NotContains(t, body, "<b>x</b>")
}

// The required privacy texts in both locales cannot be deleted: the confirmation has no button and the server refuses.
func TestLegalRequiredDocumentsCannotBeDeleted(t *testing.T) {
	for _, locale := range []string{"ru", "en"} {
		t.Run("privacy "+locale, func(t *testing.T) {
			_, c, db := legalSession(t)
			path := legalPath("privacy", locale)

			confirm := c.send(http.MethodGet, path+"/delete", nil, nil)
			require.Equal(t, http.StatusOK, confirm.Code)
			assert.Contains(t, confirm.Body.String(), "cannot be deleted")
			assert.NotContains(t, confirm.Body.String(), "btn-danger")

			rec := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf("/admin/documents")}}, nil)
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			assert.Contains(t, rec.Body.String(), msgLegalRequired)
			code, _ := legalPublic(t, db, "privacy", locale)
			assert.Equal(t, http.StatusOK, code, "the public text is still there")

			rec = legalSaveDoc(c, "privacy", locale, "Политика обновлена", "Текст.")
			assert.Equal(t, http.StatusSeeOther, rec.Code, "a required document can still be edited")
		})
	}
}

// An optional document is removed only after the confirmation and a valid token, and its public read then fails.
func TestLegalOptionalDeleteIsConfirmedAndRemovesPublicRead(t *testing.T) {
	_, c, db := legalSession(t)
	require.Equal(t, http.StatusSeeOther, legalCreateDoc(c, "terms", "ru", "Условия", "Text").Code)
	path := legalPath("terms", "ru")

	confirm := c.send(http.MethodGet, path+"/delete", nil, nil)
	require.Equal(t, http.StatusOK, confirm.Code)
	assert.Contains(t, confirm.Body.String(), "Условия")
	assert.Contains(t, confirm.Body.String(), `action="/admin/documents/terms/ru/delete"`)

	refused := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, refused.Code)
	code, _ := legalPublic(t, db, "terms", "ru")
	assert.Equal(t, http.StatusOK, code, "a refused delete removes nothing")

	rec := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf(path + "/delete")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/admin/documents?deleted=1", rec.Header().Get("Location"))
	code, _ = legalPublic(t, db, "terms", "ru")
	assert.Equal(t, http.StatusNotFound, code, "the public read no longer finds the deleted document")
}

// Every route needs a signed-in administrator, every change needs a valid token, and a cross-origin post is refused.
func TestLegalAuthorizationAndCSRF(t *testing.T) {
	srv, c, db := legalSession(t)
	require.Equal(t, http.StatusSeeOther, legalCreateDoc(c, "terms", "ru", "Условия", "Text").Code)
	before := legalCount(t, db)
	anon := newClient(t, srv.Handler())

	for _, p := range []string{"/admin/documents", "/admin/documents/new", legalPath("privacy", "ru"),
		legalPath("terms", "ru") + "/delete"} {
		rec := anon.send(http.MethodGet, p, nil, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, p)
		assert.Equal(t, "/admin/login", rec.Header().Get("Location"), p)
	}
	rec := anon.send(http.MethodPost, "/admin/documents", url.Values{"csrf_token": {"x"}, "slug": {"anon"},
		"locale": {"ru"}, "title": {"Чужой"}, "body_md": {"Чужой"}}, nil)
	assert.Equal(t, "/admin/login", rec.Header().Get("Location"))

	rec = c.send(http.MethodPost, "/admin/documents", url.Values{"csrf_token": {"wrong"}, "slug": {"wrong"},
		"locale": {"ru"}, "title": {"Подложный"}, "body_md": {"Text"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = c.send(http.MethodPost, legalPath("terms", "ru"), url.Values{"csrf_token": {"wrong"}, "title": {"Изменён"},
		"body_md": {"Другой"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = c.send(http.MethodPost, legalPath("terms", "ru")+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = legalSaveDoc(c, "terms", "ru", "Изменён", "Другой")
	require.Equal(t, http.StatusSeeOther, rec.Code)
	rec = c.send(http.MethodPost, legalPath("terms", "ru"), url.Values{"csrf_token": {c.csrf(legalPath("terms", "ru"))},
		"title": {"Чужой источник"}, "body_md": {"Другой"}}, map[string]string{"Origin": "https://evil.example"})
	assert.Equal(t, http.StatusForbidden, rec.Code, "a cross-origin save is refused")

	assert.Equal(t, before, legalCount(t, db), "refused requests remove and add nothing")
	stored, err := legalLoad(context.Background(), db, "terms", "ru", false)
	require.NoError(t, err)
	assert.Equal(t, "Изменён", stored.Title)
}

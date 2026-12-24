package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/model"
	"api-go/internal/repository"
)

const editorDoc = `{"schema_version":1,"locale":"ru","blocks":[{"id":"body","type":"richText","props":{"html":"<p>Body text</p>"}}]}`

// editorSession logs in a seeded administrator against a fresh database.
func editorSession(t *testing.T) (*client, *bun.DB, int64) {
	t.Helper()
	db := migratedDB(t).DB
	seedUser(t, db, seed{"editor@ok.test", "correct-horse-editor", "$2a$", true})
	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("editor@ok.test", "correct-horse-editor").Code)

	var adminID int64
	require.NoError(t, db.NewRaw(`SELECT id FROM users WHERE email = ?`, "editor@ok.test").Scan(context.Background(), &adminID))
	return c, db, adminID
}

// createArticle creates a hidden anchor through the form and returns its id.
func createArticle(t *testing.T, c *client, slug string) int64 {
	t.Helper()
	tok := c.csrf("/admin/articles/new")
	// The slug is generated from the title, so a title equal to the test slug gives that slug.
	rec := c.send(http.MethodPost, "/admin/articles",
		url.Values{"primary_locale": {"ru"}, "title": {slug}, "csrf_token": {tok}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	loc := rec.Header().Get("Location")
	require.True(t, strings.HasPrefix(loc, "/admin/articles/"), loc)
	id, err := strconv.ParseInt(strings.Split(strings.TrimPrefix(loc, "/admin/articles/"), "/")[0], 10, 64)
	require.NoError(t, err)
	return id
}

// saveRU posts the RU editor form. The document is sent as the browser would send it.
func saveRU(c *client, id int64, title, document string) *http.Response {
	tok := c.csrf("/admin/articles/" + strconv.FormatInt(id, 10) + "/ru")
	return c.send(http.MethodPost, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru",
		url.Values{"title": {title}, "summary": {"Summary"}, "meta_title": {""}, "meta_description": {""},
			"document": {document}, "csrf_token": {tok}}, nil).Result()
}

func TestArticleEditorAuthorizationAndCSRF(t *testing.T) {
	c, db, _ := editorSession(t)
	id := createArticle(t, c, "guarded")

	anon := newClient(t, newTestServer(t, db).Handler())
	tests := []struct {
		name string
		run  func() *http.Response
	}{
		{"anonymous create is redirected to login", func() *http.Response {
			return anon.send(http.MethodPost, "/admin/articles", url.Values{"slug": {"anon"}}, nil).Result()
		}},
		{"anonymous edit is redirected to login", func() *http.Response {
			return anon.send(http.MethodGet, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru", nil, nil).Result()
		}},
		{"save without a CSRF token is forbidden", func() *http.Response {
			return c.send(http.MethodPost, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru",
				url.Values{"title": {"Overwritten"}, "document": {editorDoc}}, nil).Result()
		}},
		{"publish with a wrong CSRF token is forbidden", func() *http.Response {
			return c.send(http.MethodPost, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru/publish",
				url.Values{"csrf_token": {"wrong"}}, nil).Result()
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := tc.run()
			if strings.Contains(tc.name, "anonymous") {
				assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
				assert.Equal(t, "/admin/login", resp.Header.Get("Location"))
			} else {
				assert.Equal(t, http.StatusForbidden, resp.StatusCode)
			}
		})
	}

	var status bool
	require.NoError(t, db.NewRaw(`SELECT status FROM posts WHERE id = ?`, id).Scan(context.Background(), &status))
	assert.True(t, status, "refused requests change nothing: the anchor stays hidden")
	var n int
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM post_locales WHERE post_id = ?`, id).Scan(context.Background(), &n))
	assert.Zero(t, n, "refused saves store nothing")
}

func TestArticleEditorCreatesHiddenAnchorAndLinksFromDashboard(t *testing.T) {
	c, db, _ := editorSession(t)
	id := createArticle(t, c, "hidden-anchor")

	var status bool
	require.NoError(t, db.NewRaw(`SELECT status FROM posts WHERE id = ?`, id).Scan(context.Background(), &status))
	assert.True(t, status, "creation is hidden")

	body := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()
	assert.Contains(t, body, "/admin/articles/new")
	assert.Contains(t, body, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru")
}

func TestArticleEditorUnknownSchemaIsReadOnly(t *testing.T) {
	c, db, _ := editorSession(t)
	id := createArticle(t, c, "future-schema")
	require.Equal(t, http.StatusSeeOther, saveRU(c, id, "Stored", editorDoc).StatusCode)

	_, err := db.NewRaw(`UPDATE post_locales SET schema_version = 2 WHERE post_id = ?`, id).Exec(context.Background())
	require.NoError(t, err)

	page := c.send(http.MethodGet, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru", nil, nil)
	require.Equal(t, http.StatusOK, page.Code)
	assert.Contains(t, page.Body.String(), "Unsupported schema version")
	assert.Contains(t, page.Body.String(), `<button type="submit" disabled>`, "the save button is disabled")

	resp := saveRU(c, id, "Overwritten", editorDoc)
	assert.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)

	view, err := article.NewService(db).ReadLocale(context.Background(), id, "ru")
	require.NoError(t, err)
	assert.Equal(t, "Stored", view.Draft.Title, "the future-version content is not overwritten")
	assert.Equal(t, 2, view.SchemaVersion)
}

func TestArticleEditorMetadataOnlySaveKeepsTheDocument(t *testing.T) {
	c, db, adminID := editorSession(t)
	id := createArticle(t, c, "metadata-only")
	require.Equal(t, http.StatusSeeOther, saveRU(c, id, "First", editorDoc).StatusCode)

	svc := article.NewService(db)
	before, err := svc.ReadLocale(context.Background(), id, "ru")
	require.NoError(t, err)
	beforeJSON, err := article.Encode(before.Draft.Document)
	require.NoError(t, err)
	beforeSearch := searchTextOf(t, db, id)

	require.Equal(t, http.StatusSeeOther, saveRU(c, id, "Second", editorDoc).StatusCode)

	after, err := svc.ReadLocale(context.Background(), id, "ru")
	require.NoError(t, err)
	afterJSON, err := article.Encode(after.Draft.Document)
	require.NoError(t, err)
	assert.Equal(t, "Second", after.Draft.Title)
	assert.JSONEq(t, string(beforeJSON), string(afterJSON), "a metadata-only save leaves the blocks untouched")
	assert.Equal(t, beforeSearch, searchTextOf(t, db, id), "search text follows the document, which did not change")

	var createdBy int64
	require.NoError(t, db.NewRaw(`SELECT created_by FROM post_locales WHERE post_id = ?`, id).Scan(context.Background(), &createdBy))
	assert.Equal(t, adminID, createdBy, "the author of the first save is kept")
}

func searchTextOf(t *testing.T, db *bun.DB, id int64) string {
	t.Helper()
	var text string
	require.NoError(t, db.NewRaw(`SELECT search_text FROM post_locales WHERE post_id = ?`, id).Scan(context.Background(), &text))
	return text
}

func TestArticleEditorPublishAndWithdrawOneLanguage(t *testing.T) {
	c, db, _ := editorSession(t)
	id := createArticle(t, c, "publish-flow")
	require.Equal(t, http.StatusSeeOther, saveRU(c, id, "Public title", editorDoc).StatusCode)

	repo := repository.NewArticleRepository(db)
	_, err := repo.FindPublishedLocale(context.Background(), "publish-flow", "ru")
	require.Error(t, err, "a saved draft is not public")

	tok := c.csrf("/admin/articles/" + strconv.FormatInt(id, 10) + "/ru")
	resp := c.send(http.MethodPost, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru/publish",
		url.Values{"csrf_token": {tok}}, nil)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Contains(t, resp.Header().Get("Location"), "published=1")

	live, err := repo.FindPublishedLocale(context.Background(), "publish-flow", "ru")
	require.NoError(t, err)
	assert.Equal(t, "Public title", live.Title)

	resp = c.send(http.MethodPost, "/admin/articles/"+strconv.FormatInt(id, 10)+"/ru/withdraw",
		url.Values{"csrf_token": {tok}}, nil)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Contains(t, resp.Header().Get("Location"), "withdrawn=1")
	_, err = repo.FindPublishedLocale(context.Background(), "publish-flow", "ru")
	assert.Error(t, err, "a withdrawn locale is not public")
}

func TestArticleEditorKeepsRefusedTextOnTheForm(t *testing.T) {
	c, _, _ := editorSession(t)
	id := createArticle(t, c, "retained")

	resp := saveRU(c, id, "Keep me typing", `{"schema_version":1,"locale":"ru","bogus":true,"blocks":[]}`)
	assert.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)
	body := readBody(t, resp)
	assert.Contains(t, body, "Keep me typing", "the refused title stays in the form")
	assert.Contains(t, body, "bogus", "the refused document stays in the form")

	resp = saveRU(c, id, "Broken JSON", "{not json")
	assert.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)
	assert.Contains(t, readBody(t, resp), "Broken JSON")
}

// A title that yields no slug is refused, and the typed title stays on the form.
func TestArticleEditorRefusesTitleThatMakesNoSlug(t *testing.T) {
	c, _, _ := editorSession(t)
	tok := c.csrf("/admin/articles/new")
	rec := c.send(http.MethodPost, "/admin/articles",
		url.Values{"primary_locale": {"ru"}, "title": {"!!!"}, "csrf_token": {tok}}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), "The title cannot produce a slug.")
	assert.Contains(t, rec.Body.String(), `value="!!!"`)
}

var csrfFieldRe = regexp.MustCompile(`name="csrf_token" value="([^"]*)"`)

// assertFormTokens checks every csrf_token field of a page, not only the first. A form without the session token
// is refused on submit, so each field must carry it. A field without a value attribute breaks the count.
func assertFormTokens(t *testing.T, body, want string) {
	t.Helper()
	fields := strings.Count(body, `name="csrf_token"`)
	require.NotZero(t, fields, "page has no csrf_token field")
	matches := csrfFieldRe.FindAllStringSubmatch(body, -1)
	require.Len(t, matches, fields, "every csrf_token field has a value attribute")
	for _, m := range matches {
		assert.Equal(t, want, m[1], "a form carries the session token")
	}
}

func TestEveryFormCarriesTheSessionToken(t *testing.T) {
	c, db, _ := editorSession(t)
	id := createArticle(t, c, "tokens")
	base := "/admin/articles/" + strconv.FormatInt(id, 10)
	want := c.csrf("/admin/")

	for _, path := range []string{"/admin/", "/admin/articles/new", base + "/ru", base + "/en"} {
		t.Run("GET "+path, func(t *testing.T) {
			assertFormTokens(t, c.send(http.MethodGet, path, nil, nil).Body.String(), want)
		})
	}

	t.Run("create refused by validation", func(t *testing.T) {
		rec := c.send(http.MethodPost, "/admin/articles",
			url.Values{"primary_locale": {"ru"}, "title": {"!!!"}, "csrf_token": {want}}, nil)
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assertFormTokens(t, rec.Body.String(), want)
	})
	t.Run("create with a wrong token", func(t *testing.T) {
		rec := c.send(http.MethodPost, "/admin/articles",
			url.Values{"slug": {"x"}, "primary_locale": {"ru"}, "title": {"T"}, "csrf_token": {"wrong"}}, nil)
		require.Equal(t, http.StatusForbidden, rec.Code)
		assertFormTokens(t, rec.Body.String(), want)
	})
	t.Run("save refused by the JSON check", func(t *testing.T) {
		resp := saveRU(c, id, "T", "{not json")
		require.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)
		assertFormTokens(t, readBody(t, resp), want)
	})
	t.Run("save with a wrong token", func(t *testing.T) {
		rec := c.send(http.MethodPost, base+"/ru",
			url.Values{"title": {"T"}, "document": {editorDoc}, "csrf_token": {"wrong"}}, nil)
		require.Equal(t, http.StatusForbidden, rec.Code)
		assertFormTokens(t, rec.Body.String(), want)
	})
	t.Run("publish with a wrong token", func(t *testing.T) {
		rec := c.send(http.MethodPost, base+"/ru/publish", url.Values{"csrf_token": {"wrong"}}, nil)
		require.Equal(t, http.StatusForbidden, rec.Code)
		assertFormTokens(t, rec.Body.String(), want)
	})
	t.Run("sign-in failure", func(t *testing.T) {
		anon := newClient(t, newTestServer(t, db).Handler())
		anonWant := anon.csrf("/admin/login")
		rec := anon.login("nobody@ok.test", "wrong-password")
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		assertFormTokens(t, rec.Body.String(), anonWant)
	})
}

func TestArticleEditorSnippetFallbacksMatchThePublicPage(t *testing.T) {
	tests := []struct {
		name                string
		locale              string
		title, summary      string
		metaTitle, metaDesc string
		wantTitle, wantDesc string
	}{
		{"SEO fields win", "ru", "Title", "Summary", "Meta", "Desc", "Meta - Web3 Блог", "Desc"},
		{"article title and summary are the fallbacks", "ru", "Title", "Summary", "", "", "Title - Web3 Блог", "Summary"},
		{"whitespace-only description falls back to the site default", "en", "Title", "Summary", "", "   ",
			"Title - Web3 Blog", previewByLocale[model.LocaleEN].Description},
		{"no title shows the placeholder", "ru", "", "", "", "", previewByLocale[model.LocaleRU].NoTitle,
			previewByLocale[model.LocaleRU].Description},
		{"description is trimmed", "en", "T", "S", "", "  padded  ", "T - Web3 Blog", "padded"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := editorData{Locale: tc.locale, FTitle: tc.title, FSummary: tc.summary,
				FMetaTitle: tc.metaTitle, FMetaDesc: tc.metaDesc}
			s := d.Snippet()
			assert.Equal(t, tc.wantTitle, s.Title)
			assert.Equal(t, tc.wantDesc, s.Description)
		})
	}
}

// Hostile SEO text is escaped in the preview and stays inside the collapsed SEO block; the page config carries
// only the site copy, not the author's text.
func TestArticleEditorSearchPreviewIsEscapedAndUnderSEO(t *testing.T) {
	c, _, _ := editorSession(t)
	id := createArticle(t, c, "preview-seo")
	path := "/admin/articles/" + strconv.FormatInt(id, 10) + "/ru"

	resp := c.send(http.MethodPost, path, url.Values{
		"csrf_token": {c.csrf(path)}, "title": {"Title"}, "summary": {"Сводка"},
		"meta_title": {"<b>Мета</b>"}, "meta_description": {""}, "document": {editorDoc},
	}, nil)
	require.Equal(t, http.StatusSeeOther, resp.Code, resp.Body.String())

	body := c.send(http.MethodGet, path, nil, nil).Body.String()
	assert.Contains(t, body, `<p class="snippet-url">/ru/post/preview-seo</p>`)
	assert.Contains(t, body, `id="snip-title">&lt;b&gt;Мета&lt;/b&gt; - Web3 Блог</p>`, "the SEO title is escaped")
	assert.Contains(t, body, `id="snip-desc">Сводка</p>`, "an empty SEO description falls back to the summary")
	assert.NotContains(t, body, "<b>Мета</b>", "no raw markup from the metadata reaches the page")
	assert.Contains(t, body, `"suffix":"Web3 Блог"`)

	details := strings.Index(body, `<details class="ed-fold">`)
	title := strings.Index(body, `id="snip-title"`)
	closing := strings.Index(body, "</details>")
	require.NotEqual(t, -1, details)
	assert.Less(t, details, title, "the preview is inside the SEO block")
	assert.Less(t, title, closing, "the preview is inside the SEO block")
}

// postRaw posts an undecoded form body with the session cookies, as a hand-written client would.
func postRaw(c *client, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, testOrigin+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", testOrigin)
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

func TestArticleEditorRefusesMalformedAndOversizeForms(t *testing.T) {
	c, db, _ := editorSession(t)
	id := createArticle(t, c, "bad-body")
	path := "/admin/articles/" + strconv.FormatInt(id, 10) + "/ru"
	tok := c.csrf(path)

	// A valid token at the start does not make a broken body acceptable.
	malformed := postRaw(c, path, "csrf_token="+url.QueryEscape(tok)+"&title=%zz&document="+url.QueryEscape(editorDoc))
	assert.Equal(t, http.StatusBadRequest, malformed.Code, malformed.Body.String())

	oversize := c.send(http.MethodPost, path,
		url.Values{"csrf_token": {tok}, "document": {strings.Repeat("a", maxEditorBodyBytes)}}, nil)
	assert.Equal(t, http.StatusRequestEntityTooLarge, oversize.Code, oversize.Body.String())

	var n int
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM post_locales WHERE post_id = ?`, id).Scan(context.Background(), &n))
	assert.Zero(t, n, "refused bodies store nothing")
}

func TestArticleEditorNewLocaleStartsWithOneRichTextBlock(t *testing.T) {
	c, _, _ := editorSession(t)
	id := createArticle(t, c, "one-block")

	body := c.send(http.MethodGet, "/admin/articles/"+strconv.FormatInt(id, 10)+"/en", nil, nil).Body.String()
	assert.Equal(t, 1, strings.Count(body, `"type":"richText"`))
	assert.NotContains(t, body, `"blocks":[]`)
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}

package admin

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

// legacyPart is one text field of a legacy form. A tag is sent once per tag, so the fields are a list.
type legacyPart struct {
	name, value string
}

// legacyPost sends the legacy form as multipart, optionally with a cover file.
func legacyPost(t *testing.T, c *client, path string, parts []legacyPart, file []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, p := range parts {
		require.NoError(t, mw.WriteField(p.name, p.value))
	}
	if file != nil {
		fw, err := mw.CreateFormFile("cover", "cover.bin")
		require.NoError(t, err)
		_, err = fw.Write(file)
		require.NoError(t, err)
	}
	require.NoError(t, mw.Close())
	req := httptest.NewRequest(http.MethodPost, testOrigin+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", testOrigin)
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

// legacyFields is the minimum valid form: the token, a title, an author and the text fields.
func legacyFields(token string, author int64, title, content string) []legacyPart {
	return []legacyPart{
		{"csrf_token", token}, {"title", title}, {"author_id", strconv.FormatInt(author, 10)},
		{"description", ""}, {"content", content},
	}
}

// insertLegacyPost writes a legacy post directly, so tests control the stored bytes.
func insertLegacyPost(t *testing.T, db *bun.DB, slug, title, content string, author int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`INSERT INTO posts (title, slug, content, status, is_featured, user_id, created_at, updated_at)
		VALUES (?, ?, ?, FALSE, FALSE, ?, now(), now()) RETURNING id`, title, slug, content, author).Scan(context.Background(), &id))
	return id
}

func legacyAuthor(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM users WHERE email = ?`, "cover@ok.test").Scan(context.Background(), &id))
	return id
}

func postSlug(t *testing.T, db *bun.DB, id int64) string {
	t.Helper()
	var slug string
	require.NoError(t, db.NewRaw(`SELECT slug FROM posts WHERE id = ?`, id).Scan(context.Background(), &slug))
	return slug
}

func postExists(t *testing.T, db *bun.DB, id int64) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.NewRaw(`SELECT EXISTS (SELECT 1 FROM posts WHERE id = ?)`, id).Scan(context.Background(), &ok))
	return ok
}

// browserBreaks is what a browser sends for a textarea: every line break becomes CRLF.
var browserBreaks = strings.NewReplacer("\r\n", "\r\n", "\r", "\r\n", "\n", "\r\n")

func TestLegacyCreateGeneratesTheSlugFromTheTitle(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	ctx := context.Background()

	rec := c.send(http.MethodGet, "/admin/posts/new", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), `name="slug"`, "a new post has no typed slug")

	tok := c.csrf("/admin/posts/new")
	parts := append(legacyFields(tok, author, "Привет мир", "<p>Text</p>"),
		legacyPart{"created_at", "2026-02-03T10:30"}, legacyPart{"original_locale", "ru"}, legacyPart{"hidden", "1"})
	rec = legacyPost(t, c, "/admin/posts", parts, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "privet-mir").Scan(ctx, &id))
	assert.Equal(t, "/admin/posts/"+strconv.FormatInt(id, 10)+"/edit?saved=1", rec.Header().Get("Location"))

	var row struct {
		Route   string  `bun:"route_mode"`
		Status  bool    `bun:"status"`
		Content string  `bun:"content"`
		Orig    *string `bun:"original_locale"`
	}
	require.NoError(t, db.NewRaw(`SELECT route_mode, status, content, original_locale FROM posts WHERE id = ?`, id).Scan(ctx, &row))
	assert.Equal(t, "legacy_canonical", row.Route)
	assert.True(t, row.Status, "hidden on creation")
	assert.Equal(t, "<p>Text</p>", row.Content)
	require.NotNil(t, row.Orig)
	assert.Equal(t, "ru", *row.Orig)

	// The same title again gets the next free address.
	rec = legacyPost(t, c, "/admin/posts", legacyFields(c.csrf("/admin/posts/new"), author, "Привет мир", ""), nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	var second int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "privet-mir-2").Scan(ctx, &second))
	assert.NotEqual(t, id, second)

	// A modular article from the same title takes the next free address too.
	tokModular := c.csrf("/admin/articles/new")
	rec = c.send(http.MethodPost, "/admin/articles",
		url.Values{"primary_locale": {"ru"}, "title": {"Привет мир"}, "csrf_token": {tokModular}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var anchor int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "privet-mir-3").Scan(ctx, &anchor))
}

func TestLegacyTitleOnlyEditKeepsContentAndSlugBytes(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	stored := "\n<p>a &amp; b</p>\r\n<p>c</p>\r<pre>  x  </pre>"
	id := insertLegacyPost(t, db, "keep-bytes", "Old title", stored, author)
	path := "/admin/posts/" + strconv.FormatInt(id, 10)

	// The browser sends the textarea with CRLF breaks; the rest of the form is unchanged.
	parts := legacyFields(c.csrf(path+"/edit"), author, "New title", browserBreaks.Replace(stored))
	rec := legacyPost(t, c, path, parts, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	var row struct {
		Title   string `bun:"title"`
		Content string `bun:"content"`
	}
	require.NoError(t, db.NewRaw(`SELECT title, content FROM posts WHERE id = ?`, id).Scan(context.Background(), &row))
	assert.Equal(t, "New title", row.Title)
	assert.Equal(t, stored, row.Content, "the stored HTML is byte for byte unchanged")
	assert.Equal(t, "keep-bytes", postSlug(t, db, id), "a title-only edit does not change the slug")
}

func TestLegacySlugUnlockChangesAndRefusesConflicts(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	alpha := insertLegacyPost(t, db, "alpha", "Alpha", "<p>a</p>", author)
	beta := insertLegacyPost(t, db, "beta", "Beta", "<p>b</p>", author)
	path := "/admin/posts/" + strconv.FormatInt(alpha, 10)

	page := c.send(http.MethodGet, path+"/edit?slug=edit", nil, nil).Body.String()
	assert.Contains(t, page, `id="p-slug"`, "the unlocked page shows the slug field")
	locked := c.send(http.MethodGet, path+"/edit", nil, nil).Body.String()
	assert.NotContains(t, locked, `id="p-slug"`)
	assert.Contains(t, locked, `href="?slug=edit"`)

	base := func(slug string) []legacyPart {
		return append(legacyFields(c.csrf(path+"/edit"), author, "Alpha", "<p>a</p>"), legacyPart{"slug", slug})
	}

	rec := legacyPost(t, c, path, base("beta"), nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), "This slug is already in use.")
	assert.Equal(t, "alpha", postSlug(t, db, alpha), "a refused slug changes nothing")

	rec = legacyPost(t, c, path, base("Not A Slug!"), nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Equal(t, "alpha", postSlug(t, db, alpha))

	rec = legacyPost(t, c, path, base("gamma"), nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "gamma", postSlug(t, db, alpha))
	assert.Equal(t, "beta", postSlug(t, db, beta), "the other post is not touched")

	// A modular anchor is renamed in its own form, under its row lock; the conflict is refused the same way.
	tok := c.csrf("/admin/articles/new")
	rec = c.send(http.MethodPost, "/admin/articles", url.Values{"primary_locale": {"ru"}, "title": {"Modular one"}, "csrf_token": {tok}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	var anchor int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "modular-one").Scan(context.Background(), &anchor))
	anchorPath := "/admin/articles/" + strconv.FormatInt(anchor, 10) + "/ru/slug"

	rec = c.send(http.MethodPost, anchorPath, url.Values{"slug": {"gamma"}, "csrf_token": {c.csrf("/admin/articles/" + strconv.FormatInt(anchor, 10) + "/ru")}}, nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "This slug is already in use.")
	assert.Equal(t, "modular-one", postSlug(t, db, anchor))

	rec = c.send(http.MethodPost, anchorPath, url.Values{"slug": {"modular-renamed"}, "csrf_token": {c.csrf("/admin/articles/" + strconv.FormatInt(anchor, 10) + "/ru")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "modular-renamed", postSlug(t, db, anchor))
}

func TestLegacyFormRefusesModularAnchors(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	createArticle(t, c, "refused-anchor")
	var anchor int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "refused-anchor").Scan(context.Background(), &anchor))
	path := "/admin/posts/" + strconv.FormatInt(anchor, 10)

	rec := c.send(http.MethodGet, path+"/edit", nil, nil)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/admin/articles/"+strconv.FormatInt(anchor, 10)+"/ru", rec.Header().Get("Location"))

	rec = legacyPost(t, c, path, legacyFields(c.csrf("/admin/"), author, "Overwritten", "<p>x</p>"), nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "refused-anchor", postSlug(t, db, anchor))

	rec = c.send(http.MethodGet, path+"/delete", nil, nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	rec = c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf("/admin/")}}, nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.True(t, postExists(t, db, anchor), "the anchor is not deleted by the legacy form")
}

func TestLegacyTagsAndCategorySync(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	ctx := context.Background()
	var cat1, cat2 int64
	require.NoError(t, db.NewRaw(`INSERT INTO categories (title, slug) VALUES ('One', 'one') RETURNING id`).Scan(ctx, &cat1))
	require.NoError(t, db.NewRaw(`INSERT INTO categories (title, slug) VALUES ('Two', 'two') RETURNING id`).Scan(ctx, &cat2))
	var tagA, tagB, tagC int64
	require.NoError(t, db.NewRaw(`INSERT INTO tags (title, slug) VALUES ('A', 'a') RETURNING id`).Scan(ctx, &tagA))
	require.NoError(t, db.NewRaw(`INSERT INTO tags (title, slug) VALUES ('B', 'b') RETURNING id`).Scan(ctx, &tagB))
	require.NoError(t, db.NewRaw(`INSERT INTO tags (title, slug) VALUES ('C', 'c') RETURNING id`).Scan(ctx, &tagC))

	parts := append(legacyFields(c.csrf("/admin/posts/new"), author, "Tagged", ""),
		legacyPart{"category_id", strconv.FormatInt(cat1, 10)},
		legacyPart{"tag_id", strconv.FormatInt(tagA, 10)}, legacyPart{"tag_id", strconv.FormatInt(tagB, 10)})
	rec := legacyPost(t, c, "/admin/posts", parts, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "tagged").Scan(ctx, &id))

	tags := func() []int64 {
		var rows []struct {
			TagID int64 `bun:"tag_id"`
		}
		require.NoError(t, db.NewRaw(`SELECT tag_id FROM post_tags WHERE post_id = ? ORDER BY tag_id`, id).Scan(ctx, &rows))
		out := []int64{}
		for _, r := range rows {
			out = append(out, r.TagID)
		}
		return out
	}
	assert.Equal(t, []int64{tagA, tagB}, tags())

	// Edit: B stays, A goes, C comes, the category changes, and the category can be cleared.
	path := "/admin/posts/" + strconv.FormatInt(id, 10)
	edit := append(legacyFields(c.csrf(path+"/edit"), author, "Tagged", ""),
		legacyPart{"category_id", strconv.FormatInt(cat2, 10)},
		legacyPart{"tag_id", strconv.FormatInt(tagB, 10)}, legacyPart{"tag_id", strconv.FormatInt(tagC, 10)})
	rec = legacyPost(t, c, path, edit, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, []int64{tagB, tagC}, tags())
	var category *int64
	require.NoError(t, db.NewRaw(`SELECT category_id FROM posts WHERE id = ?`, id).Scan(ctx, &category))
	require.NotNil(t, category)
	assert.Equal(t, cat2, *category)

	// An empty category field clears the category; no tag box ticked clears the tags.
	cleared := append(legacyFields(c.csrf(path+"/edit"), author, "Tagged", ""), legacyPart{"category_id", ""})
	rec = legacyPost(t, c, path, cleared, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Empty(t, tags(), "no tag box ticked: no tags")
	// Counted in SQL, so no pointer from the earlier read is reused for the NULL check.
	var nulls int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM posts WHERE id = ? AND category_id IS NULL`, id).Scan(ctx, &nulls))
	assert.Equal(t, int64(1), nulls, "an empty category clears it")
}

func TestLegacyDeleteNeedsConfirmationAndKeepsASharedCover(t *testing.T) {
	c, db, roots := coverSession(t)
	author := legacyAuthor(t, db)
	ctx := context.Background()

	parts := legacyFields(c.csrf("/admin/posts/new"), author, "With cover", "<p>c</p>")
	rec := legacyPost(t, c, "/admin/posts", parts, covPNG(t, 40, 30))
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "with-cover").Scan(ctx, &id))
	name := covImageName(t, db, id)
	assert.Equal(t, []string{"uploads/" + name}, covFiles(t, roots.public))

	// Two comments on the post: the comments table has no foreign key, so the delete must remove them itself.
	for _, text := range []string{"first", "second"} {
		_, err := db.NewRaw(`INSERT INTO comments (author_name, text, post_id, status, created_at, updated_at)
			VALUES ('Reader', ?, ?, 1, now(), now())`, text, id).Exec(ctx)
		require.NoError(t, err)
	}

	// A second post names the same file: deleting the first must keep it.
	other := insertLegacyPost(t, db, "shares-cover", "Shares", "<p>s</p>", author)
	_, err := db.NewRaw(`UPDATE posts SET image = ? WHERE id = ?`, name, other).Exec(ctx)
	require.NoError(t, err)

	path := "/admin/posts/" + strconv.FormatInt(id, 10)
	confirm := c.send(http.MethodGet, path+"/delete", nil, nil)
	require.Equal(t, http.StatusOK, confirm.Code)
	assert.Contains(t, confirm.Body.String(), "Delete permanently", "the delete is a confirmation page")
	assert.Contains(t, confirm.Body.String(), "Comments: 2", "the confirmation counts the comments")
	assert.True(t, postExists(t, db, id), "the confirmation page deletes nothing")

	rec = c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.True(t, postExists(t, db, id))

	rec = c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf(path + "/delete")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.False(t, postExists(t, db, id))
	var comments int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM comments WHERE post_id = ?`, id).Scan(ctx, &comments))
	assert.Zero(t, comments, "the post's comments are deleted with it")
	assert.Equal(t, []string{"uploads/" + name}, covFiles(t, roots.public), "the cover another post names is kept")

	// Once nothing names the file, deleting the last post removes it.
	rec = c.send(http.MethodPost, "/admin/posts/"+strconv.FormatInt(other, 10)+"/delete",
		url.Values{"csrf_token": {c.csrf("/admin/")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Empty(t, covFiles(t, roots.public))
}

func TestLegacyAuthorizationAndCSRF(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	id := insertLegacyPost(t, db, "guarded-legacy", "Guarded", "<p>g</p>", author)
	path := "/admin/posts/" + strconv.FormatInt(id, 10)

	anonServer, _ := newTestServerRoots(t, db)
	anon := newClient(t, anonServer.Handler())
	for _, p := range []string{"/admin/posts/new", path + "/edit", path + "/delete"} {
		rec := anon.send(http.MethodGet, p, nil, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, p)
		assert.Equal(t, "/admin/login", rec.Header().Get("Location"), p)
	}

	before := 0
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM posts`).Scan(context.Background(), &before))
	rec := legacyPost(t, c, "/admin/posts", legacyFields("wrong", author, "Refused", ""), nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = legacyPost(t, c, path, legacyFields("wrong", author, "Refused", ""), nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	after := 0
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM posts`).Scan(context.Background(), &after))
	assert.Equal(t, before, after, "a refused request creates nothing")
	assert.Equal(t, "guarded-legacy", postSlug(t, db, id), "a refused request changes nothing")
	assert.True(t, postExists(t, db, id), "a refused request deletes nothing")
}

func TestLegacyTranslationLinksToTheModularEditor(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	classified := insertLegacyPost(t, db, "classified-legacy", "Classified", "<p>c</p>", author)
	_, err := db.NewRaw(`UPDATE posts SET original_locale = 'ru' WHERE id = ?`, classified).Exec(context.Background())
	require.NoError(t, err)
	unclassified := insertLegacyPost(t, db, "plain-legacy", "Plain", "<p>p</p>", author)

	page := c.send(http.MethodGet, "/admin/posts/"+strconv.FormatInt(classified, 10)+"/edit", nil, nil).Body.String()
	assert.Contains(t, page, `href="/admin/articles/`+strconv.FormatInt(classified, 10)+`/en"`, "the translation tab is the other language")
	plain := c.send(http.MethodGet, "/admin/posts/"+strconv.FormatInt(unclassified, 10)+"/edit", nil, nil).Body.String()
	assert.Contains(t, plain, "Set the original language")

	// The modular editor opens a classified translation and refuses the original's language.
	translation := c.send(http.MethodGet, "/admin/articles/"+strconv.FormatInt(classified, 10)+"/en", nil, nil)
	assert.Equal(t, http.StatusOK, translation.Code)
	assert.Contains(t, translation.Body.String(), `href="/admin/posts/`+strconv.FormatInt(classified, 10)+`/edit"`)
	original := c.send(http.MethodGet, "/admin/articles/"+strconv.FormatInt(classified, 10)+"/ru", nil, nil)
	assert.Equal(t, http.StatusNotFound, original.Code)

	dashboard := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()
	assert.Contains(t, dashboard, `href="/admin/posts/`+strconv.FormatInt(classified, 10)+`/edit"`, "dashboard rows link legacy posts here")
}

// The body keeps its plain text box as the form field; the visual editor only enhances it.
func TestLegacyFormLoadsTheVisualEditor(t *testing.T) {
	c, db, _ := coverSession(t)
	id := insertLegacyPost(t, db, "visual-legacy", "Visual", "<div class=\"x\"><p>Body</p></div>", legacyAuthor(t, db))
	body := c.send(http.MethodGet, "/admin/posts/"+strconv.FormatInt(id, 10)+"/edit", nil, nil).Body.String()
	for _, want := range []string{
		`<link rel="stylesheet" href="/admin/assets/vendor/jodit.min.css">`,
		`<script src="/admin/assets/vendor/jodit.min.js"></script>`,
		`<script src="/admin/assets/legacy-editor.js"></script>`,
		`<textarea id="p-content" name="content"`,
	} {
		assert.Contains(t, body, want)
	}
	resp := c.send(http.MethodGet, "/admin/posts/"+strconv.FormatInt(id, 10)+"/edit", nil, nil)
	csp := resp.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "style-src 'self' 'unsafe-inline';", "the editor styles its UI inline")
	assert.Contains(t, csp, "script-src 'self';", "scripts stay same-origin only")
	other := c.send(http.MethodGet, "/admin/", nil, nil).Header().Get("Content-Security-Policy")
	assert.Contains(t, other, "style-src 'self';", "other pages keep the strict style policy")
	for _, asset := range []string{"/admin/assets/legacy-editor.js", "/admin/assets/vendor/jodit.min.js", "/admin/assets/vendor/jodit.min.css"} {
		assert.Equal(t, http.StatusOK, c.send(http.MethodGet, asset, nil, nil).Code, asset)
	}
}

func TestLegacyContentIsShownEscapedAndNeverRaw(t *testing.T) {
	c, db, _ := coverSession(t)
	author := legacyAuthor(t, db)
	id := insertLegacyPost(t, db, "escaped-legacy", "Escaped", "<script>alert(1)</script>", author)
	body := c.send(http.MethodGet, "/admin/posts/"+strconv.FormatInt(id, 10)+"/edit", nil, nil).Body.String()
	assert.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;")
	assert.NotContains(t, body, "<script>alert(1)")
}

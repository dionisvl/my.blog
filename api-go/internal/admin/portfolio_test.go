package admin

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/article"
)

// portfolioSession signs in a fresh administrator on a fresh migrated database, with its own media directories.
func portfolioSession(t *testing.T) (*Server, *client, *bun.DB, mediaRoots) {
	t.Helper()
	db := migratedDB(t).DB
	seedUser(t, db, seed{"portfolio@ok.test", "correct-horse-portfolio", "$2a$", true})
	srv, roots := newTestServerRoots(t, db)
	c := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, c.login("portfolio@ok.test", "correct-horse-portfolio").Code)
	return srv, c, db, roots
}

// portfolioPost sends a multipart form with the image in the "image" part. A nil file sends no image part.
func portfolioPost(t *testing.T, c *client, path string, fields map[string]string, file []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		require.NoError(t, mw.WriteField(k, v))
	}
	if file != nil {
		fw, err := mw.CreateFormFile("image", "cover.bin")
		require.NoError(t, err)
		_, err = fw.Write(file)
		require.NoError(t, err)
	}
	require.NoError(t, mw.Close())
	return portfolioSend(c, path, &body, mw.FormDataContentType())
}

// portfolioSend posts an already built multipart body.
func portfolioSend(c *client, path string, body *bytes.Buffer, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, testOrigin+path, body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Origin", testOrigin)
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

// portfolioFields is a valid form. The token comes from the new-entry page, which every signed-in form shares.
func portfolioFields(c *client, title string) map[string]string {
	return map[string]string{"csrf_token": c.csrf("/admin/portfolios/new"), "title": title}
}

func portfolioIDOf(t *testing.T, db *bun.DB, title string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM portfolios WHERE title = ?`, title).Scan(context.Background(), &id))
	return id
}

func portfolioCountOf(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM portfolios`).Scan(context.Background(), &n))
	return n
}

func portfolioField(t *testing.T, db *bun.DB, id int64, column string) string {
	t.Helper()
	var v string
	require.NoError(t, db.NewRaw(`SELECT COALESCE(`+column+`::text, '') FROM portfolios WHERE id = ?`, id).Scan(context.Background(), &v))
	return v
}

// portfolioSnapshot is every row except one, as text, so a test can show that a change touched only the intended row.
func portfolioSnapshot(t *testing.T, db *bun.DB, exceptID int64) string {
	t.Helper()
	var s string
	require.NoError(t, db.NewRaw(`SELECT COALESCE(string_agg(row_to_json(p)::text, E'\n' ORDER BY p.id), '')
		FROM portfolios p WHERE p.id <> ?`, exceptID).Scan(context.Background(), &s))
	return s
}

// portfolioInsertSynthetic writes n synthetic entries. They are labelled "Синтетическая", and no production data is used.
func portfolioInsertSynthetic(t *testing.T, db *bun.DB, alpha int64, n int) []int64 {
	t.Helper()
	ids := make([]int64, 0, n)
	for i := 1; i <= n; i++ {
		var id int64
		created := time.Date(2026, 1, i, 12, 0, 0, 0, time.UTC)
		published := i % 2
		featured := 0
		if i%3 == 0 {
			featured = 1
		}
		require.NoError(t, db.NewRaw(`INSERT INTO portfolios (title, slug, content, description, image, category_id, user_id,
				status, views, is_featured, created_at, updated_at)
			VALUES (?, ?, ?, ?, NULL, NULL, ?, ?, ?, ?, ?, ?) RETURNING id`,
			fmt.Sprintf("Синтетическая запись %02d", i), fmt.Sprintf("sintetika-%02d", i),
			fmt.Sprintf("Текст %02d", i), fmt.Sprintf("Описание %02d", i), alpha, published, i*10, featured,
			created, created).Scan(context.Background(), &id))
		ids = append(ids, id)
	}
	return ids
}

// portfolioArmFailure makes the next UPDATE of portfolios fail before the row changes, so the write rolls back.
// Call the returned function to disarm.
func portfolioArmFailure(t *testing.T, db *bun.DB) func() {
	t.Helper()
	ctx := context.Background()
	_, err := db.ExecContext(ctx, `CREATE FUNCTION portfolio_test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM pg_class WHERE relname = 'portfolio_test_switch') THEN
				RAISE EXCEPTION 'forced failure';
			END IF;
			RETURN NEW;
		END $$`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TRIGGER portfolio_test_refuse BEFORE UPDATE ON portfolios
		FOR EACH ROW EXECUTE FUNCTION portfolio_test_refuse()`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE portfolio_test_switch (id integer)`)
	require.NoError(t, err)
	return func() {
		_, _ = db.ExecContext(ctx, `DROP TABLE portfolio_test_switch`)
	}
}

func TestPortfolioCreateStoresFlagsSlugAndAuthor(t *testing.T) {
	_, c, db, _ := portfolioSession(t)
	alpha := userIDOf(t, db, "portfolio@ok.test")
	cases := []struct {
		name, status, featured   string
		wantStatus, wantFeatured int
	}{
		{"published and featured", "1", "1", 1, 1},
		{"draft", "", "", 0, 0},
		{"featured draft", "", "1", 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			title := "Новая работа: " + tc.name
			fields := portfolioFields(c, title)
			fields["content"], fields["description"] = "Text", "Description"
			if tc.status != "" {
				fields["status"] = tc.status
			}
			if tc.featured != "" {
				fields["is_featured"] = tc.featured
			}
			rec := portfolioPost(t, c, "/admin/portfolios", fields, nil)
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

			id := portfolioIDOf(t, db, title)
			slug := portfolioField(t, db, id, "slug")
			assert.Equal(t, article.SlugFromTitle(title), slug, "the slug is generated from the title")
			require.True(t, article.ValidSlug(slug))
			assert.Equal(t, strconv.Itoa(tc.wantStatus), portfolioField(t, db, id, "status"))
			assert.Equal(t, strconv.Itoa(tc.wantFeatured), portfolioField(t, db, id, "is_featured"))
			assert.Equal(t, strconv.FormatInt(alpha, 10), portfolioField(t, db, id, "user_id"), "the author is the signed-in user")
			assert.Equal(t, "0", portfolioField(t, db, id, "views"))
			assert.Equal(t, "", portfolioField(t, db, id, "category_id"), "no category was chosen")
		})
	}

	t.Run("a second entry with the same base gets a suffix", func(t *testing.T) {
		first, second := "Повтор", "Повтор!"
		require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, first), nil).Code)
		require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, second), nil).Code)
		base := article.SlugFromTitle(first)
		assert.Equal(t, base, portfolioField(t, db, portfolioIDOf(t, db, first), "slug"))
		assert.Equal(t, base+"-2", portfolioField(t, db, portfolioIDOf(t, db, second), "slug"))
	})
}

// An edit keeps the slug, the author, the views and the creation time, and sets the change time. A category the form
// does not send is kept too. Status and featured follow the checkboxes.
func TestPortfolioEditKeepsSlugAuthorViewsAndUnsentCategory(t *testing.T) {
	_, c, db, _ := portfolioSession(t)
	ctx := context.Background()
	title := "Правка"
	cat := createTaxAndID(t, c, db, "Раздел для портфолио")
	fields := portfolioFields(c, title)
	fields["category_id"] = strconv.FormatInt(cat, 10)
	fields["status"] = "1"
	require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, "/admin/portfolios", fields, nil).Code)
	id := portfolioIDOf(t, db, title)
	_, err := db.NewRaw(`UPDATE portfolios SET views = 7, created_at = '2026-02-03 04:05:06+00',
		updated_at = '2026-02-04 05:06:07+00' WHERE id = ?`, id).Exec(ctx)
	require.NoError(t, err)
	slug := portfolioField(t, db, id, "slug")
	userID := portfolioField(t, db, id, "user_id")
	createdAt := portfolioField(t, db, id, "created_at")
	updatedAt := portfolioField(t, db, id, "updated_at")

	// The category field is left out of this form on purpose: an absent field keeps the stored category.
	edit := map[string]string{"csrf_token": c.csrf(portfolioPath(id)), "title": "Изменено", "content": "Новый текст"}
	rec := portfolioPost(t, c, portfolioPath(id), edit, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	assert.Equal(t, "Изменено", portfolioField(t, db, id, "title"))
	assert.Equal(t, "Новый текст", portfolioField(t, db, id, "content"))
	assert.Equal(t, "", portfolioField(t, db, id, "description"), "an absent description stays as it was: empty")
	assert.Equal(t, slug, portfolioField(t, db, id, "slug"), "the slug survives an edit")
	assert.Equal(t, userID, portfolioField(t, db, id, "user_id"), "the author survives an edit")
	assert.Equal(t, "7", portfolioField(t, db, id, "views"))
	assert.Equal(t, createdAt, portfolioField(t, db, id, "created_at"))
	var newer bool
	require.NoError(t, db.NewRaw(`SELECT updated_at > '2026-02-04 05:06:07+00' FROM portfolios WHERE id = ?`, id).Scan(ctx, &newer))
	assert.True(t, newer, "an edit sets updated_at to the time of the save, after the seeded value %s", updatedAt)
	assert.Equal(t, strconv.FormatInt(cat, 10), portfolioField(t, db, id, "category_id"), "an unsent category is kept")
	assert.Equal(t, "0", portfolioField(t, db, id, "status"), "an unticked box stores 0")

	// An explicitly empty category field clears the category.
	clear := map[string]string{"csrf_token": c.csrf(portfolioPath(id)), "title": "Изменено", "category_id": ""}
	require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, portfolioPath(id), clear, nil).Code)
	assert.Equal(t, "", portfolioField(t, db, id, "category_id"), "an empty category field clears it")
}

// createTaxAndID adds a category through the taxonomy form and returns its id.
func createTaxAndID(t *testing.T, c *client, db *bun.DB, title string) int64 {
	t.Helper()
	require.Equal(t, http.StatusSeeOther, createTax(c, categoryKind, title, nil).Code)
	return taxIDOf(t, db, "categories", title)
}

// Ten synthetic entries: the list shows them, an edit and a delete touch only their own row, and the others are unchanged.
func TestPortfolioTenSyntheticRecords(t *testing.T) {
	_, c, db, _ := portfolioSession(t)
	alpha := userIDOf(t, db, "portfolio@ok.test")
	ids := portfolioInsertSynthetic(t, db, alpha, 10)
	require.Len(t, ids, 10)

	list := c.send(http.MethodGet, "/admin/portfolios", nil, nil)
	require.Equal(t, http.StatusOK, list.Code)
	body := list.Body.String()
	assert.Contains(t, body, `data-datatable`)
	assert.Contains(t, body, `<th data-orderable="false">Details</th>`)
	for i := 1; i <= 10; i++ {
		assert.Contains(t, body, fmt.Sprintf("Синтетическая запись %02d", i))
	}
	for _, id := range ids {
		card := c.send(http.MethodGet, portfolioPath(id), nil, nil)
		assert.Equal(t, http.StatusOK, card.Code)
	}

	target := ids[4]
	before := portfolioSnapshot(t, db, target)
	edit := map[string]string{"csrf_token": c.csrf(portfolioPath(target)), "title": "Синтетическая правка", "status": "1",
		"content": "Текст правки"}
	require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, portfolioPath(target), edit, nil).Code)
	assert.Equal(t, before, portfolioSnapshot(t, db, target), "an edit changes only its own row")

	rec := c.send(http.MethodPost, portfolioPath(target)+"/delete", url.Values{"csrf_token": {c.csrf("/admin/portfolios")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, before, portfolioSnapshot(t, db, target), "a delete leaves the other rows unchanged")
	assert.Equal(t, int64(9), portfolioCountOf(t, db))
}

// A category that was deleted after the form was shown is refused, both on create and on edit. Nothing is written.
func TestPortfolioStaleCategoryIsRefused(t *testing.T) {
	cases := []struct {
		name     string
		edit     bool
		category func(t *testing.T, c *client, db *bun.DB) string
	}{
		{"create with a deleted category", false, func(t *testing.T, c *client, db *bun.DB) string {
			gone := createTaxAndID(t, c, db, "Ушедшая")
			taxExec(t, db, `DELETE FROM categories WHERE id = ?`, gone)
			return strconv.FormatInt(gone, 10)
		}},
		{"edit with a deleted category", true, func(t *testing.T, c *client, db *bun.DB) string {
			gone := createTaxAndID(t, c, db, "Ушедшая правка")
			taxExec(t, db, `DELETE FROM categories WHERE id = ?`, gone)
			return strconv.FormatInt(gone, 10)
		}},
		{"create with a value that is not an id", false, func(t *testing.T, c *client, db *bun.DB) string {
			return "abc"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c, db, _ := portfolioSession(t)
			id := int64(0)
			if tc.edit {
				require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, "Стоит"), nil).Code)
				id = portfolioIDOf(t, db, "Стоит")
			}
			before := portfolioCountOf(t, db)
			snapshot := portfolioSnapshot(t, db, 0)
			category := tc.category(t, c, db)

			path := "/admin/portfolios"
			fields := portfolioFields(c, "Не сохранится")
			if tc.edit {
				path = portfolioPath(id)
				fields = map[string]string{"csrf_token": c.csrf(path), "title": "Не сохранится"}
			}
			fields["category_id"] = category
			rec := portfolioPost(t, c, path, fields, nil)
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), msgPortfolioCategory)
			assert.Equal(t, before, portfolioCountOf(t, db))
			assert.Equal(t, snapshot, portfolioSnapshot(t, db, 0), "a refused save changes no row")
		})
	}
}

// Image replacement: the new WebP is public, the original is private, the replaced WebP is removed, and a refused or
// failed save keeps the stored image and removes its own new WebP.
func TestPortfolioImageReplaceFailureAndRelease(t *testing.T) {
	_, c, db, roots := portfolioSession(t)
	path := ""
	var id int64
	var name string
	pubOf := func() []string { return covFiles(t, roots.public) }
	privOf := func() []string { return covFiles(t, roots.private) }

	t.Run("create stores the WebP publicly and the original privately", func(t *testing.T) {
		title := "С обложкой"
		rec := portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, title), covPNG(t, 40, 30))
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		id = portfolioIDOf(t, db, title)
		path = portfolioPath(id)
		name = portfolioField(t, db, id, "image")
		require.NotEmpty(t, name)
		assert.Contains(t, pubOf(), "uploads/portfolio/"+name)
		assert.NotEmpty(t, privateUnder(privOf(), "originals/uploads/portfolio/"))
	})

	t.Run("replacing the cover removes the old WebP and keeps both originals", func(t *testing.T) {
		oldName := name
		privBefore := len(privOf())
		fields := map[string]string{"csrf_token": c.csrf(path), "title": "С обложкой"}
		rec := portfolioPost(t, c, path, fields, covPNG(t, 50, 40))
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		name = portfolioField(t, db, id, "image")
		assert.NotEqual(t, oldName, name)
		assert.Contains(t, pubOf(), "uploads/portfolio/"+name)
		assert.NotContains(t, pubOf(), "uploads/portfolio/"+oldName, "the replaced WebP is removed")
		assert.Greater(t, len(privOf()), privBefore, "the new original is kept")
		assert.NotEmpty(t, privateUnder(privOf(), "originals/uploads/portfolio/"))
	})

	t.Run("an invalid file is refused and nothing changes", func(t *testing.T) {
		pub := pubOf()
		fields := map[string]string{"csrf_token": c.csrf(path), "title": "С обложкой"}
		rec := portfolioPost(t, c, path, fields, []byte("это не картинка"))
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assert.Equal(t, name, portfolioField(t, db, id, "image"))
		assert.Equal(t, pub, pubOf(), "a refused file leaves no WebP behind")
	})

	t.Run("a stale category refuses a new image and keeps the old one", func(t *testing.T) {
		gone := createTaxAndID(t, c, db, "Для обложки")
		taxExec(t, db, `DELETE FROM categories WHERE id = ?`, gone)
		pub := pubOf()
		fields := map[string]string{"csrf_token": c.csrf(path), "title": "С обложкой", "category_id": strconv.FormatInt(gone, 10)}
		rec := portfolioPost(t, c, path, fields, covPNG(t, 45, 35))
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assert.Equal(t, name, portfolioField(t, db, id, "image"), "the stored image is kept")
		assert.Equal(t, pub, pubOf(), "the WebP written for the refused save is removed")
	})

	t.Run("a failed row write keeps the old image and removes the new WebP", func(t *testing.T) {
		disarm := portfolioArmFailure(t, db)
		defer disarm()
		pub := pubOf()
		fields := map[string]string{"csrf_token": c.csrf(path), "title": "С обложкой"}
		rec := portfolioPost(t, c, path, fields, covPNG(t, 55, 45))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, name, portfolioField(t, db, id, "image"), "the stored image is kept")
		assert.Equal(t, pub, pubOf(), "the WebP written for the failed save is removed")
	})

	t.Run("deleting the entry removes its unused WebP and keeps the original", func(t *testing.T) {
		privBefore := len(privOf())
		rec := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf("/admin/portfolios")}}, nil)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		assert.NotContains(t, pubOf(), "uploads/portfolio/"+name, "the unused WebP is removed")
		assert.Equal(t, privBefore, len(privOf()), "originals are never removed")
		assert.Equal(t, int64(0), portfolioCountOf(t, db))
	})
}

// privateUnder returns the private files whose key starts with prefix.
func privateUnder(files []string, prefix string) []string {
	var out []string
	for _, f := range files {
		if strings.HasPrefix(f, prefix) {
			out = append(out, f)
		}
	}
	return out
}

func TestPortfolioDeleteNeedsConfirmationAndToken(t *testing.T) {
	_, c, db, _ := portfolioSession(t)
	require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, "Для удаления"), nil).Code)
	id := portfolioIDOf(t, db, "Для удаления")
	path := portfolioPath(id)

	confirm := c.send(http.MethodGet, path+"/delete", nil, nil)
	require.Equal(t, http.StatusOK, confirm.Code)
	assert.Contains(t, confirm.Body.String(), "Для удаления")

	refused := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, refused.Code)
	assert.Equal(t, int64(1), portfolioCountOf(t, db), "a refused delete removes nothing")

	rec := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf(path + "/delete")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/admin/portfolios?deleted=1", rec.Header().Get("Location"))
	assert.Equal(t, int64(0), portfolioCountOf(t, db))
}

func TestPortfolioAuthorizationAndCSRF(t *testing.T) {
	srv, c, db, _ := portfolioSession(t)
	require.Equal(t, http.StatusSeeOther, portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, "Охраняемая"), nil).Code)
	id := portfolioIDOf(t, db, "Охраняемая")
	path := portfolioPath(id)
	before := portfolioSnapshot(t, db, 0)

	anon := newClient(t, srv.Handler())
	for _, p := range []string{"/admin/portfolios", "/admin/portfolios/new", path, path + "/delete"} {
		rec := anon.send(http.MethodGet, p, nil, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, p)
		assert.Equal(t, "/admin/login", rec.Header().Get("Location"), p)
	}
	rec := portfolioPost(t, anon, "/admin/portfolios", map[string]string{"csrf_token": "x", "title": "Чужая"}, nil)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/admin/login", rec.Header().Get("Location"))

	rec = portfolioPost(t, c, "/admin/portfolios", map[string]string{"csrf_token": "wrong", "title": "Чужая"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = portfolioPost(t, c, path, map[string]string{"csrf_token": "wrong", "title": "Изменена"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	assert.Equal(t, before, portfolioSnapshot(t, db, 0), "refused requests change nothing")
	assert.Equal(t, int64(1), portfolioCountOf(t, db))
}

// One empty image part is a form with no image. A second image part is malformed, even when it is empty. The text
// fields keep their stored bytes when they are not changed, and the textarea shows the stored leading newline.
func TestPortfolioFormPartsAndTextBytes(t *testing.T) {
	_, c, db, _ := portfolioSession(t)
	ctx := context.Background()

	t.Run("one empty image part is a form with no image", func(t *testing.T) {
		rec := portfolioPost(t, c, "/admin/portfolios", portfolioFields(c, "Пустая картинка"), []byte{})
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		assert.Equal(t, "", portfolioField(t, db, portfolioIDOf(t, db, "Пустая картинка"), "image"))
	})

	t.Run("two image parts are refused, even when one is empty", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		require.NoError(t, mw.WriteField("csrf_token", c.csrf("/admin/portfolios/new")))
		require.NoError(t, mw.WriteField("title", "Две картинки"))
		first, err := mw.CreateFormFile("image", "a.bin")
		require.NoError(t, err)
		_, err = first.Write(covPNG(t, 20, 20))
		require.NoError(t, err)
		second, err := mw.CreateFormFile("image", "b.bin")
		require.NoError(t, err)
		_, err = second.Write([]byte{})
		require.NoError(t, err)
		require.NoError(t, mw.Close())

		rec := portfolioSend(c, "/admin/portfolios", &body, mw.FormDataContentType())
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		var n int64
		require.NoError(t, db.NewRaw(`SELECT count(*) FROM portfolios WHERE title = ?`, "Две картинки").Scan(ctx, &n))
		assert.Zero(t, n, "a malformed form writes no row")
	})

	t.Run("a title-only edit keeps the stored text bytes, and the card shows the leading newline", func(t *testing.T) {
		seededContent := "\nПервая строка\r\nВторая строка"
		seededDesc := "Описание\r\nвторая строка"
		var id int64
		require.NoError(t, db.NewRaw(`INSERT INTO portfolios (title, slug, content, description, status, views, is_featured,
				created_at, updated_at)
			VALUES ('Переводы строк', 'perevody-strok', ?, ?, 0, 0, 0, now(), now()) RETURNING id`,
			seededContent, seededDesc).Scan(ctx, &id))
		path := portfolioPath(id)

		card := c.send(http.MethodGet, path, nil, nil).Body.String()
		assert.Contains(t, card, `rows="10">`+"\n"+"\nПервая строка\r\nВторая строка",
			"the template opens the textarea with a newline, so the stored leading newline is not stripped")
		assert.Contains(t, card, `rows="6">`+"\n"+"Описание\r\nвторая строка")

		rec := portfolioPost(t, c, path, map[string]string{"csrf_token": c.csrf(path), "title": "Новое название"}, nil)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		assert.Equal(t, seededContent, portfolioField(t, db, id, "content"))
		assert.Equal(t, seededDesc, portfolioField(t, db, id, "description"))

		// A browser submits the textarea as shown, with CRLF line breaks. That is the same text, so the bytes stay.
		submitted := map[string]string{"csrf_token": c.csrf(path), "title": "Новое название",
			"content": "\r\nПервая строка\r\nВторая строка", "description": "Описание\r\nвторая строка"}
		rec = portfolioPost(t, c, path, submitted, nil)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		assert.Equal(t, seededContent, portfolioField(t, db, id, "content"), "unchanged text keeps its bytes")
		assert.Equal(t, seededDesc, portfolioField(t, db, id, "description"))
	})
}

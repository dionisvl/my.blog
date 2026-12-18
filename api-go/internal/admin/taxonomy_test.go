package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/repository"
)

// taxCase is one taxonomy under test, with the public read that must see its changes.
type taxCase struct {
	kind   taxonomyKind
	table  string
	public func(db *bun.DB, slug string) (string, error)
}

var taxCases = []taxCase{
	{kind: categoryKind, table: "categories", public: func(db *bun.DB, slug string) (string, error) {
		c, err := repository.NewCategoryRepository(db).FindBySlug(context.Background(), slug)
		if err != nil {
			return "", err
		}
		return c.Title, nil
	}},
	{kind: tagKind, table: "tags", public: func(db *bun.DB, slug string) (string, error) {
		tag, err := repository.NewTagRepository(db).FindBySlug(context.Background(), slug)
		if err != nil {
			return "", err
		}
		return tag.Title, nil
	}},
}

func taxExec(t *testing.T, db *bun.DB, query string, args ...any) {
	t.Helper()
	_, err := db.NewRaw(query, args...).Exec(context.Background())
	require.NoError(t, err)
}

func taxCount(t *testing.T, db *bun.DB, table string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM `+table).Scan(context.Background(), &n))
	return n
}

func taxIDOf(t *testing.T, db *bun.DB, table, title string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM `+table+` WHERE title = ?`, title).Scan(context.Background(), &id))
	return id
}

func taxFieldByID(t *testing.T, db *bun.DB, table, column string, id int64) string {
	t.Helper()
	var v string
	require.NoError(t, db.NewRaw(`SELECT `+column+` FROM `+table+` WHERE id = ?`, id).Scan(context.Background(), &v))
	return v
}

// createTax posts the create form. Tags ignore the text fields.
func createTax(c *client, k taxonomyKind, title string, extra url.Values) *httptest.ResponseRecorder {
	form := url.Values{"csrf_token": {c.csrf(k.path + "/new")}, "title": {title}}
	for key, v := range extra {
		form[key] = v
	}
	return c.send(http.MethodPost, k.path, form, nil)
}

// deleteTax posts the delete form. The token comes from the list page, which always carries one.
func deleteTax(c *client, k taxonomyKind, id int64) *httptest.ResponseRecorder {
	return c.send(http.MethodPost, k.path+"/"+strconv.FormatInt(id, 10)+"/delete",
		url.Values{"csrf_token": {c.csrf(k.path)}}, nil)
}

func TestTaxonomyCreateTransliteratesAndRefusesBadTitles(t *testing.T) {
	cases := []struct {
		title  string
		status int
		slug   string
		issue  string
	}{
		{"Новости Мира", http.StatusSeeOther, "novosti-mira", ""},
		{"новости мира", http.StatusUnprocessableEntity, "", msgTaxTitleTaken},
		{"Новости Мира!", http.StatusSeeOther, "novosti-mira-2", ""},
		{"   ", http.StatusUnprocessableEntity, "", msgTaxTitle},
		{"???", http.StatusUnprocessableEntity, "", msgTaxSlug},
	}
	for _, tk := range taxCases {
		t.Run(tk.table, func(t *testing.T) {
			_, c, db := usersSession(t)
			for _, tc := range cases {
				before := taxCount(t, db, tk.table)
				rec := createTax(c, tk.kind, tc.title, nil)
				require.Equal(t, tc.status, rec.Code, tc.title+": "+rec.Body.String())
				if tc.status == http.StatusSeeOther {
					assert.Equal(t, before+1, taxCount(t, db, tk.table), tc.title)
					assert.Equal(t, tc.slug, taxFieldByID(t, db, tk.table, "slug", taxIDOf(t, db, tk.table, tc.title)))
					got, err := tk.public(db, tc.slug)
					require.NoError(t, err, "the public read finds the new row")
					assert.Equal(t, tc.title, got)
					continue
				}
				assert.Equal(t, before, taxCount(t, db, tk.table), tc.title+": a refused create writes nothing")
				assert.Contains(t, rec.Body.String(), tc.issue)
			}
		})
	}
}

func TestTaxonomyEditKeepsSlugAndRefusesDuplicateTitle(t *testing.T) {
	for _, tk := range taxCases {
		t.Run(tk.table, func(t *testing.T) {
			_, c, db := usersSession(t)
			require.Equal(t, http.StatusSeeOther, createTax(c, tk.kind, "Первая запись", nil).Code)
			require.Equal(t, http.StatusSeeOther, createTax(c, tk.kind, "Другая запись", nil).Code)
			id := taxIDOf(t, db, tk.table, "Первая запись")
			path := tk.kind.path + "/" + strconv.FormatInt(id, 10)
			save := func(title string) *httptest.ResponseRecorder {
				return c.send(http.MethodPost, path, url.Values{"csrf_token": {c.csrf(path)}, "title": {title},
					"detail_text": {"Подробно"}, "preview_text": {"Кратко"}}, nil)
			}

			slug := taxFieldByID(t, db, tk.table, "slug", id)
			require.NotEmpty(t, slug)
			before, err := tk.public(db, slug)
			require.NoError(t, err, "the public read finds the row before the rename")
			require.Equal(t, "Первая запись", before)

			rec := save("Вторая запись")
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
			assert.Equal(t, slug, taxFieldByID(t, db, tk.table, "slug", id), "the slug survives a rename")
			got, err := tk.public(db, slug)
			require.NoError(t, err, "the public read follows the same slug after the rename")
			assert.Equal(t, "Вторая запись", got)

			dup := save("другая запись")
			assert.Equal(t, http.StatusUnprocessableEntity, dup.Code)
			assert.Contains(t, dup.Body.String(), msgTaxTitleTaken)
			assert.Equal(t, "Вторая запись", taxFieldByID(t, db, tk.table, "title", id), "a refused edit changes nothing")
			if tk.kind.text {
				assert.Equal(t, "Подробно", taxFieldByID(t, db, tk.table, "detail_text", id))
			}
		})
	}
}

// A category or tag used by a post, a portfolio or a post_tags row cannot be deleted. The refusal names the posts
// that use it, and nothing is removed.
func TestTaxonomyDeleteRefusedWhenLinked(t *testing.T) {
	cases := []struct {
		name     string
		tk       taxCase
		link     func(t *testing.T, db *bun.DB, id, post int64)
		wantPost bool
	}{
		{"category used by a post", taxCases[0], func(t *testing.T, db *bun.DB, id, post int64) {
			taxExec(t, db, `UPDATE posts SET category_id = ? WHERE id = ?`, id, post)
		}, true},
		{"category used by a portfolio", taxCases[0], func(t *testing.T, db *bun.DB, id, post int64) {
			taxExec(t, db, `INSERT INTO portfolios (title, slug, category_id, user_id, created_at, updated_at)
				VALUES ('Портфолио', 'portfolio-link', ?, ?, now(), now())`, id, userIDOf(t, db, "alpha@ok.test"))
		}, false},
		{"tag used by a post", taxCases[1], func(t *testing.T, db *bun.DB, id, post int64) {
			taxExec(t, db, `INSERT INTO post_tags (post_id, tag_id, created_at, updated_at) VALUES (?, ?, now(), now())`, post, id)
		}, true},
		// post_tags has no foreign key, so a link to a post that no longer exists must still block the delete.
		{"tag with a dangling link to a missing post", taxCases[1], func(t *testing.T, db *bun.DB, id, post int64) {
			taxExec(t, db, `INSERT INTO post_tags (post_id, tag_id, created_at, updated_at) VALUES (?, ?, now(), now())`, 999999999, id)
			taxExec(t, db, `DELETE FROM posts WHERE id = ?`, post)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c, db := usersSession(t)
			require.Equal(t, http.StatusSeeOther, createTax(c, tc.tk.kind, "Занятая", nil).Code)
			id := taxIDOf(t, db, tc.tk.table, "Занятая")
			post := insertLegacyPost(t, db, "statya-o-zanyatoy", "Article", "<p>x</p>", userIDOf(t, db, "alpha@ok.test"))
			tc.link(t, db, id, post)

			slug := taxFieldByID(t, db, tc.tk.table, "slug", id)
			require.NotEmpty(t, slug)
			_, err := tc.tk.public(db, slug)
			require.NoError(t, err, "the public read finds the row before the refused delete")

			page := c.send(http.MethodGet, tc.tk.kind.path+"/"+strconv.FormatInt(id, 10)+"/delete", nil, nil)
			require.Equal(t, http.StatusOK, page.Code)
			if tc.wantPost {
				assert.Contains(t, page.Body.String(), "/admin/posts/"+strconv.FormatInt(post, 10)+"/edit")
			}

			rec := deleteTax(c, tc.tk.kind, id)
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			assert.Contains(t, rec.Body.String(), msgTaxInUse)
			assert.Equal(t, int64(1), taxCount(t, db, tc.tk.table), "the refused delete removes nothing")
			_, err = tc.tk.public(db, slug)
			assert.NoError(t, err, "the public read still finds the row")
		})
	}
}

func TestTaxonomyDeleteUnlinkedRemovesRowFromPublicReads(t *testing.T) {
	for _, tk := range taxCases {
		t.Run(tk.table, func(t *testing.T) {
			_, c, db := usersSession(t)
			require.Equal(t, http.StatusSeeOther, createTax(c, tk.kind, "Свободная", nil).Code)
			id := taxIDOf(t, db, tk.table, "Свободная")
			slug := taxFieldByID(t, db, tk.table, "slug", id)
			require.NotEmpty(t, slug)
			_, err := tk.public(db, slug)
			require.NoError(t, err, "the public read finds the row before the delete")

			rec := deleteTax(c, tk.kind, id)
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
			assert.Equal(t, tk.kind.path+"?deleted=1", rec.Header().Get("Location"))
			assert.Equal(t, int64(0), taxCount(t, db, tk.table))
			_, err = tk.public(db, slug)
			assert.True(t, errors.Is(err, sql.ErrNoRows), "the public read no longer finds the row")
		})
	}
}

// The legacy post write checks its links again under the shared taxonomy lock. A delete that holds the exclusive lock
// makes it wait, and once the delete has committed the write is refused.
func TestTaxonomyDeleteWaitsForLegacyLinkWrite(t *testing.T) {
	cases := []struct {
		name   string
		commit bool
		status int
		left   int64
	}{
		{"legacy write commits first, so the delete sees the link", true, http.StatusUnprocessableEntity, 1},
		{"legacy write rolls back, so the delete proceeds", false, http.StatusSeeOther, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c, db := usersSession(t)
			ctx := context.Background()
			alpha := userIDOf(t, db, "alpha@ok.test")
			require.Equal(t, http.StatusSeeOther, createTax(c, categoryKind, "Гонка", nil).Code)
			id := taxIDOf(t, db, "categories", "Гонка")

			tx, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			require.NoError(t, lockTaxonomyShared(ctx, tx))
			_, err = tx.NewRaw(`INSERT INTO posts (title, slug, content, status, is_featured, category_id, user_id, created_at, updated_at)
				VALUES ('Гонка', 'gonka', '<p>x</p>', FALSE, FALSE, ?, ?, now(), now())`, id, alpha).Exec(ctx)
			require.NoError(t, err)

			path := categoryKind.path + "/" + strconv.FormatInt(id, 10) + "/delete"
			token := c.csrf(categoryKind.path)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				done <- c.send(http.MethodPost, path, url.Values{"csrf_token": {token}}, nil)
			}()
			select {
			case <-done:
				t.Fatal("the delete finished while the legacy write held the shared lock")
			case <-time.After(300 * time.Millisecond):
			}

			if tc.commit {
				require.NoError(t, tx.Commit())
			} else {
				require.NoError(t, tx.Rollback())
			}
			rec := <-done
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			assert.Equal(t, tc.left, taxCount(t, db, "categories"))
		})
	}
}

// writeLegacy refuses a category or tag that was deleted after the form was checked. The row link is never written.
func TestLegacyWriteRefusesLinksDeletedAfterValidation(t *testing.T) {
	srv, c, db := usersSession(t)
	ctx := context.Background()
	alpha := userIDOf(t, db, "alpha@ok.test")

	require.Equal(t, http.StatusSeeOther, createTax(c, categoryKind, "Удалённая", nil).Code)
	catID := taxIDOf(t, db, "categories", "Удалённая")
	taxExec(t, db, `DELETE FROM categories WHERE id = ?`, catID)
	_, _, err := srv.writeLegacy(ctx, nil, legacyValues{title: "Link", content: "<p>x</p>", authorID: alpha, categoryID: &catID}, nil)
	assert.ErrorIs(t, err, errCategoryGone)

	require.Equal(t, http.StatusSeeOther, createTax(c, tagKind, "Снятый", nil).Code)
	tagID := taxIDOf(t, db, "tags", "Снятый")
	taxExec(t, db, `DELETE FROM tags WHERE id = ?`, tagID)
	_, _, err = srv.writeLegacy(ctx, nil, legacyValues{title: "Link", content: "<p>x</p>", authorID: alpha, tags: []int64{tagID}}, nil)
	assert.ErrorIs(t, err, errTagGone)

	var posts int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM posts WHERE title = 'Ссылка'`).Scan(ctx, &posts))
	assert.Zero(t, posts, "neither refused write created a post")
}

func TestTaxonomyAuthorizationAndCSRF(t *testing.T) {
	srv, c, db := usersSession(t)
	require.Equal(t, http.StatusSeeOther, createTax(c, categoryKind, "Охраняемая", nil).Code)
	id := taxIDOf(t, db, "categories", "Охраняемая")
	before := taxCount(t, db, "categories")

	anon := newClient(t, srv.Handler())
	for _, p := range []string{"/admin/categories", "/admin/categories/new", "/admin/categories/" + strconv.FormatInt(id, 10),
		"/admin/tags", "/admin/tags/new", "/admin/comments"} {
		rec := anon.send(http.MethodGet, p, nil, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, p)
		assert.Equal(t, "/admin/login", rec.Header().Get("Location"), p)
	}

	rec := c.send(http.MethodPost, "/admin/categories", url.Values{"csrf_token": {"wrong"}, "title": {"Чужая"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = c.send(http.MethodPost, "/admin/categories/"+strconv.FormatInt(id, 10)+"/delete",
		url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, before, taxCount(t, db, "categories"), "refused requests change nothing")
	assert.Equal(t, "Охраняемая", taxFieldByID(t, db, "categories", "title", id))
}

package admin

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/repository"
)

// insertCommentRow writes a comment as the stored data looks: userID 0 stores NULL, which is an anonymous reader.
func insertCommentRow(t *testing.T, db *bun.DB, postID, userID int64, author, text string, status int) int64 {
	t.Helper()
	var user any
	if userID != 0 {
		user = userID
	}
	var id int64
	require.NoError(t, db.NewRaw(`INSERT INTO comments (author_name, text, user_id, post_id, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, now(), now()) RETURNING id`, author, text, user, postID, status).Scan(context.Background(), &id))
	return id
}

// commentAuthorOf reads the stored author fields, so a test can show that a moderation step left them alone.
func commentAuthorOf(t *testing.T, db *bun.DB, id int64) (string, int64) {
	t.Helper()
	var row struct {
		AuthorName string `bun:"author_name"`
		UserID     int64  `bun:"user_id"`
	}
	require.NoError(t, db.NewRaw(`SELECT COALESCE(author_name, '') AS author_name, COALESCE(user_id, 0) AS user_id
		FROM comments WHERE id = ?`, id).Scan(context.Background(), &row))
	return row.AuthorName, row.UserID
}

// publicComments returns the ids of the comments the public post page shows for the slug.
func publicComments(t *testing.T, db *bun.DB, slug string) []int64 {
	t.Helper()
	post, err := repository.NewPostRepository(db).FindPublishedBySlug(context.Background(), slug)
	require.NoError(t, err)
	ids := make([]int64, 0, len(post.Comments))
	for _, c := range post.Comments {
		ids = append(ids, int64(c.ID))
	}
	return ids
}

func TestCommentModerationTogglesPublicReadsAndKeepsAuthor(t *testing.T) {
	cases := []struct {
		name       string
		start      int
		linked     bool
		wantPublic bool
	}{
		{"anonymous hidden comment is shown", 0, false, true},
		{"anonymous shown comment is hidden", 1, false, false},
		{"account comment hidden is shown", 0, true, true},
		{"account comment shown is hidden", 1, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c, db := usersSession(t)
			alpha := userIDOf(t, db, "alpha@ok.test")
			var account int64
			if tc.linked {
				account = alpha
			}
			post := insertLegacyPost(t, db, "obsuzhdenie", "Article", "<p>x</p>", alpha)
			id := insertCommentRow(t, db, post, account, "Читатель", "Привет", tc.start)
			wantAuthor, wantUser := commentAuthorOf(t, db, id)

			path := "/admin/comments/" + strconv.FormatInt(id, 10)
			rec := c.send(http.MethodPost, path+"/toggle", url.Values{"csrf_token": {c.csrf(path)}}, nil)
			require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

			ids := publicComments(t, db, "obsuzhdenie")
			if tc.wantPublic {
				assert.Equal(t, []int64{id}, ids, "the public post page shows the comment")
			} else {
				assert.Empty(t, ids, "the public post page hides the comment")
			}
			gotAuthor, gotUser := commentAuthorOf(t, db, id)
			assert.Equal(t, wantAuthor, gotAuthor, "the reader's name is never changed")
			assert.Equal(t, wantUser, gotUser, "the account link is never changed")
		})
	}
}

func TestCommentToggleRefusedWithoutCSRFChangesNothing(t *testing.T) {
	_, c, db := usersSession(t)
	alpha := userIDOf(t, db, "alpha@ok.test")
	post := insertLegacyPost(t, db, "bez-tokena", "Article", "<p>x</p>", alpha)
	id := insertCommentRow(t, db, post, 0, "Читатель", "Привет", 0)

	rec := c.send(http.MethodPost, "/admin/comments/"+strconv.FormatInt(id, 10)+"/toggle",
		url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, publicComments(t, db, "bez-tokena"), "the comment stays hidden")
}

// Stored text is untrusted. The list excerpt and the card show it escaped, never as markup.
func TestCommentPagesEscapeStoredText(t *testing.T) {
	_, c, db := usersSession(t)
	alpha := userIDOf(t, db, "alpha@ok.test")
	post := insertLegacyPost(t, db, "ekranirovanie", "Article", "<p>x</p>", alpha)
	id := insertCommentRow(t, db, post, 0, "<i>автор</i>", `<b>жирный</b> & "кавычки"`, 1)

	list := c.send(http.MethodGet, "/admin/comments", nil, nil)
	require.Equal(t, http.StatusOK, list.Code)
	body := list.Body.String()
	assert.Contains(t, body, `id="comments"`)
	assert.Contains(t, body, `data-datatable`)
	assert.Contains(t, body, `<th data-orderable="false">Details</th>`)
	assert.Contains(t, body, `data-label="Text"`)
	assert.Contains(t, body, "&lt;b&gt;жирный&lt;/b&gt;")
	assert.NotContains(t, body, "<b>жирный</b>")
	assert.NotContains(t, body, "<i>автор</i>")

	card := c.send(http.MethodGet, "/admin/comments/"+strconv.FormatInt(id, 10), nil, nil)
	require.Equal(t, http.StatusOK, card.Code)
	assert.Contains(t, card.Body.String(), "&lt;b&gt;жирный&lt;/b&gt;")
	assert.NotContains(t, card.Body.String(), "<b>жирный</b>")
}

// Deleting a comment needs the confirmation page and a valid token. The post and the other comments are untouched.
func TestCommentDeleteNeedsConfirmationAndToken(t *testing.T) {
	_, c, db := usersSession(t)
	alpha := userIDOf(t, db, "alpha@ok.test")
	post := insertLegacyPost(t, db, "udalenie", "Article", "<p>x</p>", alpha)
	gone := insertCommentRow(t, db, post, 0, "Читатель", "Удалить меня", 1)
	kept := insertCommentRow(t, db, post, alpha, "Administrator", "Оставить", 1)
	path := "/admin/comments/" + strconv.FormatInt(gone, 10)

	confirm := c.send(http.MethodGet, path+"/delete", nil, nil)
	require.Equal(t, http.StatusOK, confirm.Code)
	assert.Contains(t, confirm.Body.String(), "Удалить меня")

	refused := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, refused.Code)
	assert.Equal(t, int64(2), commentCount(t, db), "a refused delete removes nothing")

	rec := c.send(http.MethodPost, path+"/delete", url.Values{"csrf_token": {c.csrf(path + "/delete")}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/admin/comments?deleted=1", rec.Header().Get("Location"))
	assert.Equal(t, int64(1), commentCount(t, db))
	assert.Equal(t, []int64{kept}, publicComments(t, db, "udalenie"), "the other comment and the post stay")
	assert.True(t, postExists(t, db, post))
}

func commentCount(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM comments`).Scan(context.Background(), &n))
	return n
}

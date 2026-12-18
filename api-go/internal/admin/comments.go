package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"api-go/internal/article"
)

// A comment is public when status is 1, as in the PHP admin: the toggle flips 1 to 0 and anything else to 1. Author
// name and account link are read as stored and never written here. Anonymous comments have no account, and are shown
// without one rather than with a stand-in author.

const (
	msgCommentNotFound  = "Comment not found."
	commentExcerptRunes = 160
	commentDateLayout   = "2006-01-02 15:04"
)

// The list reads at most commentExcerptRunes+1 characters of the text. The extra character tells excerpt whether to add
// the ellipsis, so a long body is never sent from the database to the list page.
const commentListCols = `c.id, COALESCE(c.author_name, '') AS author_name, LEFT(COALESCE(c.text, ''), 161) AS text,
	COALESCE(c.user_id, 0) AS user_id, c.status, COALESCE(c.created_at, to_timestamp(0)) AS created_at,
	c.post_id, COALESCE(p.title, '') AS post_title`

// commentCols reads the full text, for the card and the delete confirmation.
const commentCols = `c.id, COALESCE(c.author_name, '') AS author_name, COALESCE(c.text, '') AS text,
	COALESCE(c.user_id, 0) AS user_id, c.status, COALESCE(c.created_at, to_timestamp(0)) AS created_at,
	c.post_id, COALESCE(p.title, '') AS post_title`

const commentFrom = `FROM comments c LEFT JOIN posts p ON p.id = c.post_id`

type commentRow struct {
	ID         int64     `bun:"id"`
	AuthorName string    `bun:"author_name"`
	Text       string    `bun:"text"`
	UserID     int64     `bun:"user_id"`
	Status     int       `bun:"status"`
	CreatedAt  time.Time `bun:"created_at"`
	PostID     int64     `bun:"post_id"`
	PostTitle  string    `bun:"post_title"`
}

type commentItem struct {
	ID         int64
	AuthorName string
	Text       string
	Excerpt    string
	UserID     int64
	PostID     int64
	PostTitle  string
	Published  bool
	Date       string
	Unix       int64
}

type commentListPage struct {
	Title   string
	CSRF    string
	Message string
	Rows    []commentItem
}

type commentPage struct {
	Title   string
	CSRF    string
	Message string
	Issues  []article.Issue
	Item    commentItem
}

func commentItemFrom(c commentRow) commentItem {
	created := c.CreatedAt.UTC()
	return commentItem{
		ID:         c.ID,
		AuthorName: c.AuthorName,
		Text:       c.Text,
		Excerpt:    excerpt(c.Text, commentExcerptRunes),
		UserID:     c.UserID,
		PostID:     c.PostID,
		PostTitle:  c.PostTitle,
		Published:  c.Status == 1,
		Date:       created.Format(commentDateLayout),
		Unix:       created.Unix(),
	}
}

// excerpt shortens text to n runes. The result is still plain text; templates escape it.
func excerpt(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// commentPageFor loads one comment with its full text.
func (s *Server) commentPageFor(ctx context.Context, id int64) (commentPage, error) {
	var row commentRow
	err := s.db.NewRaw(`SELECT `+commentCols+` `+commentFrom+` WHERE c.id = ?`, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return commentPage{}, article.ErrNotFound
	}
	if err != nil {
		return commentPage{}, err
	}
	return commentPage{Title: "Comment " + strconv.FormatInt(id, 10), Item: commentItemFrom(row)}, nil
}

func (s *Server) commentFail(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) {
		http.Error(w, msgCommentNotFound, http.StatusNotFound)
		return
	}
	s.log.Error("comment request failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

// commentsList shows every comment, newest first, with excerpts only.
func (s *Server) commentsList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var rows []commentRow
	if err := s.db.NewRaw(`SELECT `+commentListCols+` `+commentFrom+` ORDER BY c.id DESC`).Scan(ctx, &rows); err != nil {
		s.commentFail(w, err)
		return
	}
	items := make([]commentItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, commentItemFrom(row))
	}
	page := commentListPage{Title: "Comments", CSRF: s.csrfToken(ctx), Rows: items}
	if r.URL.Query().Get("deleted") == "1" {
		page.Message = "Comment deleted."
	}
	s.renderPage(w, http.StatusOK, "comments_list.html", page)
}

func (s *Server) commentCard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	page, err := s.commentPageFor(ctx, id)
	if err != nil {
		s.commentFail(w, err)
		return
	}
	page.CSRF = s.csrfToken(ctx)
	if r.URL.Query().Get("saved") == "1" {
		page.Message = "Saved."
	}
	s.renderPage(w, http.StatusOK, "comment_view.html", page)
}

// commentToggle switches the public flag. The single UPDATE is atomic and changes nothing but the status.
func (s *Server) commentToggle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	if !s.csrfOK(r) {
		page, err := s.commentPageFor(ctx, id)
		if err != nil {
			s.commentFail(w, err)
			return
		}
		page.CSRF = s.csrfToken(ctx)
		page.Issues = []article.Issue{{Message: msgCSRF}}
		s.renderPage(w, http.StatusForbidden, "comment_view.html", page)
		return
	}
	var updated int64
	err := s.db.NewRaw(`UPDATE comments SET status = CASE WHEN status = 1 THEN 0 ELSE 1 END WHERE id = ? RETURNING id`,
		id).Scan(ctx, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		s.commentFail(w, article.ErrNotFound)
		return
	}
	if err != nil {
		s.commentFail(w, err)
		return
	}
	http.Redirect(w, r, "/admin/comments/"+strconv.FormatInt(id, 10)+"?saved=1", http.StatusSeeOther)
}

func (s *Server) commentDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	page, err := s.commentPageFor(ctx, id)
	if err != nil {
		s.commentFail(w, err)
		return
	}
	page.CSRF = s.csrfToken(ctx)
	s.renderPage(w, http.StatusOK, "comment_delete.html", page)
}

// commentDelete removes one comment. The post and the account are not touched.
func (s *Server) commentDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	if !s.csrfOK(r) {
		page, err := s.commentPageFor(ctx, id)
		if err != nil {
			s.commentFail(w, err)
			return
		}
		page.CSRF = s.csrfToken(ctx)
		page.Issues = []article.Issue{{Message: msgCSRF}}
		s.renderPage(w, http.StatusForbidden, "comment_delete.html", page)
		return
	}
	res, err := s.db.NewRaw(`DELETE FROM comments WHERE id = ?`, id).Exec(ctx)
	if err != nil {
		s.log.Error("comment not deleted")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		s.commentFail(w, article.ErrNotFound)
		return
	}
	http.Redirect(w, r, "/admin/comments?deleted=1", http.StatusSeeOther)
}

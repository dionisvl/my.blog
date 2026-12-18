package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/model"
)

func (s *Server) loadArticleMetadata(ctx context.Context, data *editorData) error {
	row, err := loadLegacy(ctx, s.db, data.ID, false)
	if err != nil {
		return err
	}
	tags, err := tagIDs(ctx, s.db, data.ID)
	if err != nil {
		return err
	}
	draft := draftFromRow(row, tags, false)
	data.Authors, data.Categories, data.Tags, err = s.legacyOptions(ctx, draft)
	data.Featured = row.Featured
	return err
}

func metadataValues(r *http.Request) (legacyValues, error) {
	var v legacyValues
	v.authorID, _ = strconv.ParseInt(r.PostForm.Get("author_id"), 10, 64)
	v.featured = r.PostForm.Get("is_featured") == "1"
	if raw := r.PostForm.Get("category_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return v, errCategoryGone
		}
		v.categoryID = &id
	}
	seen := map[int64]bool{}
	for _, raw := range r.PostForm["tag_id"] {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return v, errTagGone
		}
		if !seen[id] {
			v.tags = append(v.tags, id)
			seen[id] = true
		}
	}
	return v, nil
}

func (s *Server) articleMetadata(w http.ResponseWriter, r *http.Request) {
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	ctx := r.Context()
	if !s.csrfOK(r) {
		s.saveFailure(ctx, w, id, locale, http.StatusForbidden, nil, nil, msgCSRF)
		return
	}
	v, err := metadataValues(r)
	if err == nil {
		err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if err := lockTaxonomyShared(ctx, tx); err != nil {
				return err
			}
			if err := article.LockAuthor(ctx, tx, v.authorID); err != nil {
				return err
			}
			row, err := loadLegacy(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if row.Route != model.RouteModeNeutral {
				return errNotModular
			}
			if _, sent := r.PostForm["category_id"]; !sent {
				v.categoryID = row.CategoryID
			}
			if err := checkLegacyLinks(ctx, tx, v); err != nil {
				return err
			}
			if _, err := tx.NewRaw(`UPDATE posts SET user_id=?,category_id=?,is_featured=?,updated_at=now() WHERE id=?`, v.authorID, v.categoryID, v.featured, id).Exec(ctx); err != nil {
				return err
			}
			return syncTags(ctx, tx, id, v.tags)
		})
	}
	switch {
	case err == nil:
		http.Redirect(w, r, articlePath(id, locale)+"?metadata=1", http.StatusSeeOther)
	case errors.Is(err, errCategoryGone):
		s.saveFailure(ctx, w, id, locale, http.StatusUnprocessableEntity, nil, []article.Issue{{Path: "/category_id", Code: "category_missing", Message: "Choose an existing category."}}, msgRefused)
	case errors.Is(err, errTagGone):
		s.saveFailure(ctx, w, id, locale, http.StatusUnprocessableEntity, nil, []article.Issue{{Path: "/tag_id", Code: "tag_missing", Message: "Choose existing tags."}}, msgRefused)
	case errors.Is(err, errNotModular):
		s.editorError(w, err)
	default:
		status, issues, msg := s.failure(err)
		s.saveFailure(ctx, w, id, locale, status, nil, issues, msg)
	}
}

type articleDeleteData struct {
	deletePage
	Locale string
}

func (s *Server) articleDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	row, err := loadLegacy(ctx, s.db, id, false)
	if err == nil && row.Route != model.RouteModeNeutral {
		err = errNotModular
	}
	if err != nil {
		s.editorError(w, err)
		return
	}
	page := articleDeleteData{deletePage: deletePage{ID: id, Title: row.Title, Slug: row.Slug, CSRF: s.csrfToken(ctx)}, Locale: locale}
	err = s.db.NewRaw(`SELECT (SELECT count(*) FROM post_locales WHERE post_id=?),
 (SELECT count(*) FROM post_tags WHERE post_id=?),
 (SELECT count(*) FROM posts_likes WHERE post_id=?),
 (SELECT count(*) FROM comments WHERE post_id=?)`, id, id, id, id).Scan(ctx, &page.Translations, &page.Tags, &page.Likes, &page.Comments)
	if err != nil {
		s.editorError(w, err)
		return
	}
	s.renderPage(w, http.StatusOK, "article_delete.html", page)
}

func (s *Server) articleDelete(w http.ResponseWriter, r *http.Request) {
	id, _, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	if !s.csrfOK(r) {
		http.Error(w, msgCSRF, http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var image string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		row, err := loadLegacy(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if row.Route != model.RouteModeNeutral {
			return errNotModular
		}
		image = derefText(row.Image)
		for _, table := range []string{"post_tags", "posts_likes", "comments"} {
			if _, err := tx.NewRaw(`DELETE FROM `+table+` WHERE post_id=?`, id).Exec(ctx); err != nil {
				return err
			}
		}
		_, err = tx.NewRaw(`DELETE FROM posts WHERE id=?`, id).Exec(ctx)
		return err
	})
	if err != nil {
		s.editorError(w, err)
		return
	}
	if image != "" {
		s.releaseCover(ctx, image)
	}
	http.Redirect(w, r, landingPath, http.StatusSeeOther)
}

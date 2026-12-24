package admin

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"

	"api-go/internal/model"
)

// announceArticle tells search engines that a locale page changed. Drafts are never announced; withdrawn announces a
// page that has just stopped being public, so engines drop it.
func (s *Server) announceArticle(ctx context.Context, id int64, locale string, withdrawn bool) {
	var row struct {
		Slug   string `bun:"slug"`
		Public bool   `bun:"public"`
	}
	err := s.db.NewRaw(`SELECT p.slug, (pl.published_at IS NOT NULL AND NOT p.status) AS public
		FROM post_locales AS pl JOIN posts AS p ON p.id = pl.post_id
		WHERE pl.post_id = ? AND pl.locale = ?`, id, locale).Scan(ctx, &row)
	if err != nil {
		s.announceFailed(err)
		return
	}
	if row.Public || withdrawn {
		s.indexNow.Notify("/" + locale + "/post/" + url.PathEscape(row.Slug))
	}
}

// announceLegacy does the same for a public legacy post.
func (s *Server) announceLegacy(ctx context.Context, id int64) {
	var slug string
	err := s.db.NewRaw(`SELECT slug FROM posts WHERE id = ? AND route_mode = ? AND NOT status`,
		id, model.RouteModeLegacy).Scan(ctx, &slug)
	if err != nil {
		s.announceFailed(err)
		return
	}
	s.indexNow.Notify("/post/" + url.PathEscape(slug))
}

func (s *Server) announceFailed(err error) {
	if !errors.Is(err, sql.ErrNoRows) {
		s.log.Warn("indexnow lookup failed", slog.String("error", err.Error()))
	}
}

package repository

import (
	"context"

	"github.com/uptrace/bun"

	"api-go/internal/model"
)

// SitemapRepository lists every public page the generated sitemap advertises.
type SitemapRepository interface {
	FindSitemap(ctx context.Context) (*model.Sitemap, error)
}

type sitemapRepository struct {
	db       *bun.DB
	articles ArticleRepository
}

func NewSitemapRepository(db *bun.DB) SitemapRepository {
	return &sitemapRepository{db: db, articles: NewArticleRepository(db)}
}

// FindSitemap reads the canonical public URLs: legacy posts, published locales of modular articles, and the
// categories and tags that have at least one public post.
func (r *sitemapRepository) FindSitemap(ctx context.Context) (*model.Sitemap, error) {
	var s model.Sitemap
	var err error
	if s.Articles, err = r.articles.FindPublishedSitemapLocales(ctx); err != nil {
		return nil, err
	}
	if err = r.db.NewRaw(`SELECT p.slug, max(coalesce(p.updated_at, p.created_at)) AS updated_at
		FROM posts AS p WHERE p.route_mode = ? AND p.status = FALSE
		GROUP BY p.slug ORDER BY p.slug`, model.RouteModeLegacy).Scan(ctx, &s.LegacyPosts); err != nil {
		return nil, err
	}
	if err = r.db.NewRaw(`SELECT DISTINCT c.slug FROM categories AS c
		JOIN posts AS p ON p.category_id = c.id
		WHERE p.status = FALSE AND `+publishedVisibilityExpr+` ORDER BY c.slug`).Scan(ctx, &s.Categories); err != nil {
		return nil, err
	}
	if err = r.db.NewRaw(`SELECT DISTINCT t.slug FROM tags AS t
		JOIN post_tags AS pt ON pt.tag_id = t.id
		JOIN posts AS p ON p.id = pt.post_id
		WHERE p.status = FALSE AND `+publishedVisibilityExpr+` ORDER BY t.slug`).Scan(ctx, &s.Tags); err != nil {
		return nil, err
	}
	return &s, nil
}

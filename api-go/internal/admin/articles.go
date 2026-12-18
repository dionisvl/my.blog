package admin

import (
	"context"
	"database/sql"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"api-go/internal/model"
)

const dateLayout = "02.01.2006 15:04"

// summary holds the dashboard counters shown above the article list.
type summary struct {
	Posts      int64
	Categories int64
	Users      int64
}

// articleRow is one entry of the unified list, with a variable-length set of translations.
// LegacyState is the filter state of a legacy post as a whole (published, hidden, draft) or none.
type articleRow struct {
	ID                int64
	Title             string
	Slug              string
	Search            string // titles only (working and translated), for the search box
	TypeLabel         string
	Modular           bool   // true for modular anchors, which have an editor
	EditURL           string // the edit form: the legacy form, or the modular editor's RU tab
	TypeURL           string // canonical /post/{slug} of a visible legacy post, otherwise empty
	LegacyState       string
	Translations      []translationCell
	AddTranslationURL string
	Views             int64
	DateUnix          int64
	DateLabel         string
}

type localeRecord struct {
	title     string
	published bool
}

// articleRecord is one post with its locale rows. It carries no document, summary or auth data.
type articleRecord struct {
	id, views int64
	title     string
	slug      string
	route     string
	hidden    bool // posts.status = true
	created   *time.Time
	original  sql.NullString
	locales   map[string]localeRecord
}

// loadDashboard runs two queries in total: the counters, and one join of posts with their locales.
func (s *Server) loadDashboard(ctx context.Context) (summary, []articleRow, error) {
	var sum summary
	if err := s.db.QueryRowContext(ctx,
		`SELECT (SELECT count(*) FROM posts), (SELECT count(*) FROM categories), (SELECT count(*) FROM users)`,
	).Scan(&sum.Posts, &sum.Categories, &sum.Users); err != nil {
		return sum, nil, err
	}
	recs, err := s.loadArticles(ctx)
	if err != nil {
		return sum, nil, err
	}
	return sum, buildRows(recs), nil
}

// loadArticles returns posts newest first. Rows of one post are adjacent because the order ends with
// the post's own unique keys.
func (s *Server) loadArticles(ctx context.Context) ([]*articleRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.title, p.slug, p.status, p.route_mode, p.views_count, p.created_at, p.original_locale,
		       pl.locale, pl.published_at IS NOT NULL, pl.title
		FROM posts AS p
		LEFT JOIN post_locales AS pl ON pl.post_id = p.id
		ORDER BY p.created_at DESC NULLS LAST, p.id DESC, pl.locale`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*articleRecord
	var cur *articleRecord
	for rows.Next() {
		var (
			r           articleRecord
			locale      sql.NullString
			localeTitle sql.NullString
			published   bool
		)
		if err := rows.Scan(&r.id, &r.title, &r.slug, &r.hidden, &r.route, &r.views, &r.created, &r.original,
			&locale, &published, &localeTitle); err != nil {
			return nil, err
		}
		if cur == nil || cur.id != r.id {
			r.locales = map[string]localeRecord{}
			cur = &r
			out = append(out, cur)
		}
		if locale.Valid {
			cur.locales[locale.String] = localeRecord{title: localeTitle.String, published: published}
		}
	}
	return out, rows.Err()
}

// buildRows decides each post's links. A slug links only from its lowest publicly visible id, so
// duplicate legacy slugs never point at a different post's translations.
func buildRows(recs []*articleRecord) []articleRow {
	anchor := map[string]int64{}
	for _, r := range recs {
		if !r.visible() || !slugLinkable(r.slug) {
			continue
		}
		if cur, ok := anchor[r.slug]; !ok || r.id < cur {
			anchor[r.slug] = r.id
		}
	}

	rows := make([]articleRow, 0, len(recs))
	for _, r := range recs {
		canLink := r.visible() && slugLinkable(r.slug) && anchor[r.slug] == r.id
		rows = append(rows, r.row(canLink))
	}
	return rows
}

// visible mirrors the public rule: a legacy post is public when not hidden; a modular anchor also
// needs at least one published locale.
func (r *articleRecord) visible() bool {
	if r.hidden {
		return false
	}
	if r.route == model.RouteModeLegacy {
		return true
	}
	for _, l := range r.locales {
		if l.published {
			return true
		}
	}
	return false
}

// slugLinkable rejects slugs that cannot form a public path segment.
func slugLinkable(slug string) bool {
	return slug != "" && slug != "." && slug != ".." && !strings.ContainsAny(slug, "/\\")
}

func (r *articleRecord) row(canLink bool) articleRow {
	visible := r.visible()
	out := articleRow{ID: r.id, Title: r.title, Slug: r.slug, Views: r.views, DateLabel: "—"}

	if r.route == model.RouteModeLegacy {
		out.EditURL = "/admin/posts/" + strconv.FormatInt(r.id, 10) + "/edit"
	} else {
		out.EditURL = articlePath(r.id, model.LocaleRU)
	}
	out.Search = r.title + " " + r.slug
	for _, l := range r.locales {
		out.Search += " " + l.title
	}
	if r.created != nil {
		out.DateUnix = r.created.Unix()
		out.DateLabel = r.created.UTC().Format(dateLayout)
	}

	if r.route != model.RouteModeLegacy {
		out.TypeLabel, out.Modular = "Modular", true
		out.LegacyState = "none"
	} else {
		// The canonical /post/{slug} serves every visible legacy post, whether or not it is classified.
		out.TypeLabel, out.LegacyState = "Legacy, draft", "draft"
		if visible {
			out.TypeLabel, out.LegacyState = "Legacy, published, link disabled", "hidden"
			if canLink {
				out.TypeLabel, out.LegacyState = "Legacy, published", "published"
				out.TypeURL = "/post/" + url.PathEscape(r.slug)
			}
		}
	}

	codes := map[string]bool{}
	for code := range r.locales {
		codes[code] = true
	}
	if r.original.Valid {
		codes[r.original.String] = true
	}
	var sorted []string
	for code := range codes {
		sorted = append(sorted, code)
	}
	sort.Strings(sorted)
	for _, code := range sorted {
		state, label, href := r.cell(code, visible, canLink)
		if state == "none" {
			continue
		}
		edit := articlePath(r.id, code)
		if r.route == model.RouteModeLegacy && r.original.String == code {
			edit = out.EditURL
		}
		out.Translations = append(out.Translations, translationCell{Locale: code, Code: strings.ToUpper(code), State: state, Label: label, URL: href, EditURL: edit})
	}
	if out.Modular && len(out.Translations) > 0 {
		if _, exists := r.locales[model.LocaleRU]; !exists {
			out.EditURL = out.Translations[0].EditURL
		}
	}
	if out.Modular || r.original.Valid {
		for _, l := range contentLanguages {
			if !codes[l.Code] {
				out.AddTranslationURL = articlePath(r.id, l.Code)
				break
			}
		}
	}
	return out
}

// cell describes one translation. A classified legacy original shows its state without a link,
// since the canonical link sits in the type cell. Translations link under /{locale}/post/{slug}.
// An unclassified legacy post has no language columns: no locale is invented for it.
func (r *articleRecord) cell(loc string, visible, canLink bool) (state, label, href string) {
	if r.route == model.RouteModeLegacy {
		if !r.original.Valid {
			return "none", "—", ""
		}
		if r.original.String == loc {
			switch {
			case !visible:
				return "draft", "original, draft", ""
			case !canLink:
				return "hidden", "original, link disabled", ""
			default:
				return "published", "original", ""
			}
		}
	}

	l, exists := r.locales[loc]
	switch {
	case !exists:
		return "missing", "missing", ""
	case !l.published:
		return "draft", "draft", ""
	case !visible:
		return "hidden", "published, hidden", ""
	case !canLink:
		return "hidden", "published, link disabled", ""
	default:
		return "published", "published", "/" + loc + "/post/" + url.PathEscape(r.slug)
	}
}

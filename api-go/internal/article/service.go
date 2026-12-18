package article

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"api-go/internal/model"
)

// Service is the only writer of modular articles and classified legacy translations. Every transition runs in
// one transaction that locks the anchor row (SELECT ... FOR UPDATE) before it reads any state, so visibility is
// derived from a consistent view. A refused transition rolls back and leaves the database unchanged.
type Service struct {
	db  *bun.DB
	now func() time.Time
}

// NewService returns a Service on db.
func NewService(db *bun.DB) *Service {
	return &Service{db: db, now: time.Now}
}

// AnchorInput describes a new modular article.
type AnchorInput struct {
	Slug          string
	PrimaryLocale string
	WorkingTitle  string
	AuthorID      int64
}

// LocaleView is the stored state of one locale, including unpublished drafts. It is for administrators only;
// public readers use the repository, which never returns drafts.
type LocaleView struct {
	Draft         LocaleDraft
	SchemaVersion int
	Published     bool
	PublishedAt   *time.Time
}

// anchorRow is the row-lock target: the posts columns the transitions read.
type anchorRow struct {
	ID       int64   `bun:"id"`
	Slug     string  `bun:"slug"`
	Route    string  `bun:"route_mode"`
	Hidden   bool    `bun:"status"`
	Original *string `bun:"original_locale"`
	Primary  *string `bun:"primary_locale"`
}

func (a anchorRow) modular() bool { return a.Route == model.RouteModeNeutral }

// localeRow is one post_locales row.
type localeRow struct {
	PostID          int64      `bun:"post_id"`
	Locale          string     `bun:"locale"`
	SchemaVersion   int        `bun:"schema_version"`
	Title           string     `bun:"title"`
	Summary         string     `bun:"summary"`
	MetaTitle       *string    `bun:"meta_title"`
	MetaDescription *string    `bun:"meta_description"`
	Document        string     `bun:"document"`
	PublishedAt     *time.Time `bun:"published_at"`
}

const localeColumns = `post_id, locale, schema_version, title, summary, meta_title, meta_description, ` +
	`document::text AS document, published_at`

// CreateAnchor creates a hidden modular anchor (status = true). Nothing is public until a locale is published.
// The slug is checked against every post, under an advisory lock on the slug.
func (s *Service) CreateAnchor(ctx context.Context, in AnchorInput) (int64, error) {
	if issues := anchorIssues(in); len(issues) > 0 {
		return 0, &ValidationError{Issues: issues}
	}

	var id int64
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := LockAuthor(ctx, tx, in.AuthorID); err != nil {
			return err
		}
		slug := in.Slug
		if slug == "" {
			generated, err := UniqueSlug(ctx, tx, in.WorkingTitle)
			if err != nil {
				return err
			}
			slug = generated
		} else if err := requireFreeSlug(ctx, tx, slug); err != nil {
			return err
		}

		now := s.now()
		return tx.NewRaw(`
			INSERT INTO posts (title, slug, content, description, status, is_featured, views_count,
			                   route_mode, primary_locale, user_id, created_at, updated_at)
			VALUES (?, ?, '', '', TRUE, FALSE, 0, ?, ?, ?, ?, ?)
			RETURNING id`,
			in.WorkingTitle, slug, model.RouteModeNeutral, in.PrimaryLocale, in.AuthorID, now, now,
		).Scan(ctx, &id)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func anchorIssues(in AnchorInput) []Issue {
	var issues []Issue
	if !model.IsSupportedLocale(in.PrimaryLocale) {
		issues = append(issues, Issue{Path: "/primary_locale", Code: CodeUnsupportedLocale, Message: "primary_locale must be one of: ru, en."})
	}
	if in.Slug != "" && (!slugRe.MatchString(in.Slug) || len(in.Slug) > 255) {
		issues = append(issues, Issue{Path: "/slug", Code: "invalid_slug",
			Message: "Slug must be lower-case latin words and digits separated by single hyphens (max 255 chars)."})
	}
	if strings.TrimSpace(in.WorkingTitle) == "" || utf8.RuneCountInString(in.WorkingTitle) > maxTitleChars {
		issues = append(issues, Issue{Path: "/title", Code: "invalid_title", Message: "A working title of 1-255 characters is required."})
	}
	return issues
}

// SaveDraft validates and stores one locale. A locale that is already published stays live: its new content is
// checked for publication and the anchor card is refreshed in the same transaction. The stored document is the
// normalized one, so sanitized HTML is what readers get.
func (s *Service) SaveDraft(ctx context.Context, postID int64, locale string, d LocaleDraft, actor *int64) error {
	doc := Normalize(d.Document)

	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockAnchor(ctx, tx, postID)
		if err != nil {
			return err
		}
		if err := checkLocale(a, locale); err != nil {
			return err
		}
		if err := checkLegacySlug(ctx, tx, a); err != nil {
			return err
		}

		row, found, err := findLocale(ctx, tx, postID, locale)
		if err != nil {
			return err
		}
		if err := checkStoredSchema(row, found); err != nil {
			return err
		}
		live := found && row.PublishedAt != nil

		mode := Draft
		if live {
			mode = Publication
		}
		issues := append(metadataIssues(d.Title, d.Summary, d.MetaTitle, d.MetaDescription, live), Validate(doc, mode, locale)...)
		if len(issues) > 0 {
			return &ValidationError{Issues: issues}
		}

		now := s.now()
		if err := storeLocale(ctx, tx, postID, locale, found, d, doc, actor, now); err != nil {
			return err
		}
		if live && a.modular() {
			return syncAnchor(ctx, tx, a, now)
		}
		return nil
	})
}

// Publish makes the stored content of a locale public after full publication validation.
func (s *Service) Publish(ctx context.Context, postID int64, locale string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockAnchor(ctx, tx, postID)
		if err != nil {
			return err
		}
		if err := checkLocale(a, locale); err != nil {
			return err
		}
		if !a.modular() && a.Hidden {
			return &StateError{Message: "The legacy original is no longer published."}
		}
		if err := checkLegacySlug(ctx, tx, a); err != nil {
			return err
		}

		row, found, err := findLocale(ctx, tx, postID, locale)
		if err != nil {
			return err
		}
		if !found {
			return &StateError{Message: fmt.Sprintf("Locale %q has no content to publish.", locale)}
		}
		if err := checkStoredSchema(row, found); err != nil {
			return err
		}
		doc, err := Parse([]byte(row.Document))
		if err != nil {
			return err
		}
		issues := append(metadataIssues(row.Title, row.Summary, row.MetaTitle, row.MetaDescription, true),
			Validate(doc, Publication, locale)...)
		if len(issues) > 0 {
			return &ValidationError{Issues: issues}
		}

		now := s.now()
		if err := setPublished(ctx, tx, postID, locale, &now, now); err != nil {
			return err
		}
		if a.modular() {
			return syncAnchor(ctx, tx, a, now)
		}
		return nil
	})
}

// Unpublish withdraws one locale. When the last published locale of a modular article goes, the anchor is hidden.
func (s *Service) Unpublish(ctx context.Context, postID int64, locale string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockAnchor(ctx, tx, postID)
		if err != nil {
			return err
		}
		if err := checkLocale(a, locale); err != nil {
			return err
		}

		row, found, err := findLocale(ctx, tx, postID, locale)
		if err != nil {
			return err
		}
		if !found || row.PublishedAt == nil {
			return &StateError{Message: fmt.Sprintf("Locale %q is not published.", locale)}
		}

		now := s.now()
		if err := setPublished(ctx, tx, postID, locale, nil, now); err != nil {
			return err
		}
		if a.modular() {
			return syncAnchor(ctx, tx, a, now)
		}
		return nil
	})
}

// ReadLocale returns the stored content of one locale, drafts included. It is for the editor, not for readers.
func (s *Service) ReadLocale(ctx context.Context, postID int64, locale string) (LocaleView, error) {
	var row localeRow
	err := s.db.NewRaw(`SELECT `+localeColumns+` FROM post_locales WHERE post_id = ? AND locale = ?`,
		postID, locale).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return LocaleView{}, ErrNotFound
	}
	if err != nil {
		return LocaleView{}, err
	}

	doc, err := Parse([]byte(row.Document))
	if err != nil {
		return LocaleView{}, err
	}
	return LocaleView{
		Draft: LocaleDraft{
			Title:           row.Title,
			Summary:         row.Summary,
			MetaTitle:       row.MetaTitle,
			MetaDescription: row.MetaDescription,
			Document:        doc,
		},
		SchemaVersion: row.SchemaVersion,
		Published:     row.PublishedAt != nil,
		PublishedAt:   row.PublishedAt,
	}, nil
}

// VerificationWarnings reports published locales whose verified_at dates disagree. Facts live per locale, so
// the warning asks an editor to review them. It returns nothing for fewer than two locales or equal dates.
func (s *Service) VerificationWarnings(ctx context.Context, postID int64) ([]string, error) {
	var rows []localeRow
	err := s.db.NewRaw(`SELECT `+localeColumns+` FROM post_locales
		WHERE post_id = ? AND published_at IS NOT NULL ORDER BY published_at ASC, locale ASC`, postID).Scan(ctx, &rows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if len(rows) < 2 {
		return nil, nil
	}

	distinct := map[string]bool{}
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		doc, err := Parse([]byte(r.Document))
		if err != nil {
			return nil, err
		}
		date, isStr := doc["verified_at"].(string)
		if isStr {
			parts = append(parts, r.Locale+": "+date)
		} else {
			parts = append(parts, r.Locale+": not set")
			date = ""
		}
		distinct[date] = true
	}

	if len(distinct) == 1 {
		return nil, nil
	}
	return []string{fmt.Sprintf("Published locales have different verified_at dates (%s); review the facts in each locale.",
		strings.Join(parts, ", "))}, nil
}

// lockAnchor takes the row lock of the anchor before anything else is read.
func lockAnchor(ctx context.Context, tx bun.Tx, postID int64) (anchorRow, error) {
	var a anchorRow
	err := tx.NewRaw(`SELECT id, slug, route_mode, status, original_locale, primary_locale
		FROM posts WHERE id = ? FOR UPDATE`, postID).Scan(ctx, &a)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func findLocale(ctx context.Context, tx bun.Tx, postID int64, locale string) (localeRow, bool, error) {
	var row localeRow
	err := tx.NewRaw(`SELECT `+localeColumns+` FROM post_locales WHERE post_id = ? AND locale = ?`,
		postID, locale).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	return row, err == nil, err
}

// checkLegacySlug refuses a legacy translation whose slug identifies more than one post, because the public
// canonical URL then cannot be resolved. Modular anchors are never ambiguous: creation refuses taken slugs.
func checkLegacySlug(ctx context.Context, tx bun.Tx, a anchorRow) error {
	if a.modular() {
		return nil
	}
	var n int
	if err := tx.NewRaw(`SELECT count(*) FROM posts WHERE slug = ?`, a.Slug).Scan(ctx, &n); err != nil {
		return err
	}
	if n > 1 {
		return &ConflictError{Code: CodeSlugAmbiguous,
			Message: fmt.Sprintf("Slug %q identifies more than one post; the canonical translation cannot be resolved.", a.Slug)}
	}
	return nil
}

// storeLocale inserts or overwrites the content of one locale. Publication state is not touched.
func storeLocale(ctx context.Context, tx bun.Tx, postID int64, locale string, exists bool, d LocaleDraft, doc Document,
	actor *int64, now time.Time) error {
	encoded, err := Encode(doc)
	if err != nil {
		return err
	}
	search := SearchText(doc)

	if exists {
		_, err = tx.NewRaw(`UPDATE post_locales SET schema_version = ?, title = ?, summary = ?, meta_title = ?,
			meta_description = ?, search_text = ?, document = CAST(? AS jsonb), updated_at = ?
			WHERE post_id = ? AND locale = ?`,
			SchemaVersion, d.Title, d.Summary, d.MetaTitle, d.MetaDescription, search, string(encoded), now,
			postID, locale).Exec(ctx)
		return err
	}
	_, err = tx.NewRaw(`INSERT INTO post_locales (post_id, locale, schema_version, title, summary, meta_title,
		meta_description, search_text, document, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, CAST(? AS jsonb), ?, ?, ?)`,
		postID, locale, SchemaVersion, d.Title, d.Summary, d.MetaTitle, d.MetaDescription, search, string(encoded),
		actor, now, now).Exec(ctx)
	return err
}

// setPublished sets or clears published_at and stamps updated_at, as PostLocale::publish and ::unpublish do.
// A nil at withdraws the locale.
func setPublished(ctx context.Context, tx bun.Tx, postID int64, locale string, at *time.Time, now time.Time) error {
	_, err := tx.NewRaw(`UPDATE post_locales SET published_at = ?, updated_at = ? WHERE post_id = ? AND locale = ?`,
		at, now, postID, locale).Exec(ctx)
	return err
}

// syncAnchor copies the card fields of a modular anchor from one published locale: the primary locale when it is
// published, otherwise the earliest published one. Visibility follows: any published locale makes the anchor
// public (status = false), none hides it again (status = true). The summary is stored HTML-escaped, because the
// frontend renders posts.description raw.
func syncAnchor(ctx context.Context, tx bun.Tx, a anchorRow, now time.Time) error {
	primary := ""
	if a.Primary != nil {
		primary = *a.Primary
	}
	var card struct {
		Title   string `bun:"title"`
		Summary string `bun:"summary"`
	}
	err := tx.NewRaw(`SELECT title, summary FROM post_locales
		WHERE post_id = ? AND published_at IS NOT NULL
		ORDER BY (locale = ?) DESC, published_at ASC, locale ASC LIMIT 1`, a.ID, primary).Scan(ctx, &card)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.NewRaw(`UPDATE posts SET status = TRUE, updated_at = ? WHERE id = ?`, now, a.ID).Exec(ctx)
		return err
	}
	if err != nil {
		return err
	}

	escaped := escaper.Replace(card.Summary)
	_, err = tx.NewRaw(`UPDATE posts SET title = ?, description = ?, content = ?, status = FALSE, updated_at = ?
		WHERE id = ?`, card.Title, escaped, "<p>"+escaped+"</p>", now, a.ID).Exec(ctx)
	return err
}

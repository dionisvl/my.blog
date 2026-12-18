package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"api-go/internal/article"
)

// Categories and tags: titled rows with a transliterated, unique slug. Only categories carry text. Neither table has a
// foreign key from the posts or post_tags tables, so a delete checks the links inside the transaction that deletes the
// row. Legacy post writes take the shared side of taxonomyLockKey and check the rows they link; deletes and creates
// take the exclusive side. A write that sees the row gone is refused instead of linking it.
const taxonomyLockKey = 726349204

const (
	msgTaxTitle      = "Name must be between 1 and 255 characters."
	msgTaxTitleTaken = "This name is already in use."
	msgTaxSlug       = "The name cannot produce a slug. Change the name."
	msgTaxInUse      = "This entry is used by articles or portfolio entries. Remove those links before deleting it."
	msgTaxNotFound   = "Entry not found."
	maxTaxSlugTries  = 1000
)

var (
	errTaxRefused   = errors.New("admin: taxonomy change refused")
	errTaxSlug      = errors.New("admin: no slug for the title")
	errCategoryGone = errors.New("admin: category not found")
	errTagGone      = errors.New("admin: tag not found")
)

// taxonomyKind holds everything that differs between categories and tags. Table and column names are constants.
type taxonomyKind struct {
	table    string
	alias    string
	path     string
	heading  string
	newTitle string
	text     bool
	cols     string
	postsSQL string
	countSQL string
	extraSQL string
}

var categoryKind = taxonomyKind{
	table: "categories", alias: "c", path: "/admin/categories", heading: "Categories", newTitle: "New category", text: true,
	cols: `c.id, c.title, c.slug, COALESCE(c.detail_text, '') AS detail_text, COALESCE(c.preview_text, '') AS preview_text,
		(SELECT count(*) FROM posts p WHERE p.category_id = c.id) AS posts`,
	postsSQL: `SELECT p.id, p.title, p.route_mode FROM posts p WHERE p.category_id = ? ORDER BY p.id LIMIT 50`,
	countSQL: `SELECT count(*) FROM posts p WHERE p.category_id = ?`,
	extraSQL: `SELECT count(*) FROM portfolios WHERE category_id = ?`,
}

// Links are counted by tag_id alone. post_tags has no foreign key, so a link whose post is gone still blocks the delete.
var tagKind = taxonomyKind{
	table: "tags", alias: "t", path: "/admin/tags", heading: "Tags", newTitle: "New tag",
	cols: `t.id, t.title, t.slug, '' AS detail_text, '' AS preview_text,
		(SELECT count(*) FROM post_tags pt WHERE pt.tag_id = t.id) AS posts`,
	postsSQL: `SELECT p.id, p.title, p.route_mode FROM post_tags pt JOIN posts p ON p.id = pt.post_id
		WHERE pt.tag_id = ? ORDER BY p.id LIMIT 50`,
	countSQL: `SELECT count(*) FROM post_tags WHERE tag_id = ?`,
}

func (k taxonomyKind) listSQL() string {
	return "SELECT " + k.cols + " FROM " + k.table + " " + k.alias + " ORDER BY " + k.alias + ".title, " + k.alias + ".id"
}

func (k taxonomyKind) oneSQL() string {
	return "SELECT " + k.cols + " FROM " + k.table + " " + k.alias + " WHERE " + k.alias + ".id = ?"
}

// taxRow is one category or tag. Tags leave the text fields empty.
type taxRow struct {
	ID          int64  `bun:"id"`
	Title       string `bun:"title"`
	Slug        string `bun:"slug"`
	DetailText  string `bun:"detail_text"`
	PreviewText string `bun:"preview_text"`
	Posts       int64  `bun:"posts"`
}

// taxLink is a post that uses a category or tag. Only legacy posts have an edit page in this admin.
type taxLink struct {
	ID        int64  `bun:"id"`
	Title     string `bun:"title"`
	RouteMode string `bun:"route_mode"`
}

type taxListPage struct {
	Title   string
	CSRF    string
	Message string
	Heading string
	Path    string
	Text    bool
	Rows    []taxRow
}

type taxFormPage struct {
	Title   string
	CSRF    string
	Message string
	Heading string
	Path    string
	Text    bool
	ID      int64
	Name    string
	Detail  string
	Preview string
	Slug    string
	Posts   int64
	Issues  []article.Issue
}

type taxDeletePage struct {
	Title    string
	CSRF     string
	Heading  string
	Path     string
	ID       int64
	Name     string
	Posts    int64
	Extra    int64
	HasExtra bool
	Links    []taxLink
	Issues   []article.Issue
}

// taxInput is the posted form. Tags send only the title.
type taxInput struct {
	title, detail, preview string
}

func taxInputFrom(r *http.Request) taxInput {
	return taxInput{
		title:   r.PostForm.Get("title"),
		detail:  r.PostForm.Get("detail_text"),
		preview: r.PostForm.Get("preview_text"),
	}
}

// checkTaxTitle trims the title and checks its length. Titles are compared without case when checking duplicates.
func checkTaxTitle(raw string) (string, []article.Issue) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n == 0 || n > 255 {
		return name, []article.Issue{{Path: "/title", Message: msgTaxTitle}}
	}
	return name, nil
}

// lockTaxonomy takes the exclusive taxonomy lock until the transaction ends. Creates, edits and deletes hold it.
func lockTaxonomy(ctx context.Context, tx bun.Tx) error {
	_, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, taxonomyLockKey).Exec(ctx)
	return err
}

// lockTaxonomyShared takes the shared taxonomy lock. Legacy post writes hold it while they link categories and tags,
// so a concurrent delete waits for them and then sees the link.
func lockTaxonomyShared(ctx context.Context, tx bun.Tx) error {
	_, err := tx.NewRaw(`SELECT pg_advisory_xact_lock_shared(?)`, taxonomyLockKey).Exec(ctx)
	return err
}

// requireCategory returns errCategoryGone when a chosen category no longer exists. nil means no category. The caller holds
// the shared taxonomy lock, so a concurrent delete cannot remove the category before the caller's write commits.
func requireCategory(ctx context.Context, tx bun.Tx, id *int64) error {
	if id == nil {
		return nil
	}
	var ok bool
	if err := tx.NewRaw(`SELECT EXISTS (SELECT 1 FROM categories WHERE id = ?)`, *id).Scan(ctx, &ok); err != nil {
		return err
	}
	if !ok {
		return errCategoryGone
	}
	return nil
}

// checkLegacyLinks confirms, inside the legacy write transaction and under the shared taxonomy lock, that the chosen
// category and tags still exist.
func checkLegacyLinks(ctx context.Context, tx bun.Tx, v legacyValues) error {
	if err := requireCategory(ctx, tx, v.categoryID); err != nil {
		return err
	}
	if len(v.tags) > 0 {
		var found int64
		if err := tx.NewRaw(`SELECT count(*) FROM tags WHERE id IN (?)`, bun.List(v.tags)).Scan(ctx, &found); err != nil {
			return err
		}
		if found != int64(len(v.tags)) {
			return errTagGone
		}
	}
	return nil
}

// taxTitleTaken reports whether another row of the kind has the title, ignoring case and surrounding spaces.
func taxTitleTaken(ctx context.Context, db rawer, k taxonomyKind, name string, exceptID int64) (bool, error) {
	var taken bool
	err := db.NewRaw(`SELECT EXISTS (SELECT 1 FROM `+k.table+` WHERE lower(title) = lower(?) AND id <> ?)`,
		name, exceptID).Scan(ctx, &taken)
	return taken, err
}

// uniqueSlugIn transliterates the title and appends -2, -3, ... while a row of the table has the slug. The table name is
// a constant from the caller. The caller holds the lock that serializes writes to the table.
func uniqueSlugIn(ctx context.Context, tx bun.Tx, table, title string) (string, error) {
	base := article.SlugFromTitle(title)
	if !article.ValidSlug(base) {
		return "", errTaxSlug
	}
	for n := 1; n <= maxTaxSlugTries; n++ {
		candidate := base
		if n > 1 {
			candidate = base + "-" + strconv.Itoa(n)
		}
		if len(candidate) > 255 {
			break
		}
		var taken bool
		if err := tx.NewRaw(`SELECT EXISTS (SELECT 1 FROM `+table+` WHERE slug = ?)`, candidate).Scan(ctx, &taken); err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return "", errTaxSlug
}

func (s *Server) taxLoad(ctx context.Context, db rawer, k taxonomyKind, id int64) (taxRow, error) {
	var row taxRow
	err := db.NewRaw(k.oneSQL(), id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return row, article.ErrNotFound
	}
	return row, err
}

func (s *Server) taxFail(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) {
		http.Error(w, msgTaxNotFound, http.StatusNotFound)
		return
	}
	s.log.Error("taxonomy request failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

func (s *Server) taxList(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var rows []taxRow
		if err := s.db.NewRaw(k.listSQL()).Scan(ctx, &rows); err != nil {
			s.taxFail(w, err)
			return
		}
		page := taxListPage{Title: k.heading, CSRF: s.csrfToken(ctx), Heading: k.heading, Path: k.path, Text: k.text, Rows: rows}
		if r.URL.Query().Get("deleted") == "1" {
			page.Message = "Entry deleted."
		}
		s.renderPage(w, http.StatusOK, "taxonomy_list.html", page)
	}
}

func (s *Server) taxNew(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.renderPage(w, http.StatusOK, "taxonomy_form.html", taxFormPage{Title: k.newTitle, CSRF: s.csrfToken(r.Context()),
			Heading: k.heading, Path: k.path, Text: k.text})
	}
}

// taxFormRefused shows the form again with the typed values and the reasons.
func (s *Server) taxFormRefused(ctx context.Context, w http.ResponseWriter, status int, draft taxFormPage, issues []article.Issue) {
	draft.CSRF = s.csrfToken(ctx)
	draft.Issues = issues
	s.renderPage(w, status, "taxonomy_form.html", draft)
}

func (s *Server) taxCreate(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if !readForm(w, r) {
			return
		}
		in := taxInputFrom(r)
		draft := taxFormPage{Title: k.newTitle, Heading: k.heading, Path: k.path, Text: k.text,
			Name: in.title, Detail: in.detail, Preview: in.preview}
		if !s.csrfOK(r) {
			s.taxFormRefused(ctx, w, http.StatusForbidden, draft, []article.Issue{{Message: msgCSRF}})
			return
		}
		name, issues := checkTaxTitle(in.title)
		if len(issues) > 0 {
			s.taxFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
			return
		}

		var id int64
		err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if err := lockTaxonomy(ctx, tx); err != nil {
				return err
			}
			taken, err := taxTitleTaken(ctx, tx, k, name, 0)
			if err != nil {
				return err
			}
			if taken {
				issues = append(issues, article.Issue{Path: "/title", Message: msgTaxTitleTaken})
				return errTaxRefused
			}
			slug, err := uniqueSlugIn(ctx, tx, k.table, name)
			if errors.Is(err, errTaxSlug) {
				issues = append(issues, article.Issue{Path: "/title", Message: msgTaxSlug})
				return errTaxRefused
			}
			if err != nil {
				return err
			}
			return insertTax(ctx, tx, k, &id, name, slug, in)
		})
		if errors.Is(err, errTaxRefused) {
			s.taxFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
			return
		}
		if err != nil {
			s.log.Error("taxonomy row not created")
			http.Error(w, msgInternal, http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, k.path+"/"+strconv.FormatInt(id, 10)+"?saved=1", http.StatusSeeOther)
	}
}

// insertTax writes a new row. Text fields are stored as NULL when empty, as the nullable PHP columns were.
func insertTax(ctx context.Context, tx bun.Tx, k taxonomyKind, id *int64, name, slug string, in taxInput) error {
	if !k.text {
		return tx.NewRaw(`INSERT INTO tags (title, slug, created_at, updated_at) VALUES (?, ?, now(), now()) RETURNING id`,
			name, slug).Scan(ctx, id)
	}
	return tx.NewRaw(`INSERT INTO categories (title, slug, detail_text, preview_text, created_at, updated_at)
		VALUES (?, ?, ?, ?, now(), now()) RETURNING id`,
		name, slug, nullableText(in.detail), nullableText(in.preview)).Scan(ctx, id)
}

// nullableText returns nil for an empty or blank text, so the column stays NULL.
func nullableText(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func (s *Server) taxCard(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id, ok := legacyID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		row, err := s.taxLoad(ctx, s.db, k, id)
		if err != nil {
			s.taxFail(w, err)
			return
		}
		page := taxFormPage{Title: row.Title, CSRF: s.csrfToken(ctx), Heading: k.heading, Path: k.path, Text: k.text,
			ID: id, Name: row.Title, Detail: row.DetailText, Preview: row.PreviewText, Slug: row.Slug, Posts: row.Posts}
		if r.URL.Query().Get("saved") == "1" {
			page.Message = "Saved."
		}
		s.renderPage(w, http.StatusOK, "taxonomy_form.html", page)
	}
}

// taxUpdate saves a row. The slug is kept, and generated only when the row has none (as the PHP manager did).
func (s *Server) taxUpdate(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id, ok := legacyID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !readForm(w, r) {
			return
		}
		in := taxInputFrom(r)
		draft := taxFormPage{Title: k.heading, Heading: k.heading, Path: k.path, Text: k.text, ID: id,
			Name: in.title, Detail: in.detail, Preview: in.preview}
		if !s.csrfOK(r) {
			s.taxFormRefused(ctx, w, http.StatusForbidden, draft, []article.Issue{{Message: msgCSRF}})
			return
		}
		name, issues := checkTaxTitle(in.title)
		if len(issues) > 0 {
			s.taxFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
			return
		}

		err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if err := lockTaxonomy(ctx, tx); err != nil {
				return err
			}
			cur, err := s.taxLoad(ctx, tx, k, id)
			if err != nil {
				return err
			}
			taken, err := taxTitleTaken(ctx, tx, k, name, id)
			if err != nil {
				return err
			}
			if taken {
				issues = append(issues, article.Issue{Path: "/title", Message: msgTaxTitleTaken})
				return errTaxRefused
			}
			slug := cur.Slug
			if slug == "" {
				generated, err := uniqueSlugIn(ctx, tx, k.table, name)
				if errors.Is(err, errTaxSlug) {
					issues = append(issues, article.Issue{Path: "/title", Message: msgTaxSlug})
					return errTaxRefused
				}
				if err != nil {
					return err
				}
				slug = generated
			}
			return updateTax(ctx, tx, k, id, name, slug, in)
		})
		if errors.Is(err, errTaxRefused) {
			// Show the stored title, slug and count, and keep what was typed in the fields.
			if row, lerr := s.taxLoad(ctx, s.db, k, id); lerr == nil {
				draft.Title, draft.Slug, draft.Posts = row.Title, row.Slug, row.Posts
			}
			s.taxFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
			return
		}
		if errors.Is(err, article.ErrNotFound) {
			s.taxFail(w, err)
			return
		}
		if err != nil {
			s.log.Error("taxonomy row not saved")
			http.Error(w, msgInternal, http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, k.path+"/"+strconv.FormatInt(id, 10)+"?saved=1", http.StatusSeeOther)
	}
}

func updateTax(ctx context.Context, tx bun.Tx, k taxonomyKind, id int64, name, slug string, in taxInput) error {
	if !k.text {
		_, err := tx.NewRaw(`UPDATE tags SET title = ?, slug = ?, updated_at = now() WHERE id = ?`, name, slug, id).Exec(ctx)
		return err
	}
	_, err := tx.NewRaw(`UPDATE categories SET title = ?, slug = ?, detail_text = ?, preview_text = ?, updated_at = now()
		WHERE id = ?`, name, slug, nullableText(in.detail), nullableText(in.preview), id).Exec(ctx)
	return err
}

// taxDeletePage builds the confirmation page: the row, its links and the blocking counts.
func (s *Server) taxDeletePage(ctx context.Context, k taxonomyKind, id int64) (taxDeletePage, error) {
	row, err := s.taxLoad(ctx, s.db, k, id)
	if err != nil {
		return taxDeletePage{}, err
	}
	page := taxDeletePage{Title: "Delete: " + row.Title, Heading: k.heading, Path: k.path, ID: id, Name: row.Title,
		HasExtra: k.extraSQL != ""}
	if err := s.db.NewRaw(k.countSQL, id).Scan(ctx, &page.Posts); err != nil {
		return taxDeletePage{}, err
	}
	if page.HasExtra {
		if err := s.db.NewRaw(k.extraSQL, id).Scan(ctx, &page.Extra); err != nil {
			return taxDeletePage{}, err
		}
	}
	if err := s.db.NewRaw(k.postsSQL, id).Scan(ctx, &page.Links); err != nil {
		return taxDeletePage{}, err
	}
	return page, nil
}

func (s *Server) taxDeleteConfirm(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id, ok := legacyID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		page, err := s.taxDeletePage(ctx, k, id)
		if err != nil {
			s.taxFail(w, err)
			return
		}
		page.CSRF = s.csrfToken(ctx)
		s.renderPage(w, http.StatusOK, "taxonomy_delete.html", page)
	}
}

// taxDelete removes a row only when no post and no portfolio uses it. The check and the delete share one transaction
// under the exclusive lock, so a concurrent legacy write cannot link the row in between.
func (s *Server) taxDelete(k taxonomyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
			s.taxDeleteRefused(ctx, w, http.StatusForbidden, k, id, []article.Issue{{Message: msgCSRF}})
			return
		}

		var issues []article.Issue
		err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if err := lockTaxonomy(ctx, tx); err != nil {
				return err
			}
			if _, err := s.taxLoad(ctx, tx, k, id); err != nil {
				return err
			}
			var posts, extra int64
			if err := tx.NewRaw(k.countSQL, id).Scan(ctx, &posts); err != nil {
				return err
			}
			if k.extraSQL != "" {
				if err := tx.NewRaw(k.extraSQL, id).Scan(ctx, &extra); err != nil {
					return err
				}
			}
			if posts+extra > 0 {
				issues = append(issues, article.Issue{Path: "/id", Message: msgTaxInUse})
				return errTaxRefused
			}
			_, err := tx.NewRaw(`DELETE FROM `+k.table+` WHERE id = ?`, id).Exec(ctx)
			return err
		})
		switch {
		case err == nil:
			http.Redirect(w, r, k.path+"?deleted=1", http.StatusSeeOther)
		case errors.Is(err, errTaxRefused):
			s.taxDeleteRefused(ctx, w, http.StatusUnprocessableEntity, k, id, issues)
		case errors.Is(err, article.ErrNotFound):
			s.taxFail(w, err)
		default:
			s.log.Error("taxonomy row not deleted")
			http.Error(w, msgInternal, http.StatusInternalServerError)
		}
	}
}

func (s *Server) taxDeleteRefused(ctx context.Context, w http.ResponseWriter, status int, k taxonomyKind, id int64,
	issues []article.Issue) {
	page, err := s.taxDeletePage(ctx, k, id)
	if err != nil {
		s.taxFail(w, err)
		return
	}
	page.CSRF = s.csrfToken(ctx)
	page.Issues = issues
	s.renderPage(w, status, "taxonomy_delete.html", page)
}

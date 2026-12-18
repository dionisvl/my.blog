package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/model"
)

// Legal documents: one text per slug and locale, served publicly at /api/legal/{slug}. The key (slug, locale) is fixed
// once created. Version and updated_at change only when the saved title or text differs from the stored one. The
// Markdown is stored with LF line breaks, as the PHP admin stored it. The privacy text in both locales is required and
// cannot be deleted; other documents can be deleted after confirmation.

// maxLegalBodyBytes allows for a Cyrillic character, which takes up to six bytes in a URL-encoded form.
const (
	maxLegalTitleChars = 300
	maxLegalBodyChars  = 200000
	maxLegalSlugChars  = 64
	maxLegalBodyBytes  = 6*maxLegalBodyChars + 16<<10
)

const (
	msgLegalSlug      = "Document slug: lowercase Latin letters, digits and hyphens, up to 64 characters."
	msgLegalLocale    = "Language must be ru or en."
	msgLegalTitle     = "Title must be between 1 and 300 characters."
	msgLegalBody      = "Text is required and must not exceed 200000 characters."
	msgLegalDuplicate = "A document with this slug and language already exists."
	msgLegalRequired  = "Required documents can be edited but not deleted."
	msgLegalNotFound  = "Document not found."
	msgLegalSaved     = "Document saved."
	msgLegalNoChange  = "No changes. The version is unchanged."
)

var legalSlugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// legalKey identifies one document.
type legalKey struct {
	slug   string
	locale string
}

// legalRequired lists the documents that cannot be deleted: the privacy text in each locale.
var legalRequired = map[legalKey]bool{
	{"privacy", model.LocaleRU}: true,
	{"privacy", model.LocaleEN}: true,
}

// legalRow is one stored document.
type legalRow struct {
	Slug      string    `bun:"slug"`
	Locale    string    `bun:"locale"`
	Title     string    `bun:"title"`
	Body      string    `bun:"body_md"`
	Version   int64     `bun:"version"`
	UpdatedAt time.Time `bun:"updated_at"`
}

// legalListRow is one row of the list. HasOther says whether the other locale exists.
type legalListRow struct {
	Slug      string    `bun:"slug"`
	Locale    string    `bun:"locale"`
	Title     string    `bun:"title"`
	Version   int64     `bun:"version"`
	UpdatedAt time.Time `bun:"updated_at"`
	HasOther  bool      `bun:"has_other"`
	Required  bool      `bun:"-"`
}

type legalListPage struct {
	Title   string
	CSRF    string
	Message string
	Rows    []legalListRow
}

type legalFormPage struct {
	Title     string
	CSRF      string
	Message   string
	Slug      string
	Locale    string
	New       bool
	Name      string
	Body      string
	Version   int64
	UpdatedAt time.Time
	Required  bool
	Issues    []article.Issue
}

type legalDeletePage struct {
	Title    string
	CSRF     string
	Slug     string
	Locale   string
	Name     string
	Required bool
	Issues   []article.Issue
}

// legalInput is the posted form. The key is taken from the URL on an edit, so a posted slug or locale is ignored there.
type legalInput struct {
	slug   string
	locale string
	title  string
	body   string
}

func legalInputFrom(r *http.Request) legalInput {
	return legalInput{
		slug:   r.PostForm.Get("slug"),
		locale: r.PostForm.Get("locale"),
		title:  r.PostForm.Get("title"),
		body:   r.PostForm.Get("body_md"),
	}
}

// legalKeyFrom reads the key from the URL. A key that breaks the format is not a document, so the caller answers 404.
func legalKeyFrom(r *http.Request) (string, string, bool) {
	slug, locale := chi.URLParam(r, "slug"), chi.URLParam(r, "locale")
	return slug, locale, len(slug) <= maxLegalSlugChars && legalSlugRe.MatchString(slug) && model.IsSupportedLocale(locale)
}

// checkLegalKey checks a new key. Only creation takes a key from the form.
func checkLegalKey(slug, locale string) []article.Issue {
	var issues []article.Issue
	if len(slug) == 0 || len(slug) > maxLegalSlugChars || !legalSlugRe.MatchString(slug) {
		issues = append(issues, article.Issue{Path: "/slug", Message: msgLegalSlug})
	}
	if !model.IsSupportedLocale(locale) {
		issues = append(issues, article.Issue{Path: "/locale", Message: msgLegalLocale})
	}
	return issues
}

// checkLegalFields returns the title trimmed and the text with CRLF line breaks changed to LF. Only CRLF is changed, as
// the PHP admin did, so a lone CR in the text stays as it was.
func checkLegalFields(title, body string) (string, string, []article.Issue) {
	name := strings.TrimSpace(title)
	var issues []article.Issue
	if n := utf8.RuneCountInString(name); n == 0 || n > maxLegalTitleChars {
		issues = append(issues, article.Issue{Path: "/title", Message: msgLegalTitle})
	}
	text := strings.ReplaceAll(body, "\r\n", "\n")
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > maxLegalBodyChars {
		issues = append(issues, article.Issue{Path: "/body", Message: msgLegalBody})
	}
	return name, text, issues
}

// legalLoad reads one document. With lock, the row is locked until the transaction ends.
func legalLoad(ctx context.Context, db rawer, slug, locale string, lock bool) (legalRow, error) {
	query := `SELECT slug, locale, title, body_md, version, updated_at FROM legal_documents WHERE slug = ? AND locale = ?`
	if lock {
		query += ` FOR UPDATE`
	}
	var row legalRow
	err := db.NewRaw(query, slug, locale).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return row, article.ErrNotFound
	}
	return row, err
}

func (s *Server) legalFail(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) {
		http.Error(w, msgLegalNotFound, http.StatusNotFound)
		return
	}
	s.log.Error("legal document request failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

func legalPath(slug, locale string) string {
	return "/admin/documents/" + slug + "/" + locale
}

func (s *Server) legalList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var rows []legalListRow
	if err := s.db.NewRaw(`SELECT d.slug, d.locale, d.title, d.version, d.updated_at,
			EXISTS (SELECT 1 FROM legal_documents o WHERE o.slug = d.slug AND o.locale <> d.locale) AS has_other
		FROM legal_documents d ORDER BY d.slug, d.locale`).Scan(ctx, &rows); err != nil {
		s.legalFail(w, err)
		return
	}
	for i := range rows {
		rows[i].Required = legalRequired[legalKey{rows[i].Slug, rows[i].Locale}]
	}
	page := legalListPage{Title: "Documents", CSRF: s.csrfToken(ctx), Rows: rows}
	if r.URL.Query().Get("deleted") == "1" {
		page.Message = "Document deleted."
	}
	s.renderPage(w, http.StatusOK, "legal_list.html", page)
}

func (s *Server) legalNew(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, http.StatusOK, "legal_form.html", legalFormPage{Title: "New document",
		CSRF: s.csrfToken(r.Context()), New: true, Locale: model.LocaleRU})
}

// legalFormRefused shows the form again with the typed values and the reasons.
func (s *Server) legalFormRefused(ctx context.Context, w http.ResponseWriter, status int, draft legalFormPage,
	issues []article.Issue) {
	draft.CSRF = s.csrfToken(ctx)
	draft.Issues = issues
	s.renderPage(w, status, "legal_form.html", draft)
}

// legalCreate adds a document. The insert does nothing when the key exists, so two requests for one key cannot both
// add it, and an existing document is never overwritten.
func (s *Server) legalCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !readForm(w, r) {
		return
	}
	in := legalInputFrom(r)
	draft := legalFormPage{Title: "New document", New: true, Slug: in.slug, Locale: in.locale, Name: in.title, Body: in.body}
	if !s.csrfOK(r) {
		s.legalFormRefused(ctx, w, http.StatusForbidden, draft, []article.Issue{{Message: msgCSRF}})
		return
	}
	issues := checkLegalKey(in.slug, in.locale)
	title, text, fieldIssues := checkLegalFields(in.title, in.body)
	issues = append(issues, fieldIssues...)
	if len(issues) > 0 {
		s.legalFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
		return
	}

	var slug string
	err := s.db.NewRaw(`INSERT INTO legal_documents (slug, locale, title, body_md, version, updated_at)
		VALUES (?, ?, ?, ?, 1, now()) ON CONFLICT (slug, locale) DO NOTHING RETURNING slug`,
		in.slug, in.locale, title, text).Scan(ctx, &slug)
	if errors.Is(err, sql.ErrNoRows) {
		s.legalFormRefused(ctx, w, http.StatusUnprocessableEntity, draft,
			[]article.Issue{{Path: "/slug", Message: msgLegalDuplicate}})
		return
	}
	if err != nil {
		s.log.Error("legal document not created")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, legalPath(in.slug, in.locale)+"?saved=1", http.StatusSeeOther)
}

// legalCard shows one document for editing.
func (s *Server) legalCard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug, locale, ok := legalKeyFrom(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := legalLoad(ctx, s.db, slug, locale, false)
	if err != nil {
		s.legalFail(w, err)
		return
	}
	page := legalFormPage{Title: row.Title, CSRF: s.csrfToken(ctx), Slug: slug, Locale: locale, Name: row.Title,
		Body: row.Body, Version: row.Version, UpdatedAt: row.UpdatedAt, Required: legalRequired[legalKey{slug, locale}]}
	switch {
	case r.URL.Query().Get("saved") == "1":
		page.Message = msgLegalSaved
	case r.URL.Query().Get("unchanged") == "1":
		page.Message = msgLegalNoChange
	}
	s.renderPage(w, http.StatusOK, "legal_form.html", page)
}

// legalUpdate saves an edit. The row is locked. Unchanged text is not written, so the version and the time stay.
func (s *Server) legalUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug, locale, ok := legalKeyFrom(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	in := legalInputFrom(r)
	draft := legalFormPage{Title: in.title, Slug: slug, Locale: locale, Name: in.title, Body: in.body,
		Required: legalRequired[legalKey{slug, locale}]}
	if !s.csrfOK(r) {
		s.legalFormRefused(ctx, w, http.StatusForbidden, draft, []article.Issue{{Message: msgCSRF}})
		return
	}
	title, text, issues := checkLegalFields(in.title, in.body)
	if len(issues) > 0 {
		s.legalFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
		return
	}

	changed := false
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		cur, err := legalLoad(ctx, tx, slug, locale, true)
		if err != nil {
			return err
		}
		if cur.Title == title && cur.Body == text {
			return nil
		}
		changed = true
		_, err = tx.NewRaw(`UPDATE legal_documents SET title = ?, body_md = ?, version = version + 1, updated_at = now()
			WHERE slug = ? AND locale = ?`, title, text, slug, locale).Exec(ctx)
		return err
	})
	if err != nil {
		s.legalFail(w, err)
		return
	}
	if changed {
		http.Redirect(w, r, legalPath(slug, locale)+"?saved=1", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, legalPath(slug, locale)+"?unchanged=1", http.StatusSeeOther)
}

// legalDeletePageFor loads the confirmation page of a document.
func (s *Server) legalDeletePageFor(ctx context.Context, slug, locale string) (legalDeletePage, error) {
	row, err := legalLoad(ctx, s.db, slug, locale, false)
	if err != nil {
		return legalDeletePage{}, err
	}
	return legalDeletePage{Title: "Delete: " + row.Title, Slug: slug, Locale: locale, Name: row.Title,
		Required: legalRequired[legalKey{slug, locale}]}, nil
}

func (s *Server) legalDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug, locale, ok := legalKeyFrom(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	page, err := s.legalDeletePageFor(ctx, slug, locale)
	if err != nil {
		s.legalFail(w, err)
		return
	}
	page.CSRF = s.csrfToken(ctx)
	s.renderPage(w, http.StatusOK, "legal_delete.html", page)
}

// legalDelete removes an optional document. A required document is refused here, whatever the form shows.
func (s *Server) legalDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug, locale, ok := legalKeyFrom(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	refused := func(status int, issue article.Issue) {
		page, err := s.legalDeletePageFor(ctx, slug, locale)
		if err != nil {
			s.legalFail(w, err)
			return
		}
		page.CSRF = s.csrfToken(ctx)
		page.Issues = []article.Issue{issue}
		s.renderPage(w, status, "legal_delete.html", page)
	}
	if !s.csrfOK(r) {
		refused(http.StatusForbidden, article.Issue{Message: msgCSRF})
		return
	}
	if legalRequired[legalKey{slug, locale}] {
		refused(http.StatusUnprocessableEntity, article.Issue{Message: msgLegalRequired})
		return
	}

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := legalLoad(ctx, tx, slug, locale, true); err != nil {
			return err
		}
		_, err := tx.NewRaw(`DELETE FROM legal_documents WHERE slug = ? AND locale = ?`, slug, locale).Exec(ctx)
		return err
	})
	if err != nil {
		s.legalFail(w, err)
		return
	}
	http.Redirect(w, r, "/admin/documents?deleted=1", http.StatusSeeOther)
}

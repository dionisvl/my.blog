package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/media"
)

// Portfolio entries. The PHP form stored status and is_featured as 0 or 1, and the same integers are kept. A new entry
// gets its slug from the title and its author from the session. An edit keeps the slug, the author, the views, the
// creation time, and a category the form did not send. Covers follow the article covers: the WebP is public under
// uploads/portfolio and the original is private. A replaced or removed WebP is deleted only when nothing names it.

const (
	portfolioSlugLockKey  = 726349205
	maxPortfolioTextBytes = 1 << 20
	maxPortfolioDescBytes = 16 << 10
	portfolioBodyBytes    = maxPortfolioTextBytes + maxCoverBodyBytes + 64<<10

	msgPortfolioRefused  = "Portfolio entry was not saved."
	msgPortfolioNotFound = "Portfolio entry not found."
	msgPortfolioCategory = "Category not found."
)

// portfolioLimits are the byte caps of the form fields. A field that is not listed makes the request malformed.
var portfolioLimits = map[string]int64{
	"csrf_token": 256, "title": 1024, "content": maxPortfolioTextBytes, "description": maxPortfolioDescBytes,
	"category_id": 32, "status": 8, "is_featured": 8,
}

// errCommitUnknown wraps an error from COMMIT. The row may already name the new file, so the file is kept.
var errCommitUnknown = errors.New("admin: commit outcome unknown")

// portfolioRefusal carries the reasons a save is refused. Nothing was written.
type portfolioRefusal struct {
	issues []article.Issue
}

func (e *portfolioRefusal) Error() string { return "admin: portfolio refused" }

// portfolioCols reads a stored entry. COALESCE keeps the nullable text columns out of the scan.
const portfolioCols = `p.id, p.title, p.slug, COALESCE(p.content, '') AS content, COALESCE(p.description, '') AS description,
	COALESCE(p.image, '') AS image, p.category_id, p.status, p.is_featured, p.views`

// portfolioRow is one stored entry, read for the card and for a save.
type portfolioRow struct {
	ID          int64  `bun:"id"`
	Title       string `bun:"title"`
	Slug        string `bun:"slug"`
	Content     string `bun:"content"`
	Description string `bun:"description"`
	Image       string `bun:"image"`
	CategoryID  *int64 `bun:"category_id"`
	Status      int    `bun:"status"`
	IsFeatured  int    `bun:"is_featured"`
	Views       int64  `bun:"views"`
}

// portfolioListRow is one entry of the list. The text columns are not read.
type portfolioListRow struct {
	ID         int64     `bun:"id"`
	Title      string    `bun:"title"`
	Slug       string    `bun:"slug"`
	Status     int       `bun:"status"`
	IsFeatured int       `bun:"is_featured"`
	Views      int64     `bun:"views"`
	CreatedAt  time.Time `bun:"created_at"`
}

type portfolioListPage struct {
	Title   string
	CSRF    string
	Message string
	Rows    []portfolioListRow
}

type portfolioFormPage struct {
	Title       string
	CSRF        string
	Message     string
	ID          int64
	Name        string
	Slug        string
	Content     string
	Description string
	Category    int64
	Categories  []option
	Status      bool
	Featured    bool
	ImageURL    string
	Issues      []article.Issue
}

type portfolioDeletePage struct {
	Title  string
	CSRF   string
	ID     int64
	Name   string
	Issues []article.Issue
}

// portfolioInput is the posted form. Values are kept as typed, so a refused save shows them again.
// A field that was not sent keeps its stored value on an edit. Status and featured are checkboxes, so absent means off.
type portfolioInput struct {
	title        string
	content      string
	contentSent  bool
	description  string
	descSent     bool
	category     string
	categorySent bool
	status       bool
	featured     bool
}

func portfolioInputFrom(vals map[string]string) portfolioInput {
	_, contentSent := vals["content"]
	_, descSent := vals["description"]
	_, categorySent := vals["category_id"]
	return portfolioInput{
		title:        vals["title"],
		content:      vals["content"],
		contentSent:  contentSent,
		description:  vals["description"],
		descSent:     descSent,
		category:     vals["category_id"],
		categorySent: categorySent,
		status:       vals["status"] == "1",
		featured:     vals["is_featured"] == "1",
	}
}

// portfolioForm is the multipart body: the text fields and the optional image.
type portfolioForm struct {
	vals      map[string]string
	image     []byte
	imageSeen bool
}

// readPortfolioForm reads the body through the route's cap. Each field is capped separately, and an unknown field makes
// the request malformed.
func readPortfolioForm(r *http.Request) (portfolioForm, error) {
	form := portfolioForm{vals: map[string]string{}}
	if r.ContentLength > portfolioBodyBytes {
		return form, errCoverBodyLarge
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return form, errCoverMalformed
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return form, nil
		}
		if err != nil {
			return form, bodyError(err)
		}
		err = form.add(part)
		_ = part.Close()
		if err != nil {
			return form, err
		}
	}
}

func (f *portfolioForm) add(part *multipart.Part) error {
	name := part.FormName()
	if name == "image" {
		if f.imageSeen {
			return errCoverMalformed
		}
		f.imageSeen = true
		b, err := io.ReadAll(io.LimitReader(part, media.MaxFileBytes+1))
		if err != nil {
			return bodyError(err)
		}
		if len(b) > media.MaxFileBytes {
			return errCoverFileLarge
		}
		if len(b) > 0 {
			f.image = b // an empty file part is a form with no image chosen
		}
		return nil
	}
	limit, ok := portfolioLimits[name]
	if !ok {
		return errCoverMalformed
	}
	if _, dup := f.vals[name]; dup {
		return errCoverMalformed
	}
	b, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return bodyError(err)
	}
	if int64(len(b)) > limit {
		return errFieldLarge
	}
	f.vals[name] = string(b)
	return nil
}

// portfolioCategory reads the posted category. An empty value clears it; a value that is not an id is refused.
func portfolioCategory(in portfolioInput) (*int64, []article.Issue) {
	if !in.categorySent || in.category == "" {
		return nil, nil
	}
	id, err := strconv.ParseInt(in.category, 10, 64)
	if err != nil || id <= 0 {
		return nil, []article.Issue{{Path: "/category_id", Code: "category_missing", Message: msgPortfolioCategory}}
	}
	return &id, nil
}

// portfolioWrite is one save, ready for the transaction. id is 0 for a new entry.
type portfolioWrite struct {
	id       int64
	in       portfolioInput
	category *int64
	newName  string
	actor    int64
}

func portfolioPath(id int64) string {
	return "/admin/portfolios/" + strconv.FormatInt(id, 10)
}

func (s *Server) portfolioImageURL(name string) string {
	if name == "" {
		return ""
	}
	return s.media.URL(media.TargetPortfolio.Key(name))
}

func portfolioLoad(ctx context.Context, db rawer, id int64) (portfolioRow, error) {
	var row portfolioRow
	err := db.NewRaw(`SELECT `+portfolioCols+` FROM portfolios p WHERE p.id = ?`, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return row, article.ErrNotFound
	}
	return row, err
}

// loadPortfolioOptions returns the categories for the select, with the chosen one marked.
func loadPortfolioOptions(ctx context.Context, db rawer, selected int64) ([]option, error) {
	var rows []optionRow
	if err := db.NewRaw(`SELECT id, title AS label FROM categories ORDER BY title, id`).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	return pick(rows, func(id int64) bool { return id == selected }), nil
}

// portfolioFormRefused shows the form again with the typed values and the reasons. The stored image and slug stay as
// they are in the database.
func (s *Server) portfolioFormRefused(ctx context.Context, w http.ResponseWriter, status int, draft portfolioFormPage,
	issues []article.Issue, msg string) {
	draft.CSRF = s.csrfToken(ctx)
	if msg != "" {
		issues = append([]article.Issue{{Message: msg}}, issues...)
	}
	draft.Issues = issues
	cats, err := loadPortfolioOptions(ctx, s.db, draft.Category)
	if err != nil {
		s.log.Error("portfolio categories not loaded")
	}
	draft.Categories = cats
	if draft.ID != 0 {
		if row, err := portfolioLoad(ctx, s.db, draft.ID); err == nil {
			draft.Slug = row.Slug
			draft.ImageURL = s.portfolioImageURL(row.Image)
		}
	}
	s.renderPage(w, status, "portfolio_form.html", draft)
}

// portfolioDraft builds the page model from the typed values, before the save is checked.
func portfolioDraft(id int64, title string, in portfolioInput) portfolioFormPage {
	return portfolioFormPage{ID: id, Title: title, Name: in.title, Content: in.content, Description: in.description,
		Status: in.status, Featured: in.featured}
}

func (s *Server) portfoliosList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var rows []portfolioListRow
	if err := s.db.NewRaw(`SELECT p.id, p.title, p.slug, p.status, p.is_featured, p.views,
		COALESCE(p.created_at, to_timestamp(0)) AS created_at FROM portfolios p ORDER BY p.created_at DESC, p.id DESC`).
		Scan(ctx, &rows); err != nil {
		s.log.Error("portfolio list not loaded")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	page := portfolioListPage{Title: "Portfolio", CSRF: s.csrfToken(ctx), Rows: rows}
	if r.URL.Query().Get("deleted") == "1" {
		page.Message = "Entry deleted."
	}
	s.renderPage(w, http.StatusOK, "portfolio_list.html", page)
}

func (s *Server) portfolioNew(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cats, err := loadPortfolioOptions(ctx, s.db, 0)
	if err != nil {
		s.portfolioFail(w, err)
		return
	}
	s.renderPage(w, http.StatusOK, "portfolio_form.html", portfolioFormPage{Title: "New portfolio entry",
		CSRF: s.csrfToken(ctx), Categories: cats})
}

func (s *Server) portfolioCard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := portfolioLoad(ctx, s.db, id)
	if err != nil {
		s.portfolioFail(w, err)
		return
	}
	page := portfolioFormPage{Title: row.Title, ID: id, Name: row.Title, Slug: row.Slug, Content: row.Content,
		Description: row.Description, Status: row.Status == 1, Featured: row.IsFeatured == 1,
		ImageURL: s.portfolioImageURL(row.Image)}
	if row.CategoryID != nil {
		page.Category = *row.CategoryID
	}
	cats, err := loadPortfolioOptions(ctx, s.db, page.Category)
	if err != nil {
		s.portfolioFail(w, err)
		return
	}
	page.Categories = cats
	page.CSRF = s.csrfToken(ctx)
	if r.URL.Query().Get("saved") == "1" {
		page.Message = "Saved."
	}
	s.renderPage(w, http.StatusOK, "portfolio_form.html", page)
}

func (s *Server) portfolioFail(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) {
		http.Error(w, msgPortfolioNotFound, http.StatusNotFound)
		return
	}
	s.log.Error("portfolio request failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

func (s *Server) portfolioCreate(w http.ResponseWriter, r *http.Request) {
	s.portfolioSave(w, r, 0)
}

func (s *Server) portfolioUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.portfolioSave(w, r, id)
}

// portfolioSave checks the form and writes it. The image is stored before the transaction; any failure before COMMIT
// removes only that new WebP, and the stored image stays. A replaced image is released after COMMIT.
func (s *Server) portfolioSave(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := r.Context()
	form, err := readPortfolioForm(r)
	switch {
	case err == nil:
	case errors.Is(err, errCoverBodyLarge), errors.Is(err, errCoverFileLarge), errors.Is(err, errFieldLarge):
		http.Error(w, msgTooLarge, http.StatusRequestEntityTooLarge)
		return
	default:
		http.Error(w, msgMalformed, http.StatusBadRequest)
		return
	}

	in := portfolioInputFrom(form.vals)
	title := "New portfolio entry"
	if id != 0 {
		title = in.title
	}
	draft := portfolioDraft(id, title, in)
	if !s.csrfValid(ctx, form.vals["csrf_token"]) {
		s.portfolioFormRefused(ctx, w, http.StatusForbidden, draft, nil, msgCSRF)
		return
	}

	name, issues := checkTaxTitle(in.title)
	in.title = name
	category, catIssues := portfolioCategory(in)
	issues = append(issues, catIssues...)
	if len(issues) > 0 {
		s.portfolioFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues, msgPortfolioRefused)
		return
	}

	var prepared *media.Prepared
	if form.image != nil {
		p, reason, err := s.storeImage(ctx, media.TargetPortfolio, form.image)
		switch {
		case errors.Is(err, media.ErrBusy):
			s.portfolioFormRefused(ctx, w, http.StatusServiceUnavailable, draft, nil, msgCoverBusy)
			return
		case err != nil:
			s.log.Error("portfolio image not stored")
			http.Error(w, msgInternal, http.StatusInternalServerError)
			return
		case reason != "":
			issue := article.Issue{Path: "/image", Code: string(reason), Message: coverReasonText[reason]}
			s.portfolioFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, []article.Issue{issue}, msgPortfolioRefused)
			return
		}
		prepared = p
	}

	write := portfolioWrite{id: id, in: in, category: category, actor: s.actorID(ctx)}
	if prepared != nil {
		write.newName = prepared.Name
	}
	savedID, oldImage, err := s.writePortfolio(ctx, write)
	if err != nil && prepared != nil && !errors.Is(err, errCommitUnknown) {
		s.discardNew(ctx, prepared.Key)
	}
	var refusal *portfolioRefusal
	switch {
	case err == nil:
		if oldImage != "" {
			s.releaseImage(ctx, media.TargetPortfolio, oldImage)
		}
		http.Redirect(w, r, portfolioPath(savedID)+"?saved=1", http.StatusSeeOther)
	case errors.As(err, &refusal):
		s.portfolioFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, refusal.issues, msgPortfolioRefused)
	case errors.Is(err, article.ErrNotFound):
		s.portfolioFail(w, err)
	default:
		s.log.Error("portfolio not saved")
		http.Error(w, msgInternal, http.StatusInternalServerError)
	}
}

// writePortfolio runs the save in one transaction. It returns the entry's id and the image it replaced, if any.
func (s *Server) writePortfolio(ctx context.Context, w portfolioWrite) (int64, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	id, oldImage, err := writePortfolioTx(ctx, tx, w)
	if err != nil {
		_ = tx.Rollback()
		return 0, "", err
	}
	if err := tx.Commit(); err != nil {
		s.log.Error("portfolio commit outcome unknown; the new file is kept")
		return 0, "", fmt.Errorf("%w: %v", errCommitUnknown, err)
	}
	return id, oldImage, nil
}

// writePortfolioTx holds the shared taxonomy lock, so the category is checked against the state the write will commit
// into. An edit locks the row. A new entry takes the portfolio slug lock to generate its slug.
func writePortfolioTx(ctx context.Context, tx bun.Tx, w portfolioWrite) (int64, string, error) {
	if err := lockTaxonomyShared(ctx, tx); err != nil {
		return 0, "", err
	}
	var stored portfolioRow
	if w.id != 0 {
		err := tx.NewRaw(`SELECT `+portfolioCols+` FROM portfolios p WHERE p.id = ? FOR UPDATE`, w.id).Scan(ctx, &stored)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, "", article.ErrNotFound
		}
		if err != nil {
			return 0, "", err
		}
	}

	category := w.category
	if w.id != 0 && !w.in.categorySent {
		category = stored.CategoryID
	}
	err := requireCategory(ctx, tx, category)
	if errors.Is(err, errCategoryGone) {
		return 0, "", &portfolioRefusal{issues: []article.Issue{{Path: "/category_id", Code: "category_missing", Message: msgPortfolioCategory}}}
	}
	if err != nil {
		return 0, "", err
	}

	slug := stored.Slug
	if w.id == 0 {
		if _, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, portfolioSlugLockKey).Exec(ctx); err != nil {
			return 0, "", err
		}
		generated, err := uniqueSlugIn(ctx, tx, "portfolios", w.in.title)
		if errors.Is(err, errTaxSlug) {
			return 0, "", &portfolioRefusal{issues: []article.Issue{{Path: "/title", Message: msgTaxSlug}}}
		}
		if err != nil {
			return 0, "", err
		}
		slug = generated
	}

	image := stored.Image
	if w.newName != "" {
		image = w.newName
	}
	content := stored.Content
	if w.in.contentSent {
		content = keepText(stored.Content, w.in.content)
	}
	description := stored.Description
	if w.in.descSent {
		description = keepText(stored.Description, w.in.description)
	}

	if w.id == 0 {
		var id int64
		err := tx.NewRaw(`INSERT INTO portfolios (title, slug, content, description, image, category_id, user_id, status,
				views, is_featured, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, now(), now()) RETURNING id`,
			w.in.title, slug, nilIfEmpty(content), nilIfEmpty(description), nilIfEmpty(image), category, w.actor,
			statusValue(w.in.status), statusValue(w.in.featured)).Scan(ctx, &id)
		return id, "", err
	}

	_, err = tx.NewRaw(`UPDATE portfolios SET title = ?, content = ?, description = ?, image = ?, category_id = ?,
			status = ?, is_featured = ?, updated_at = now() WHERE id = ?`,
		w.in.title, nilIfEmpty(content), nilIfEmpty(description), nilIfEmpty(image), category,
		statusValue(w.in.status), statusValue(w.in.featured), w.id).Exec(ctx)
	if err != nil {
		return 0, "", err
	}
	oldImage := ""
	if stored.Image != "" && image != stored.Image {
		oldImage = stored.Image
	}
	return w.id, oldImage, nil
}

func (s *Server) portfolioDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := portfolioLoad(ctx, s.db, id)
	if err != nil {
		s.portfolioFail(w, err)
		return
	}
	s.renderPage(w, http.StatusOK, "portfolio_delete.html", portfolioDeletePage{Title: "Delete: " + row.Title,
		CSRF: s.csrfToken(ctx), ID: id, Name: row.Title})
}

// portfolioDelete removes the entry. Its WebP is removed after COMMIT, unless another entry still names the file.
func (s *Server) portfolioDelete(w http.ResponseWriter, r *http.Request) {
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
		row, err := portfolioLoad(ctx, s.db, id)
		if err != nil {
			s.portfolioFail(w, err)
			return
		}
		s.renderPage(w, http.StatusForbidden, "portfolio_delete.html", portfolioDeletePage{Title: "Delete: " + row.Title,
			CSRF: s.csrfToken(ctx), ID: id, Name: row.Title, Issues: []article.Issue{{Message: msgCSRF}}})
		return
	}

	var image string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var row portfolioRow
		err := tx.NewRaw(`SELECT `+portfolioCols+` FROM portfolios p WHERE p.id = ? FOR UPDATE`, id).Scan(ctx, &row)
		if errors.Is(err, sql.ErrNoRows) {
			return article.ErrNotFound
		}
		if err != nil {
			return err
		}
		image = row.Image
		_, err = tx.NewRaw(`DELETE FROM portfolios WHERE id = ?`, id).Exec(ctx)
		return err
	})
	if err != nil {
		s.portfolioFail(w, err)
		return
	}
	if image != "" {
		s.releaseImage(ctx, media.TargetPortfolio, image)
	}
	http.Redirect(w, r, "/admin/portfolios?deleted=1", http.StatusSeeOther)
}

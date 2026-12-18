package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/model"
)

// Front parts. Only an explicit enable shows a component. Legacy rows have no component key and never show, whatever
// their status or type. Edits never touch the legacy columns or an enabled row's component.

const frontPartLockKey = 726349206

// frontPartBodyBytes caps a form: the title and the text in UTF-8 URL encoding, plus the small fields.
const frontPartBodyBytes = 6*(model.FrontPartTitleMax+model.FrontPartTextMax) + 4<<10

const (
	msgFrontPartTitle     = "Name must be between 1 and 120 characters."
	msgFrontPartText      = "Text must be between 1 and 500 characters."
	msgFrontPartPosition  = "Position must be an integer between 0 and 999."
	msgFrontPartComponent = "Choose a component from the list."
	msgFrontPartInvalid   = "The component is not ready. Check its name and text."
	msgFrontPartTaken     = "This component is already enabled in another entry. Disable it first."
	msgFrontPartLockedKey = "Disable the entry before changing its component."
	msgFrontPartNotFound  = "Fragment not found."
	msgFrontPartSaved     = "Saved."
	msgFrontPartEnabled   = "Component enabled. It is visible on the site."
	msgFrontPartDisabled  = "Component disabled. It is not shown on the site."
)

// frontPartCols reads a row. Nullable text becomes empty text, so the scan needs no pointers.
const frontPartCols = `id, COALESCE(title, '') AS title, COALESCE(slug, '') AS slug, COALESCE(status, '') AS status,
	COALESCE(type, '') AS type, COALESCE(category_name, '') AS category_name, COALESCE(url, '') AS url,
	COALESCE(detail_text, '') AS detail_text, COALESCE(preview_text, '') AS preview_text,
	COALESCE(component_key, '') AS component_key, component_enabled AS enabled, component_position AS position,
	COALESCE(updated_at, to_timestamp(0)) AS updated_at`

type frontPartRow struct {
	ID           int64     `bun:"id"`
	Title        string    `bun:"title"`
	Slug         string    `bun:"slug"`
	Status       string    `bun:"status"`
	Type         string    `bun:"type"`
	CategoryName string    `bun:"category_name"`
	URL          string    `bun:"url"`
	DetailText   string    `bun:"detail_text"`
	PreviewText  string    `bun:"preview_text"`
	ComponentKey string    `bun:"component_key"`
	Enabled      bool      `bun:"enabled"`
	Position     int       `bun:"position"`
	UpdatedAt    time.Time `bun:"updated_at"`
}

// frontPartState names what the site does with a row, in words for the admin.
func (r frontPartRow) State() string {
	switch {
	case r.ComponentKey == "":
		return "unassigned"
	case r.Enabled:
		return "enabled"
	default:
		return "disabled"
	}
}

type frontPartOption struct {
	Key      string
	Label    string
	Selected bool
}

type frontPartListPage struct {
	Title   string
	CSRF    string
	Message string
	Rows    []frontPartRow
}

type frontPartFormPage struct {
	Title     string
	CSRF      string
	Message   string
	Scope     string
	ID        int64
	New       bool
	Name      string
	Component string
	Text      string
	Position  string
	Options   []frontPartOption
	Row       frontPartRow
	Issues    []article.Issue
}

type frontPartPreviewPage struct {
	Title      string
	CSRF       string
	Scope      string
	Row        frontPartRow
	WouldShow  bool
	Projection []model.FrontPartComponent
	Issues     []article.Issue
}

type frontPartDeletePage struct {
	Title  string
	CSRF   string
	ID     int64
	Name   string
	Issues []article.Issue
}

// frontPartInput is the posted form, kept as typed so a refused save shows it again.
type frontPartInput struct {
	title     string
	component string
	text      string
	position  string
}

func frontPartInputFrom(r *http.Request) frontPartInput {
	return frontPartInput{
		title:     r.PostForm.Get("title"),
		component: r.PostForm.Get("component"),
		text:      r.PostForm.Get("preview_text"),
		position:  r.PostForm.Get("position"),
	}
}

// checkFrontPartComponent refuses a key that is not on the allowlist.
func checkFrontPartComponent(key string) []article.Issue {
	if model.IsFrontPartComponent(key) {
		return nil
	}
	return []article.Issue{{Path: "/component", Message: msgFrontPartComponent}}
}

// checkFrontPartInput checks the title, the text and the display position.
func checkFrontPartInput(in frontPartInput) (title, text string, position int, issues []article.Issue) {
	title = strings.TrimSpace(in.title)
	if n := utf8.RuneCountInString(title); n == 0 || n > model.FrontPartTitleMax {
		issues = append(issues, article.Issue{Path: "/title", Message: msgFrontPartTitle})
	}
	text = strings.TrimSpace(in.text)
	if n := utf8.RuneCountInString(text); n == 0 || n > model.FrontPartTextMax {
		issues = append(issues, article.Issue{Path: "/text", Message: msgFrontPartText})
	}
	position, err := strconv.Atoi(strings.TrimSpace(in.position))
	if err != nil || position < 0 || position > model.FrontPartPositionMax {
		issues = append(issues, article.Issue{Path: "/position", Message: msgFrontPartPosition})
	}
	return title, text, position, issues
}

// frontPartScope says where a component shows, so the admin sees it above the content.
func frontPartScope(key string) string {
	if !model.IsFrontPartComponent(key) {
		return "Not shown on the site: the component is missing or unknown."
	}
	return "Shown above the main content on every site page. Component: “" +
		model.FrontPartComponentLabel(key) + "”."
}

func frontPartPath(id int64) string {
	return "/admin/frontparts/" + strconv.FormatInt(id, 10)
}

// frontPartLoad reads one row. With lock, the row is locked until the transaction ends.
func frontPartLoad(ctx context.Context, db rawer, id int64, lock bool) (frontPartRow, error) {
	query := `SELECT ` + frontPartCols + ` FROM front_parts WHERE id = ?`
	if lock {
		query += ` FOR UPDATE`
	}
	var row frontPartRow
	err := db.NewRaw(query, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return row, article.ErrNotFound
	}
	return row, err
}

// frontPartOptions lists the allowlisted components, with the row's choice marked.
func frontPartOptions(selected string) []frontPartOption {
	keys := model.FrontPartComponentKeys()
	out := make([]frontPartOption, 0, len(keys))
	for _, k := range keys {
		out = append(out, frontPartOption{Key: k, Label: model.FrontPartComponentLabel(k), Selected: k == selected})
	}
	return out
}

// frontPartTakenBy reports whether another row has the component enabled.
func frontPartTakenBy(ctx context.Context, db rawer, key string, exceptID int64) (bool, error) {
	var taken bool
	err := db.NewRaw(`SELECT EXISTS (SELECT 1 FROM front_parts WHERE component_enabled AND component_key = ? AND id <> ?)`,
		key, exceptID).Scan(ctx, &taken)
	return taken, err
}

func (s *Server) frontPartFail(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) {
		http.Error(w, msgFrontPartNotFound, http.StatusNotFound)
		return
	}
	s.log.Error("front part request failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

func (s *Server) frontPartList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var rows []frontPartRow
	if err := s.db.NewRaw(`SELECT `+frontPartCols+` FROM front_parts ORDER BY component_position, id`).Scan(ctx, &rows); err != nil {
		s.frontPartFail(w, err)
		return
	}
	page := frontPartListPage{Title: "Fragments", CSRF: s.csrfToken(ctx), Rows: rows}
	if r.URL.Query().Get("deleted") == "1" {
		page.Message = "Fragment deleted."
	}
	s.renderPage(w, http.StatusOK, "frontpart_list.html", page)
}

func (s *Server) frontPartNew(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s.renderPage(w, http.StatusOK, "frontpart_form.html", frontPartFormPage{Title: "New fragment", CSRF: s.csrfToken(ctx),
		New: true, Options: frontPartOptions(""), Position: "0"})
}

// frontPartFormRefused shows the form again with the typed values and the reasons.
func (s *Server) frontPartFormRefused(ctx context.Context, w http.ResponseWriter, status int, draft frontPartFormPage,
	issues []article.Issue) {
	draft.CSRF = s.csrfToken(ctx)
	draft.Issues = issues
	draft.Options = frontPartOptions(draft.Component)
	draft.Scope = frontPartScope(draft.Component)
	s.renderPage(w, status, "frontpart_form.html", draft)
}

// frontPartCreate adds a row. It is never enabled on creation; enabling is a separate, explicit step.
func (s *Server) frontPartCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !readForm(w, r) {
		return
	}
	in := frontPartInputFrom(r)
	draft := frontPartFormPage{Title: "New fragment", New: true, Name: in.title, Component: in.component,
		Text: in.text, Position: in.position}
	if !s.csrfOK(r) {
		s.frontPartFormRefused(ctx, w, http.StatusForbidden, draft, []article.Issue{{Message: msgCSRF}})
		return
	}
	title, text, position, issues := checkFrontPartInput(in)
	issues = append(issues, checkFrontPartComponent(in.component)...)
	if len(issues) > 0 {
		s.frontPartFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
		return
	}

	var id int64
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, frontPartLockKey).Exec(ctx); err != nil {
			return err
		}
		slug, err := uniqueSlugIn(ctx, tx, "front_parts", title)
		if errors.Is(err, errTaxSlug) {
			issues = append(issues, article.Issue{Path: "/title", Message: msgTaxSlug})
			return errTaxRefused
		}
		if err != nil {
			return err
		}
		return tx.NewRaw(`INSERT INTO front_parts (title, slug, preview_text, component_key, component_enabled,
				component_position, created_at, updated_at)
			VALUES (?, ?, ?, ?, FALSE, ?, now(), now()) RETURNING id`,
			title, slug, text, in.component, position).Scan(ctx, &id)
	})
	if errors.Is(err, errTaxRefused) {
		s.frontPartFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
		return
	}
	if err != nil {
		s.log.Error("front part not created")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, frontPartPath(id)+"?saved=1", http.StatusSeeOther)
}

func (s *Server) frontPartCard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := frontPartLoad(ctx, s.db, id, false)
	if err != nil {
		s.frontPartFail(w, err)
		return
	}
	page := frontPartFormPage{Title: row.Title, CSRF: s.csrfToken(ctx), ID: id, Name: row.Title,
		Component: row.ComponentKey, Text: row.PreviewText, Position: strconv.Itoa(row.Position),
		Options: frontPartOptions(row.ComponentKey), Row: row, Scope: frontPartScope(row.ComponentKey)}
	switch r.URL.Query().Get("saved") {
	case "1":
		page.Message = msgFrontPartSaved
	case "enabled":
		page.Message = msgFrontPartEnabled
	case "disabled":
		page.Message = msgFrontPartDisabled
	}
	s.renderPage(w, http.StatusOK, "frontpart_form.html", page)
}

// frontPartUpdate saves the fields a component shows and the position. An enabled component keeps its key.
func (s *Server) frontPartUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	in := frontPartInputFrom(r)
	draft := frontPartFormPage{Title: in.title, ID: id, Name: in.title, Component: in.component, Text: in.text,
		Position: in.position}
	if !s.csrfOK(r) {
		s.frontPartFormRefused(ctx, w, http.StatusForbidden, draft, []article.Issue{{Message: msgCSRF}})
		return
	}
	title, text, position, issues := checkFrontPartInput(in)
	if len(issues) > 0 {
		s.frontPartFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
		return
	}

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		cur, err := frontPartLoad(ctx, tx, id, true)
		if err != nil {
			return err
		}
		// The locked key is checked before the allowlist: an enabled row never changes its component.
		if cur.Enabled && cur.ComponentKey != in.component {
			draft.Component = cur.ComponentKey
			issues = append(issues, article.Issue{Path: "/component", Message: msgFrontPartLockedKey})
			return errTaxRefused
		}
		if ci := checkFrontPartComponent(in.component); len(ci) > 0 {
			issues = append(issues, ci...)
			return errTaxRefused
		}
		_, err = tx.NewRaw(`UPDATE front_parts SET title = ?, preview_text = ?, component_key = ?, component_position = ?,
			updated_at = now() WHERE id = ?`, title, text, in.component, position, id).Exec(ctx)
		return err
	})
	if errors.Is(err, errTaxRefused) {
		s.frontPartFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues)
		return
	}
	if err != nil {
		s.frontPartFail(w, err)
		return
	}
	http.Redirect(w, r, frontPartPath(id)+"?saved=1", http.StatusSeeOther)
}

// frontPartEnable shows the component on the site. The row must be valid, and no other row may already show it. The
// shared lock serializes enables, so two requests cannot both pass the check; the unique index is a second guard.
func (s *Server) frontPartEnable(w http.ResponseWriter, r *http.Request) {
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
		http.Error(w, msgCSRF, http.StatusForbidden)
		return
	}

	var refusal string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, frontPartLockKey).Exec(ctx); err != nil {
			return err
		}
		cur, err := frontPartLoad(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch {
		case cur.ComponentKey == "" || !model.IsFrontPartComponent(cur.ComponentKey):
			refusal = msgFrontPartComponent
		case !model.FrontPartFieldsValid(cur.Title, cur.PreviewText):
			refusal = msgFrontPartInvalid
		}
		if refusal != "" {
			return errTaxRefused
		}
		taken, err := frontPartTakenBy(ctx, tx, cur.ComponentKey, id)
		if err != nil {
			return err
		}
		if taken {
			refusal = msgFrontPartTaken
			return errTaxRefused
		}
		_, err = tx.NewRaw(`UPDATE front_parts SET component_enabled = TRUE, updated_at = now() WHERE id = ?`, id).Exec(ctx)
		return err
	})
	switch {
	case err == nil:
		http.Redirect(w, r, frontPartPath(id)+"?saved=enabled", http.StatusSeeOther)
	case errors.Is(err, errTaxRefused):
		page, perr := s.frontPartPreviewFor(ctx, id)
		if perr != nil {
			s.frontPartFail(w, perr)
			return
		}
		page.Issues = []article.Issue{{Message: refusal}}
		s.renderPage(w, http.StatusUnprocessableEntity, "frontpart_preview.html", page)
	default:
		s.frontPartFail(w, err)
	}
}

// frontPartDisable takes the component off the site on the next request.
func (s *Server) frontPartDisable(w http.ResponseWriter, r *http.Request) {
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
		http.Error(w, msgCSRF, http.StatusForbidden)
		return
	}
	var updated int64
	err := s.db.NewRaw(`UPDATE front_parts SET component_enabled = FALSE, updated_at = now() WHERE id = ? RETURNING id`,
		id).Scan(ctx, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		s.frontPartFail(w, article.ErrNotFound)
		return
	}
	if err != nil {
		s.frontPartFail(w, err)
		return
	}
	http.Redirect(w, r, frontPartPath(id)+"?saved=disabled", http.StatusSeeOther)
}

// frontPartPreview shows what the site would show for the row, and why it would not, if it would not.
func (s *Server) frontPartPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	page, err := s.frontPartPreviewFor(ctx, id)
	if err != nil {
		s.frontPartFail(w, err)
		return
	}
	s.renderPage(w, http.StatusOK, "frontpart_preview.html", page)
}

// frontPartPreviewFor checks a row the way enable and the public read do, without writing anything.
func (s *Server) frontPartPreviewFor(ctx context.Context, id int64) (frontPartPreviewPage, error) {
	row, err := frontPartLoad(ctx, s.db, id, false)
	if err != nil {
		return frontPartPreviewPage{}, err
	}
	page := frontPartPreviewPage{Title: "Preview: " + row.Title, CSRF: s.csrfToken(ctx), Row: row,
		Scope: frontPartScope(row.ComponentKey)}
	if row.ComponentKey == "" || !model.IsFrontPartComponent(row.ComponentKey) {
		page.Issues = append(page.Issues, article.Issue{Path: "/component", Message: msgFrontPartComponent})
	}
	if !model.FrontPartFieldsValid(row.Title, row.PreviewText) {
		page.Issues = append(page.Issues, article.Issue{Path: "/text", Message: msgFrontPartInvalid})
	}
	if len(page.Issues) == 0 && row.Enabled {
		taken, err := frontPartTakenBy(ctx, s.db, row.ComponentKey, id)
		if err != nil {
			return frontPartPreviewPage{}, err
		}
		if taken {
			page.Issues = append(page.Issues, article.Issue{Path: "/component", Message: msgFrontPartTaken})
		}
	}
	page.WouldShow = row.Enabled && len(page.Issues) == 0
	if page.WouldShow {
		page.Projection = model.ProjectFrontParts([]model.FrontPartRow{{Component: row.ComponentKey, Title: row.Title,
			Text: row.PreviewText}})
	}
	return page, nil
}

func (s *Server) frontPartDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := frontPartLoad(ctx, s.db, id, false)
	if err != nil {
		s.frontPartFail(w, err)
		return
	}
	s.renderPage(w, http.StatusOK, "frontpart_delete.html", frontPartDeletePage{Title: "Delete: " + row.Title,
		CSRF: s.csrfToken(ctx), ID: id, Name: row.Title})
}

// frontPartDelete removes the row. An enabled component disappears from the site with it.
func (s *Server) frontPartDelete(w http.ResponseWriter, r *http.Request) {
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
		row, err := frontPartLoad(ctx, s.db, id, false)
		if err != nil {
			s.frontPartFail(w, err)
			return
		}
		s.renderPage(w, http.StatusForbidden, "frontpart_delete.html", frontPartDeletePage{Title: "Delete: " + row.Title,
			CSRF: s.csrfToken(ctx), ID: id, Name: row.Title, Issues: []article.Issue{{Message: msgCSRF}}})
		return
	}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := frontPartLoad(ctx, tx, id, true); err != nil {
			return err
		}
		_, err := tx.NewRaw(`DELETE FROM front_parts WHERE id = ?`, id).Exec(ctx)
		return err
	})
	if err != nil {
		s.frontPartFail(w, err)
		return
	}
	http.Redirect(w, r, "/admin/frontparts?deleted=1", http.StatusSeeOther)
}

package admin

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"

	"api-go/internal/article"
	"api-go/internal/media"
	"api-go/internal/model"
)

// Legacy posts (route_mode legacy_canonical) keep their content in posts itself. This form edits them. A modular
// anchor is refused here, as the Symfony PostController refused it: its content lives in post_locales.

const (
	maxLegacyContentBytes = 1 << 20
	maxLegacyDescBytes    = 16 << 10
	legacyBodyBytes       = maxLegacyContentBytes + maxCoverBodyBytes + 64<<10
	legacyDateLayout      = "2006-01-02T15:04"
	msgModularLegacy      = "This is a modular article. Use the article editor."
	msgLegacyRefused      = "Article was not saved."
)

// legacyLimits are the byte caps of the form fields. A field that is not listed is refused.
var legacyLimits = map[string]int64{
	"csrf_token": 256, "title": 1024, "slug": 512, "description": maxLegacyDescBytes, "content": maxLegacyContentBytes,
	"created_at": 64, "author_id": 32, "category_id": 32, "original_locale": 16,
	"hidden": 8, "featured": 8, "remove_cover": 8, "tag_id": 32,
}

var (
	errFieldLarge = errors.New("admin: form field too large")
	errNotLegacy  = errors.New("admin: not a legacy post")
)

// lineEnds turns the browser's line breaks (CRLF, lone CR) into LF.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// keepText returns the stored text when the submitted text is the same once line breaks are normalized, so a save that
// does not change a field leaves its bytes alone. Otherwise it returns the submitted text with LF line breaks.
func keepText(stored, submitted string) string {
	if lineEnds.Replace(stored) == lineEnds.Replace(submitted) {
		return stored
	}
	return lineEnds.Replace(submitted)
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// legacyInput is the posted form. Values are kept as typed, so a refused save shows them again.
type legacyInput struct {
	vals  map[string]string // every field except tag_id; a field that was not sent is absent
	tags  []string          // tag_id, repeated
	cover []byte            // the new cover file, nil when none was chosen
}

// readLegacyForm reads the multipart body through the route's cap. Each field is capped separately, and an unknown
// field makes the request malformed.
func readLegacyForm(r *http.Request) (legacyInput, error) {
	in := legacyInput{vals: map[string]string{}}
	if r.ContentLength > legacyBodyBytes {
		return in, errCoverBodyLarge
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return in, errCoverMalformed
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return in, nil
		}
		if err != nil {
			return in, bodyError(err)
		}
		err = in.addPart(part)
		_ = part.Close()
		if err != nil {
			return in, err
		}
	}
}

func (in *legacyInput) addPart(part *multipart.Part) error {
	name := part.FormName()
	if name == "cover" {
		b, err := io.ReadAll(io.LimitReader(part, media.MaxFileBytes+1))
		if err != nil {
			return bodyError(err)
		}
		if len(b) > media.MaxFileBytes {
			return errCoverFileLarge
		}
		if len(b) > 0 {
			in.cover = b // an empty file part is a form with no cover chosen
		}
		return nil
	}
	limit, ok := legacyLimits[name]
	if !ok {
		return errCoverMalformed
	}
	b, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return bodyError(err)
	}
	if int64(len(b)) > limit {
		return errFieldLarge
	}
	if name == "tag_id" {
		in.tags = append(in.tags, string(b))
		return nil
	}
	if _, dup := in.vals[name]; dup {
		return errCoverMalformed
	}
	in.vals[name] = string(b)
	return nil
}

// legacyRow is the stored state of one post that the legacy form reads and writes.
type legacyRow struct {
	ID             int64      `bun:"id"`
	Title          string     `bun:"title"`
	Slug           string     `bun:"slug"`
	Content        string     `bun:"content"`
	Description    *string    `bun:"description"`
	Image          *string    `bun:"image"`
	Hidden         bool       `bun:"status"`
	Featured       bool       `bun:"is_featured"`
	CreatedAt      *time.Time `bun:"created_at"`
	AuthorID       *int64     `bun:"user_id"`
	CategoryID     *int64     `bun:"category_id"`
	Route          string     `bun:"route_mode"`
	OriginalLocale *string    `bun:"original_locale"`
	PrimaryLocale  *string    `bun:"primary_locale"`
}

const legacyColumns = `id, title, slug, content, description, image, status, is_featured, created_at, user_id,
	category_id, route_mode, original_locale, primary_locale`

// rawer is what the database and a transaction share for raw queries, so both can be passed to the same helpers.
type rawer interface {
	NewRaw(query string, args ...interface{}) *bun.RawQuery
}

// loadLegacy reads one post. db is the database or a transaction; lock takes the row lock for the transaction.
func loadLegacy(ctx context.Context, db rawer, id int64, lock bool) (*legacyRow, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	var row legacyRow
	err := db.NewRaw(`SELECT `+legacyColumns+` FROM posts WHERE id = ?`+suffix, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, article.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// legacyID parses the {id} of a legacy route.
func legacyID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

// legacyFailed answers a request about one post. A modular anchor is refused with 409, as the Symfony controller did.
func (s *Server) legacyFailed(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, article.ErrNotFound):
		http.Error(w, "Article not found.", http.StatusNotFound)
	case errors.Is(err, errNotLegacy):
		http.Error(w, msgModularLegacy, http.StatusConflict)
	default:
		s.log.Error("legacy post request failed")
		http.Error(w, msgInternal, http.StatusInternalServerError)
	}
}

// legacyBodyFailed answers a body that the form cannot read.
func (s *Server) legacyBodyFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, errCoverBodyLarge) || errors.Is(err, errCoverFileLarge) || errors.Is(err, errFieldLarge) {
		http.Error(w, msgTooLarge, http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, msgMalformed, http.StatusBadRequest)
}

// tagIDs returns the tags of a post.
func tagIDs(ctx context.Context, db rawer, postID int64) (map[int64]bool, error) {
	var rows []struct {
		TagID int64 `bun:"tag_id"`
	}
	if err := db.NewRaw(`SELECT tag_id FROM post_tags WHERE post_id = ?`, postID).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(rows))
	for _, r := range rows {
		out[r.TagID] = true
	}
	return out, nil
}

// syncTags makes the post's tags exactly want: missing links are added, unwanted ones removed, kept ones untouched.
func syncTags(ctx context.Context, tx bun.Tx, postID int64, want []int64) error {
	have, err := tagIDs(ctx, tx, postID)
	if err != nil {
		return err
	}
	wanted := make(map[int64]bool, len(want))
	for _, id := range want {
		wanted[id] = true
	}
	var drop []int64
	for id := range have {
		if !wanted[id] {
			drop = append(drop, id)
		}
	}
	if len(drop) > 0 {
		if _, err := tx.NewRaw(`DELETE FROM post_tags WHERE post_id = ? AND tag_id IN (?)`, postID, bun.List(drop)).Exec(ctx); err != nil {
			return err
		}
	}
	for _, id := range want {
		if have[id] {
			continue
		}
		if _, err := tx.NewRaw(`INSERT INTO post_tags (post_id, tag_id, created_at, updated_at) VALUES (?, ?, now(), now())`,
			postID, id).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// exists reports whether a row with this id is in table. table is a literal from this file, never user input.
func (s *Server) exists(ctx context.Context, table string, id int64) (bool, error) {
	var ok bool
	err := s.db.NewRaw(`SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = ?)`, id).Scan(ctx, &ok)
	return ok, err
}

// translationLocales lists the locales a post already has a translation row for.
func (s *Server) translationLocales(ctx context.Context, postID int64) ([]string, error) {
	var rows []struct {
		Locale string `bun:"locale"`
	}
	if err := s.db.NewRaw(`SELECT locale FROM post_locales WHERE post_id = ?`, postID).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Locale)
	}
	return out, nil
}

// legacyValues are the posted values, checked and converted. Text fields that were not changed keep their stored bytes.
type legacyValues struct {
	title          string
	slug           string
	slugChanged    bool
	content        string
	description    *string
	createdAt      *time.Time
	authorID       int64
	categoryID     *int64
	originalLocale *string
	tags           []int64
	hidden         bool
	featured       bool
	removeCover    bool
}

// legacyCheck validates the posted form against the stored post (nil on creation). It returns issues for each refused
// field; nothing is written here.
func (s *Server) legacyCheck(ctx context.Context, row *legacyRow, in legacyInput) (legacyValues, []article.Issue, error) {
	var v legacyValues
	var issues []article.Issue
	refuse := func(path, code string) {
		issues = append(issues, article.Issue{Path: path, Code: code})
	}

	v.title = strings.TrimSpace(in.vals["title"])
	if v.title == "" || utf8.RuneCountInString(v.title) > 255 {
		refuse("/title", "invalid_title")
	}

	var stored struct {
		content, description string
		created              *time.Time
		authorID             *int64
		categoryID           *int64
		originalLocale       *string
	}
	if row != nil {
		stored.content = row.Content
		stored.description = derefText(row.Description)
		stored.created = row.CreatedAt
		stored.authorID = row.AuthorID
		stored.categoryID = row.CategoryID
		stored.originalLocale = row.OriginalLocale
	}

	content, sent := in.vals["content"]
	if !sent {
		content = stored.content
	}
	v.content = keepText(stored.content, content)
	description, sent := in.vals["description"]
	if !sent {
		description = stored.description
	}
	v.description = nilIfEmpty(keepText(stored.description, description))

	if row == nil {
		if v.title != "" && !article.ValidSlug(article.SlugFromTitle(v.title)) {
			refuse("/title", article.CodeSlugFromTitle)
		}
	} else if want, sent := in.vals["slug"]; sent && want != row.Slug {
		v.slug, v.slugChanged = want, true
		if !article.ValidSlug(want) {
			refuse("/slug", article.CodeInvalidSlug)
		} else {
			taken, err := s.slugTakenByOther(ctx, want, row.ID)
			if err != nil {
				return v, nil, err
			}
			if taken {
				refuse("/slug", "slug_taken")
			}
		}
	}

	if err := s.checkDate(ctx, row, in, &v, refuse, stored.created); err != nil {
		return v, nil, err
	}

	var authorID int64
	if raw, sent := in.vals["author_id"]; sent {
		authorID, _ = strconv.ParseInt(raw, 10, 64)
	} else if stored.authorID != nil {
		authorID = *stored.authorID
	}
	authorFound := false
	if authorID > 0 {
		var err error
		if authorFound, err = s.exists(ctx, "users", authorID); err != nil {
			return v, nil, err
		}
	}
	if authorFound {
		v.authorID = authorID
	} else {
		refuse("/author_id", "author_missing")
	}

	if raw, sent := in.vals["category_id"]; !sent {
		v.categoryID = stored.categoryID
	} else if raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		found := false
		if err == nil {
			if found, err = s.exists(ctx, "categories", id); err != nil {
				return v, nil, err
			}
		}
		if found {
			v.categoryID = &id
		} else {
			refuse("/category_id", "category_missing")
		}
	}

	seen := map[int64]bool{}
	var ids []int64
	for _, raw := range in.tags {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			refuse("/tag_id", "tag_missing")
			continue
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		var found int64
		if err := s.db.NewRaw(`SELECT count(*) FROM tags WHERE id IN (?)`, bun.List(ids)).Scan(ctx, &found); err != nil {
			return v, nil, err
		}
		if found != int64(len(ids)) {
			refuse("/tag_id", "tag_missing")
		}
	}
	v.tags = ids

	if err := s.checkOriginal(ctx, row, in, &v, refuse, stored.originalLocale); err != nil {
		return v, nil, err
	}

	v.hidden = in.vals["hidden"] == "1"
	v.featured = in.vals["featured"] == "1"
	v.removeCover = in.vals["remove_cover"] == "1"
	return v, issues, nil
}

// checkDate reads created_at. A value that was not changed keeps its stored instant; an empty value on creation means now.
func (s *Server) checkDate(ctx context.Context, row *legacyRow, in legacyInput, v *legacyValues,
	refuse func(path, code string), stored *time.Time) error {
	raw, sent := in.vals["created_at"]
	if !sent && stored != nil {
		raw = stored.UTC().Format(legacyDateLayout)
	}
	switch {
	case raw == "" && row == nil:
		now := time.Now().UTC()
		v.createdAt = &now
	case raw == "" && stored == nil:
		v.createdAt = nil
	case raw == "":
		refuse("/created_at", "invalid_date")
	case stored != nil && stored.UTC().Format(legacyDateLayout) == raw:
		v.createdAt = stored
	default:
		t, err := time.ParseInLocation(legacyDateLayout, raw, time.UTC)
		if err != nil {
			refuse("/created_at", "invalid_date")
		} else {
			v.createdAt = &t
		}
	}
	return nil
}

// checkOriginal validates original_locale. A classified original cannot be cleared while translations exist, and cannot
// be set to a language that already has a translation.
func (s *Server) checkOriginal(ctx context.Context, row *legacyRow, in legacyInput, v *legacyValues,
	refuse func(path, code string), stored *string) error {
	raw, sent := in.vals["original_locale"]
	if !sent {
		raw = derefText(stored)
	}
	var translated []string
	if row != nil {
		var err error
		if translated, err = s.translationLocales(ctx, row.ID); err != nil {
			return err
		}
	}
	switch raw {
	case "":
		if len(translated) > 0 {
			refuse("/original_locale", "locale_has_translations")
		}
	case model.LocaleRU, model.LocaleEN:
		if slices.Contains(translated, raw) {
			refuse("/original_locale", "original_locale_taken")
		}
		v.originalLocale = &raw
	default:
		refuse("/original_locale", "locale_invalid")
	}
	return nil
}

// slugTakenByOther reports whether a post other than id has the slug.
func (s *Server) slugTakenByOther(ctx context.Context, want string, id int64) (bool, error) {
	var taken bool
	err := s.db.NewRaw(`SELECT EXISTS (SELECT 1 FROM posts WHERE slug = ? AND id <> ?)`, want, id).Scan(ctx, &taken)
	return taken, err
}

// legacyDraft is the form as the user sees it: the stored values on a fresh page, the posted values after a refusal.
type legacyDraft struct {
	title          string
	slug           string
	createdAt      string
	description    string
	content        string
	originalLocale string
	cover          string
	authorID       int64
	categoryID     int64
	tags           map[int64]bool
	hidden         bool
	featured       bool
	slugEdit       bool
}

// draftFromRow is the stored state, for a fresh page.
func draftFromRow(row *legacyRow, tags map[int64]bool, slugEdit bool) legacyDraft {
	d := legacyDraft{
		title: row.Title, slug: row.Slug, description: derefText(row.Description), content: row.Content,
		originalLocale: derefText(row.OriginalLocale), cover: derefText(row.Image), tags: tags,
		hidden: row.Hidden, featured: row.Featured, slugEdit: slugEdit,
	}
	if row.AuthorID != nil {
		d.authorID = *row.AuthorID
	}
	if row.CategoryID != nil {
		d.categoryID = *row.CategoryID
	}
	if row.CreatedAt != nil {
		d.createdAt = row.CreatedAt.UTC().Format(legacyDateLayout)
	}
	return d
}

// draftFromInput is what the user posted, for a page shown after a refusal. Fields that were not sent keep the stored
// value; checkboxes that were not ticked are off.
func draftFromInput(row *legacyRow, in legacyInput, slugEdit bool) legacyDraft {
	var d legacyDraft
	if row != nil {
		d = draftFromRow(row, nil, slugEdit)
	}
	set := func(key string, dst *string) {
		if v, ok := in.vals[key]; ok {
			*dst = v
		}
	}
	set("title", &d.title)
	set("slug", &d.slug)
	set("created_at", &d.createdAt)
	set("description", &d.description)
	set("content", &d.content)
	set("original_locale", &d.originalLocale)
	if v, ok := in.vals["author_id"]; ok {
		d.authorID, _ = strconv.ParseInt(v, 10, 64)
	}
	if v, ok := in.vals["category_id"]; ok {
		d.categoryID, _ = strconv.ParseInt(v, 10, 64)
	}
	d.hidden = in.vals["hidden"] == "1"
	d.featured = in.vals["featured"] == "1"
	d.slugEdit = slugEdit
	d.tags = map[int64]bool{}
	for _, raw := range in.tags {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			d.tags[id] = true
		}
	}
	return d
}

// option is one entry of a select or a checkbox list.
type option struct {
	ID       int64
	Label    string
	Selected bool
}

type optionRow struct {
	ID    int64  `bun:"id"`
	Label string `bun:"label"`
}

// translationLink points at the modular editor's tab of the other language, where a translation is written.
type translationLink struct {
	Label string
	URL   string
}

// postFormData is the page model of the legacy form.
type postFormData struct {
	ID             int64
	CSRF           string
	Title          string
	Slug           string
	SlugEdit       bool
	CreatedAt      string
	Description    string
	Content        string
	Cover          string
	CoverURL       string
	OriginalLocale string
	Hidden         bool
	Featured       bool
	Authors        []option
	Categories     []option
	Tags           []option
	Translations   []translationLink
	Issues         []article.Issue
	Message        string
}

// legacyOptions loads the select lists, with the draft's choices marked.
func (s *Server) legacyOptions(ctx context.Context, d legacyDraft) (authors, categories, tags []option, err error) {
	var users, cats, tagRows []optionRow
	if err := s.db.NewRaw(`SELECT id, name AS label FROM users ORDER BY name, id`).Scan(ctx, &users); err != nil {
		return nil, nil, nil, err
	}
	if err := s.db.NewRaw(`SELECT id, title AS label FROM categories ORDER BY title, id`).Scan(ctx, &cats); err != nil {
		return nil, nil, nil, err
	}
	if err := s.db.NewRaw(`SELECT id, title AS label FROM tags ORDER BY title, id`).Scan(ctx, &tagRows); err != nil {
		return nil, nil, nil, err
	}
	return pick(users, func(id int64) bool { return id == d.authorID }),
		pick(cats, func(id int64) bool { return id == d.categoryID }),
		pick(tagRows, func(id int64) bool { return d.tags[id] }),
		nil
}

func pick(rows []optionRow, selected func(int64) bool) []option {
	out := make([]option, 0, len(rows))
	for _, r := range rows {
		out = append(out, option{ID: r.ID, Label: r.Label, Selected: selected(r.ID)})
	}
	return out
}

// legacyTranslations links to the translation tab of the modular editor. An unclassified post has none.
func legacyTranslations(row *legacyRow) []translationLink {
	if row == nil || row.OriginalLocale == nil {
		return nil
	}
	other := model.LocaleEN
	if *row.OriginalLocale == model.LocaleEN {
		other = model.LocaleRU
	}
	return []translationLink{{Label: "Translation: " + localeLabel(other), URL: articlePath(row.ID, other)}}
}

// renderLegacy shows the form. A refused save passes its posted draft, so the text typed stays on the page.
func (s *Server) renderLegacy(ctx context.Context, w http.ResponseWriter, status int, row *legacyRow, d legacyDraft,
	token string, issues []article.Issue, msg string) {
	authors, categories, tags, err := s.legacyOptions(ctx, d)
	if err != nil {
		s.log.Error("legacy form options failed")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	page := postFormData{
		CSRF: token, Title: d.title, Slug: d.slug, SlugEdit: d.slugEdit, CreatedAt: d.createdAt,
		Description: d.description, Content: d.content, Cover: d.cover, OriginalLocale: d.originalLocale,
		Hidden: d.hidden, Featured: d.featured, Authors: authors, Categories: categories, Tags: tags,
		Translations: legacyTranslations(row), Issues: localizeIssues(issues), Message: msg,
	}
	if row != nil {
		page.ID = row.ID
	}
	if d.cover != "" {
		page.CoverURL = s.media.URL(media.TargetPost.Key(d.cover))
	}
	// Jodit styles its UI inline, and legacy bodies carry style attributes. Scripts stay 'self' only.
	w.Header().Set("Content-Security-Policy", strings.Replace(s.csp, "style-src 'self';", "style-src 'self' 'unsafe-inline';", 1))
	s.renderPage(w, status, "post_form.html", page)
}

// legacyNew shows an empty form for a new legacy post. The author defaults to the signed-in administrator.
func (s *Server) legacyNew(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := legacyDraft{authorID: int64(s.sessions.GetInt(ctx, sessionUserKey)), tags: map[int64]bool{}}
	s.renderLegacy(ctx, w, http.StatusOK, nil, d, s.csrfToken(ctx), nil, "")
}

// legacyEdit shows the stored post. A modular anchor is sent to the article editor, as the Symfony controller did.
func (s *Server) legacyEdit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := loadLegacy(ctx, s.db, id, false)
	if err == nil && row.Route != model.RouteModeLegacy {
		locale := derefText(row.PrimaryLocale)
		if locale == "" {
			locale = model.LocaleRU
		}
		http.Redirect(w, r, articlePath(id, locale), http.StatusSeeOther)
		return
	}
	if err != nil {
		s.legacyFailed(w, err)
		return
	}
	tags, err := tagIDs(ctx, s.db, id)
	if err != nil {
		s.legacyFailed(w, err)
		return
	}
	d := draftFromRow(row, tags, r.URL.Query().Get("slug") == "edit")
	msg := ""
	if r.URL.Query().Get("saved") == "1" {
		msg = "Saved."
	}
	s.renderLegacy(ctx, w, http.StatusOK, row, d, s.csrfToken(ctx), nil, msg)
}

// legacyCreate creates a legacy post from the form.
func (s *Server) legacyCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	in, err := readLegacyForm(r)
	if err != nil {
		s.legacyBodyFailed(w, err)
		return
	}
	if !s.csrfValid(ctx, in.vals["csrf_token"]) {
		s.renderLegacy(ctx, w, http.StatusForbidden, nil, draftFromInput(nil, in, false), s.csrfToken(ctx), nil, msgCSRF)
		return
	}
	s.legacySave(ctx, w, r, nil, in)
}

// legacyUpdate saves an existing legacy post. A modular anchor is refused with 409.
func (s *Server) legacyUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	in, err := readLegacyForm(r)
	if err != nil {
		s.legacyBodyFailed(w, err)
		return
	}
	row, err := loadLegacy(ctx, s.db, id, false)
	if err != nil {
		s.legacyFailed(w, err)
		return
	}
	if row.Route != model.RouteModeLegacy {
		s.legacyFailed(w, errNotLegacy)
		return
	}
	_, slugSent := in.vals["slug"]
	if !s.csrfValid(ctx, in.vals["csrf_token"]) {
		s.renderLegacy(ctx, w, http.StatusForbidden, row, draftFromInput(row, in, slugSent), s.csrfToken(ctx), nil, msgCSRF)
		return
	}
	s.legacySave(ctx, w, r, row, in)
}

// legacySave checks the form and writes it. The cover file is written first and removed again if the row write fails.
func (s *Server) legacySave(ctx context.Context, w http.ResponseWriter, r *http.Request, row *legacyRow, in legacyInput) {
	_, slugSent := in.vals["slug"]
	v, issues, err := s.legacyCheck(ctx, row, in)
	if err != nil {
		s.log.Error("legacy form check failed")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	if len(issues) > 0 {
		s.renderLegacy(ctx, w, http.StatusUnprocessableEntity, row, draftFromInput(row, in, slugSent),
			s.csrfToken(ctx), issues, msgLegacyRefused)
		return
	}

	cover, reason, err := s.storeImage(ctx, media.TargetPost, in.cover)
	switch {
	case errors.Is(err, media.ErrBusy):
		s.renderLegacy(ctx, w, http.StatusServiceUnavailable, row, draftFromInput(row, in, slugSent),
			s.csrfToken(ctx), nil, msgCoverBusy)
		return
	case err != nil:
		s.log.Error("legacy cover not stored")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	case reason != "":
		issue := article.Issue{Path: "/cover", Code: "cover", Message: coverReasonText[reason]}
		s.renderLegacy(ctx, w, http.StatusUnprocessableEntity, row, draftFromInput(row, in, slugSent),
			s.csrfToken(ctx), []article.Issue{issue}, msgLegacyRefused)
		return
	}

	id, oldImage, err := s.writeLegacy(ctx, row, v, cover)
	if err != nil {
		var conflict *article.ConflictError
		var validation *article.ValidationError
		switch {
		case errors.As(err, &validation):
			s.renderLegacy(ctx, w, http.StatusUnprocessableEntity, row, draftFromInput(row, in, slugSent),
				s.csrfToken(ctx), validation.Issues, msgLegacyRefused)
		case errors.As(err, &conflict):
			issue := article.Issue{Path: "/slug", Code: "slug_taken"}
			s.renderLegacy(ctx, w, http.StatusUnprocessableEntity, row, draftFromInput(row, in, slugSent),
				s.csrfToken(ctx), []article.Issue{issue}, msgLegacyRefused)
		case errors.Is(err, errCategoryGone):
			issue := article.Issue{Path: "/category_id", Code: "category_missing"}
			s.renderLegacy(ctx, w, http.StatusUnprocessableEntity, row, draftFromInput(row, in, slugSent),
				s.csrfToken(ctx), []article.Issue{issue}, msgLegacyRefused)
		case errors.Is(err, errTagGone):
			issue := article.Issue{Path: "/tag_id", Code: "tag_missing"}
			s.renderLegacy(ctx, w, http.StatusUnprocessableEntity, row, draftFromInput(row, in, slugSent),
				s.csrfToken(ctx), []article.Issue{issue}, msgLegacyRefused)
		case errors.Is(err, errNotLegacy), errors.Is(err, article.ErrNotFound):
			s.legacyFailed(w, err)
		default:
			s.log.Error("legacy post not written")
			http.Error(w, msgInternal, http.StatusInternalServerError)
		}
		return
	}
	if oldImage != "" {
		s.releaseCover(ctx, oldImage)
	}
	s.announceLegacy(ctx, id)
	http.Redirect(w, r, "/admin/posts/"+strconv.FormatInt(id, 10)+"/edit?saved=1", http.StatusSeeOther)
}

// storeImage writes an uploaded image under the target: the original privately, the WebP publicly. A nil file writes
// nothing. reason is set when the file is refused.
func (s *Server) storeImage(ctx context.Context, t media.Target, file []byte) (*media.Prepared, media.Reason, error) {
	if file == nil {
		return nil, "", nil
	}
	p, err := s.media.Prepare(ctx, t, file)
	var rej *media.RejectError
	if errors.As(err, &rej) {
		return nil, rej.Reason, nil
	}
	if err != nil {
		return nil, "", err
	}
	if err := s.media.Put(ctx, media.Private, p.OriginalKey, p.Original, p.OriginalType); err != nil {
		return nil, "", err
	}
	if err := s.media.Put(ctx, media.Public, p.Key, p.WebP, "image/webp"); err != nil {
		s.discardNew(ctx, p.Key) // the name is unique to this upload, so removing it is safe
		return nil, "", err
	}
	return &p, "", nil
}

// writeLegacy writes the post in one transaction. A failure before COMMIT is a known rollback, and the new WebP is
// removed. A failure at COMMIT is unknown, so the new WebP is kept. oldImage is set only when the cover changed.
func (s *Server) writeLegacy(ctx context.Context, row *legacyRow, v legacyValues, cover *media.Prepared) (int64, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		discardCover(ctx, s, cover)
		return 0, "", err
	}
	id, oldImage, err := writeLegacyTx(ctx, tx, row, v, cover)
	if err != nil {
		_ = tx.Rollback()
		discardCover(ctx, s, cover)
		return 0, "", err
	}
	if err := tx.Commit(); err != nil {
		s.log.Error("legacy commit outcome unknown; the new cover file is kept")
		return 0, "", err
	}
	return id, oldImage, nil
}

func discardCover(ctx context.Context, s *Server, cover *media.Prepared) {
	if cover != nil {
		s.discardNew(ctx, cover.Key)
	}
}

func writeLegacyTx(ctx context.Context, tx bun.Tx, row *legacyRow, v legacyValues, cover *media.Prepared) (int64, string, error) {
	// The form was checked before this transaction. A category or tag deleted since then must not be linked now, so
	// the links are checked again under the shared taxonomy lock, which a delete waits for.
	if err := lockTaxonomyShared(ctx, tx); err != nil {
		return 0, "", err
	}
	if err := article.LockAuthor(ctx, tx, v.authorID); err != nil {
		return 0, "", err
	}
	if err := checkLegacyLinks(ctx, tx, v); err != nil {
		return 0, "", err
	}
	now := time.Now().UTC()
	if row == nil {
		slug, err := article.UniqueSlug(ctx, tx, v.title)
		if err != nil {
			return 0, "", err
		}
		var image *string
		if cover != nil {
			name := cover.Name
			image = &name
		}
		var id int64
		err = tx.NewRaw(`INSERT INTO posts (title, slug, content, description, image, status, is_featured, views_count,
				views, route_mode, original_locale, user_id, category_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, ?, ?, ?, ?)
			RETURNING id`,
			v.title, slug, v.content, v.description, image, v.hidden, v.featured, model.RouteModeLegacy,
			v.originalLocale, v.authorID, v.categoryID, v.createdAt, now).Scan(ctx, &id)
		if err != nil {
			return 0, "", err
		}
		return id, "", syncTags(ctx, tx, id, v.tags)
	}

	locked, err := loadLegacy(ctx, tx, row.ID, true)
	if err != nil {
		return 0, "", err
	}
	if locked.Route != model.RouteModeLegacy {
		return 0, "", errNotLegacy
	}
	if v.slugChanged {
		if err := article.SetSlug(ctx, tx, row.ID, v.slug); err != nil {
			return 0, "", err
		}
	}

	image := locked.Image
	switch {
	case cover != nil:
		name := cover.Name
		image = &name
	case v.removeCover:
		image = nil
	}
	oldImage := ""
	if derefText(image) != derefText(locked.Image) {
		oldImage = derefText(locked.Image)
	}

	_, err = tx.NewRaw(`UPDATE posts SET title = ?, content = ?, description = ?, image = ?, status = ?, is_featured = ?,
			original_locale = ?, user_id = ?, category_id = ?, created_at = ?, updated_at = ?
		WHERE id = ?`,
		v.title, v.content, v.description, image, v.hidden, v.featured, v.originalLocale, v.authorID, v.categoryID,
		v.createdAt, now, row.ID).Exec(ctx)
	if err != nil {
		return 0, "", err
	}
	return row.ID, oldImage, syncTags(ctx, tx, row.ID, v.tags)
}

// deletePage is the confirmation page of a delete.
type deletePage struct {
	ID           int64
	Title        string
	Slug         string
	Translations int64
	Tags         int64
	Likes        int64
	Comments     int64
	CSRF         string
}

// legacyDeleteConfirm shows what a delete removes. The delete itself is a separate POST.
func (s *Server) legacyDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	row, err := loadLegacy(ctx, s.db, id, false)
	if err != nil {
		s.legacyFailed(w, err)
		return
	}
	if row.Route != model.RouteModeLegacy {
		s.legacyFailed(w, errNotLegacy)
		return
	}
	var counts struct {
		Translations int64 `bun:"translations"`
		Tags         int64 `bun:"tags"`
		Likes        int64 `bun:"likes"`
		Comments     int64 `bun:"comments"`
	}
	// The comments table has no foreign key, so its rows are counted and removed with the post explicitly.
	err = s.db.NewRaw(`SELECT (SELECT count(*) FROM post_locales WHERE post_id = ?) AS translations,
			(SELECT count(*) FROM post_tags WHERE post_id = ?) AS tags,
			(SELECT count(*) FROM posts_likes WHERE post_id = ?) AS likes,
			(SELECT count(*) FROM comments WHERE post_id = ?) AS comments`, id, id, id, id).Scan(ctx, &counts)
	if err != nil {
		s.legacyFailed(w, err)
		return
	}
	s.renderPage(w, http.StatusOK, "post_delete.html", deletePage{ID: id, Title: row.Title, Slug: row.Slug,
		Translations: counts.Translations, Tags: counts.Tags, Likes: counts.Likes, Comments: counts.Comments,
		CSRF: s.csrfToken(ctx)})
}

// legacyDelete removes a legacy post with its tag links and likes. Translation rows go with it through the foreign key
// on post_locales. The cover file is removed only if no other post names it.
func (s *Server) legacyDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !readForm(w, r) {
		return
	}
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !s.csrfOK(r) {
		http.Error(w, msgCSRF, http.StatusForbidden)
		return
	}
	var image string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		row, err := loadLegacy(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if row.Route != model.RouteModeLegacy {
			return errNotLegacy
		}
		image = derefText(row.Image)
		if _, err := tx.NewRaw(`DELETE FROM post_tags WHERE post_id = ?`, id).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewRaw(`DELETE FROM posts_likes WHERE post_id = ?`, id).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewRaw(`DELETE FROM comments WHERE post_id = ?`, id).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewRaw(`DELETE FROM posts WHERE id = ?`, id).Exec(ctx)
		return err
	})
	if err != nil {
		s.legacyFailed(w, err)
		return
	}
	if image != "" {
		s.releaseCover(ctx, image)
	}
	http.Redirect(w, r, landingPath, http.StatusSeeOther)
}

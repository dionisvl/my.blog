package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"api-go/internal/article"
	"api-go/internal/media"
	"api-go/internal/model"
)

// Per-route body caps. A document is at most 256 KiB, so the editor route allows that plus the metadata fields.
const (
	maxSmallBodyBytes  = 4 << 10
	maxEditorBodyBytes = 300 << 10
)

const (
	msgMalformed = "Invalid form. Reload the page and try again."
	msgTooLarge  = "The submitted data is too large."
	msgRefused   = "Check the fields. Nothing was saved."
	msgInvalidJS = "The document is not valid JSON."
	msgKeepText  = "Not saved. Your text is still in the form."
)

// issueText maps validation codes to concise admin messages.
var issueText = map[string]string{
	article.CodeInvalidType:       "Invalid value type.",
	article.CodeUnknownField:      "Unknown field.",
	article.CodeMissingField:      "A required field is missing.",
	article.CodeEmptyValue:        "This field cannot be empty.",
	article.CodeTooLong:           "The value is too long.",
	article.CodeTooManyItems:      "Too many items.",
	article.CodeTooFewItems:       "Not enough items.",
	article.CodeInvalidEnum:       "Choose a value from the list.",
	article.CodeInvalidPattern:    "The value does not match the required format.",
	article.CodeInvalidDate:       "Invalid date.",
	article.CodeInvalidEncoding:   "Invalid text encoding.",
	article.CodeControlCharacters: "Control characters are not allowed.",
	article.CodeBadTemplate:       "Invalid label template.",
	article.CodeUnsupportedSchema: "Unsupported schema version.",
	article.CodeUnsupportedLocale: "Unsupported language.",
	article.CodeLocaleMismatch:    "The document language does not match this translation.",
	article.CodeUnknownBlockType:  "Unknown block type.",
	article.CodeDuplicateID:       "Duplicate ID.",
	article.CodeInvalidURL:        "Invalid URL.",
	article.CodeSchemeNotAllowed:  "This URL scheme is not allowed.",
	article.CodeHTMLNotSanitized:  "The HTML contains disallowed elements.",
	article.CodeBadReference:      "The referenced item does not exist.",
	article.CodeCellCountMismatch: "The row cell count does not match the column count.",
	article.CodeNoBlocks:          "The article has no blocks.",
	article.CodeDocumentTooLarge:  "The document is too large.",
	"invalid_json":                msgInvalidJS,
	article.CodeInvalidSlug:       "Slug must use lowercase Latin letters, digits and hyphens.",
	article.CodeSlugFromTitle:     "The title cannot produce a slug. Add Latin or Cyrillic letters.",
	article.CodeSlugTaken:         "This slug is already in use.",
	"author_missing":              "Choose an existing author.",
	"category_missing":            "Category not found.",
	"tag_missing":                 "One of the selected tags was not found.",
	"locale_invalid":              "Original language must be ru, en or unspecified.",
	"original_locale_taken":       "A translation in this language already exists.",
	"locale_has_translations":     "You cannot unset the original language while translations exist.",
	"invalid_title":               "Title must be between 1 and 255 characters.",
}

// editorLabels are the English strings the browser editor shows. They travel in the page config, so the
// script never contains hard-coded text.
var editorLabels = map[string]any{
	"unsaved": "You have unsaved changes", "saveFirst": "Save the draft first.",
	"leave": "You have unsaved changes. Leave this page?", "unreadable": "The document is not valid JSON. Correct it below.",
	"invalid": "Correct the block JSON before saving.", "noEditor": "The visual editor failed to load. HTML source is available.",
	"unsupportedMarkup": "The visual editor cannot preserve this markup. HTML source is shown instead.",
	"readOnly":          "Unsupported schema version. Blocks are read-only.",
	"htmlSource":        "HTML source", "visual": "Visual editor", "add": "Add", "up": "Move up", "down": "Move down", "remove": "Delete",
	"confirmRemove": "Delete this block?", "text": "Text", "heading": "Title", "question": "Question", "answer": "Answer",
	"items": "Items", "blockType": "Block type", "addQuestion": "Add question", "addSource": "Add source",
	"simpleBody": "Article body", "switchToBlocks": "Edit blocks", "json": "Block data (JSON)",
	"confirmCover": "Remove the article cover?",
	"fields":       editorFieldLabels,
	"types": map[string]string{
		"richText": "Text", "faq": "FAQ", "sources": "Sources", "cta": "Button",
		"sponsoredDisclosure": "Sponsorship disclosure", "comparisonTable": "Comparison table",
		"productCard": "Product card", "cardSelector": "Card selector", "customCode": "Custom code",
	},
}

// previewCopy is what the public page shows without SEO fields: the site name after the title, and the default
// description. These mirror frontend-astro/src/lib/i18n.ts and Layout.astro; change both together.
type previewCopy struct {
	Suffix      string `json:"suffix"`
	Description string `json:"description"`
	NoTitle     string `json:"noTitle"`
}

var previewByLocale = map[string]previewCopy{
	model.LocaleRU: {Suffix: "Web3 Блог", NoTitle: "Заголовок не задан",
		Description: "Следите за новостями Web3-разработки, советами по программной инженерии и лучшими практиками создания современных приложений."},
	model.LocaleEN: {Suffix: "Web3 Blog", NoTitle: "No title yet",
		Description: "Stay updated with the latest trends in Web3 development, software engineering tips, and best coding practices for modern applications."},
}

// snippetText is the search result a reader sees: the title and the description.
type snippetText struct {
	Title       string
	Description string
}

// editorFieldLabels name the fields of the block forms. The script shows them as they are.
var editorFieldLabels = map[string]string{
	"heading": "Title", "question": "Question", "answer": "Answer", "itemName": "Name", "itemURL": "Link",
	"publisher": "Publisher (optional)", "accessed": "Accessed YYYY-MM-DD (optional)",
	"sponsored": "Sponsored link", "sticky": "Sticky on small screens", "label": "Label", "url": "Link",
	"variant": "Button variant", "variantPrimary": "Primary", "variantGhost": "Secondary",
	"ctaTitle": "Title (optional)", "ctaText": "Text (optional)", "disclosure": "Disclosure text",
	"learnLabel": "Link label (optional)", "learnURL": "Link (optional)",
	"title": "Name", "badge": "Badge (optional)", "tag": "Tag (optional)", "summary": "Description",
	"bullets": "Items (one per line)", "rating": "Rating", "note": "Note (optional)",
	"mainCTA": "Primary button", "ratingNone": "No rating", "ratingGood": "Good", "ratingMixed": "Mixed",
	"ratingBad": "Bad", "ratingNeutral": "Neutral", "caption": "Table caption",
	"criteria": "Criteria column heading", "columns": "Columns", "colID": "Column ID",
	"colName": "Column name", "colSubtitle": "Subtitle (optional)", "rows": "Rows",
	"rowID": "Row ID", "rowLabel": "Criterion", "cells": "Column values",
	"cellValue": "Value", "cellRating": "Cell rating", "addColumn": "Add column", "addRow": "Add row",
	"groupLabel": "Group label", "targetBlock": "Target block ID",
	"defaultOption": "Default option ID", "options": "Options", "optionID": "Option ID",
	"optionLabel": "Option name", "optionColumn": "Table column ID", "addOption": "Add option",
	"labels":        "Labels (templates: {name} is the selected option, {cta} is the button label)",
	"selectedTable": "Selected table label", "stickyCaption": "Sticky panel caption", "ctaAria": "Button accessible label",
	"mobileHint": "Mobile hint", "html": "HTML", "css": "CSS", "js": "JavaScript",
	"codeNote": "Code is stored as text and never executed in the admin.", "unknownNote": "Unknown block fields are preserved unchanged.",
	"missingCell": "This column has no cell. Saving will be rejected.",
	"id":          "ID", "toolbar": "Formatting", "fmtBold": "Bold", "fmtItalic": "Italic",
	"fmtH2": "Heading H2", "fmtH3": "Heading H3", "fmtBullet": "Bullet list",
	"fmtOrdered": "Numbered list", "fmtLink": "Link",
	"linkPrompt":  "Link URL (https:// or /path). Leave empty to remove the link.",
	"linkInvalid": "The URL must start with https://, http:// or a single /.",
}

var errNotModular = errors.New("admin: not a modular article")

// newArticleData is the page model of the create form.
type newArticleData struct {
	Title         string
	CSRF          string
	PrimaryLocale string
	WorkingTitle  string
	Issues        []article.Issue
	Message       string
}

// editorData is the page model of one locale editor.
type editorData struct {
	Title                     string
	CSRF                      string
	ID                        int64
	Slug                      string
	Locale                    string
	LocaleLabel               string
	Exists                    bool
	Published                 bool
	Editable                  bool
	FTitle                    string
	FSummary                  string
	FMetaTitle                string
	FMetaDesc                 string
	FDocument                 string
	Warnings                  []string
	Issues                    []article.Issue
	Message                   string
	Dirty                     bool // a refused save reloads with its text, which is not stored yet
	Cover                     string
	CoverURL                  string
	Legacy                    bool // a classified legacy post's translation: the original is edited in the legacy form
	SlugEdit                  bool // the slug is unlocked for editing
	Authors, Categories, Tags []option
	Featured                  bool
}

// editorForm is what the browser posted, kept so a refused save shows the same text again.
type editorForm struct {
	Title, Summary, MetaTitle, MetaDescription, Document string
}

// editorConfig is read by article-editor.js. Doc is null when the stored document is not readable JSON.
type editorConfig struct {
	Locale   string          `json:"locale"`
	Editable bool            `json:"editable"`
	Dirty    bool            `json:"dirty"`
	Doc      json.RawMessage `json:"doc"`
	Labels   map[string]any  `json:"labels"`
	Preview  previewCopy     `json:"preview"`
}

func (s *Server) articleNew(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, http.StatusOK, "article_new.html", newArticleData{
		Title: "New article", CSRF: s.csrfToken(r.Context()), PrimaryLocale: model.LocaleRU,
	})
}

func (s *Server) articleCreate(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	ctx := r.Context()
	// The slug is never typed: the service generates it from the working title.
	in := article.AnchorInput{
		PrimaryLocale: r.PostForm.Get("primary_locale"),
		WorkingTitle:  r.PostForm.Get("title"),
		AuthorID:      int64(s.sessions.GetInt(ctx, sessionUserKey)),
	}
	form := newArticleData{Title: "New article", CSRF: s.csrfToken(ctx),
		PrimaryLocale: in.PrimaryLocale, WorkingTitle: in.WorkingTitle}

	if !s.csrfOK(r) {
		form.Message = msgCSRF
		s.renderPage(w, http.StatusForbidden, "article_new.html", form)
		return
	}
	id, err := s.articles.CreateAnchor(ctx, in)
	if err != nil {
		status, issues, msg := s.failure(err)
		form.Issues, form.Message = issues, msg
		s.renderPage(w, status, "article_new.html", form)
		return
	}
	http.Redirect(w, r, articlePath(id, in.PrimaryLocale), http.StatusSeeOther)
}

func (s *Server) articleEdit(w http.ResponseWriter, r *http.Request) {
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := s.loadEditor(r.Context(), id, locale)
	if err != nil {
		s.editorError(w, err)
		return
	}
	data.SlugEdit = r.URL.Query().Get("slug") == "edit"
	switch {
	case r.URL.Query().Get("metadata") == "1":
		data.Message = "Shared fields saved."
	case r.URL.Query().Get("renamed") == "1":
		data.Message = "Slug saved."
	case r.URL.Query().Get("saved") == "1":
		data.Message = "Saved."
	case r.URL.Query().Get("published") == "1":
		data.Message = "Published."
	case r.URL.Query().Get("withdrawn") == "1":
		data.Message = "Withdrawn."
	case r.URL.Query().Get("cover") == "saved":
		data.Message = "Cover saved."
	case r.URL.Query().Get("cover") == "removed":
		data.Message = "Cover removed."
	}
	s.renderPage(w, http.StatusOK, "article_edit.html", data)
}

func (s *Server) articleSave(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	ctx := r.Context()
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	posted := editorForm{
		Title:           r.PostForm.Get("title"),
		Summary:         r.PostForm.Get("summary"),
		MetaTitle:       r.PostForm.Get("meta_title"),
		MetaDescription: r.PostForm.Get("meta_description"),
		Document:        r.PostForm.Get("document"),
	}
	if !s.csrfOK(r) {
		s.saveFailure(ctx, w, id, locale, http.StatusForbidden, &posted, nil, msgCSRF)
		return
	}

	doc, err := article.Parse([]byte(posted.Document))
	if err != nil {
		issues := []article.Issue{{Path: "/document", Code: "invalid_json", Message: msgInvalidJS}}
		s.saveFailure(ctx, w, id, locale, http.StatusUnprocessableEntity, &posted, issues, msgKeepText)
		return
	}

	actor := int64(s.sessions.GetInt(ctx, sessionUserKey))
	draft := article.LocaleDraft{
		Title:           posted.Title,
		Summary:         posted.Summary,
		MetaTitle:       optionalText(posted.MetaTitle),
		MetaDescription: optionalText(posted.MetaDescription),
		Document:        doc,
	}
	if err := s.articles.SaveDraft(ctx, id, locale, draft, &actor); err != nil {
		status, issues, msg := s.failure(err)
		s.saveFailure(ctx, w, id, locale, status, &posted, issues, msg)
		return
	}
	s.announceArticle(ctx, id, locale, false)
	http.Redirect(w, r, articlePath(id, locale)+"?saved=1", http.StatusSeeOther)
}

// articleSlug renames a modular anchor under its row lock. It is a form of its own, so the unsaved text of the editor
// is not sent with it.
func (s *Server) articleSlug(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	if !s.csrfOK(r) {
		s.saveFailure(ctx, w, id, locale, http.StatusForbidden, nil, nil, msgCSRF)
		return
	}
	if err := s.articles.ChangeAnchorSlug(ctx, id, r.PostForm.Get("slug")); err != nil {
		status, issues, msg := s.failure(err)
		s.saveFailure(ctx, w, id, locale, status, nil, issues, msg)
		return
	}
	s.announceArticle(ctx, id, model.LocaleRU, false)
	s.announceArticle(ctx, id, model.LocaleEN, false)
	http.Redirect(w, r, articlePath(id, locale)+"?renamed=1", http.StatusSeeOther)
}

func (s *Server) articlePublish(w http.ResponseWriter, r *http.Request) {
	s.transition(w, r, true)
}

func (s *Server) articleWithdraw(w http.ResponseWriter, r *http.Request) {
	s.transition(w, r, false)
}

// transition publishes or withdraws one locale. It only ever acts on the stored content, never on text in the form.
func (s *Server) transition(w http.ResponseWriter, r *http.Request, publish bool) {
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

	var err error
	flag := "withdrawn"
	if publish {
		flag = "published"
		err = s.articles.Publish(ctx, id, locale)
	} else {
		err = s.articles.Unpublish(ctx, id, locale)
	}
	if err != nil {
		status, issues, msg := s.failure(err)
		s.saveFailure(ctx, w, id, locale, status, nil, issues, msg)
		return
	}
	s.announceArticle(ctx, id, locale, !publish)
	http.Redirect(w, r, articlePath(id, locale)+"?"+flag+"=1", http.StatusSeeOther)
}

// loadEditor builds the editor page of one locale from stored state. A locale that was never saved starts with
// one empty richText block.
func (s *Server) loadEditor(ctx context.Context, id int64, locale string) (editorData, error) {
	var post struct {
		Slug     string  `bun:"slug"`
		Route    string  `bun:"route_mode"`
		Image    *string `bun:"image"`
		Original *string `bun:"original_locale"`
	}
	err := s.db.NewRaw(`SELECT slug, route_mode, image, original_locale FROM posts WHERE id = ?`, id).Scan(ctx, &post)
	if errors.Is(err, sql.ErrNoRows) {
		return editorData{}, article.ErrNotFound
	}
	if err != nil {
		return editorData{}, err
	}
	legacy := post.Route == model.RouteModeLegacy
	// Only a classified legacy post has a translation, and only in the other language. Its original is edited in the
	// legacy form, and an unclassified legacy post has no translation to edit.
	if post.Route != model.RouteModeNeutral && (!legacy || post.Original == nil || *post.Original == locale) {
		return editorData{}, errNotModular
	}

	data := editorData{
		Title: post.Slug, CSRF: s.csrfToken(ctx), ID: id, Slug: post.Slug, Locale: locale,
		LocaleLabel: localeLabel(locale), Editable: true,
		FDocument: emptyDocument(locale),
		Legacy:    legacy,
	}
	if !legacy {
		data.Cover = derefText(post.Image)
		if err := s.loadArticleMetadata(ctx, &data); err != nil {
			return editorData{}, err
		}
	}
	if data.Cover != "" {
		data.CoverURL = s.media.URL(media.TargetPost.Key(data.Cover))
	}
	view, err := s.articles.ReadLocale(ctx, id, locale)
	switch {
	case errors.Is(err, article.ErrNotFound):
	case err != nil:
		return editorData{}, err
	default:
		data.Exists, data.Published = true, view.Published
		data.Editable = view.SchemaVersion == article.SchemaVersion
		data.FTitle, data.FSummary = view.Draft.Title, view.Draft.Summary
		data.FMetaTitle, data.FMetaDesc = derefText(view.Draft.MetaTitle), derefText(view.Draft.MetaDescription)
		encoded, err := article.Encode(view.Draft.Document)
		if err != nil {
			return editorData{}, err
		}
		data.FDocument = string(encoded)
	}
	if data.Warnings, err = s.articles.VerificationWarnings(ctx, id); err != nil {
		return editorData{}, err
	}
	return data, nil
}

// saveFailure re-renders the editor. A refused save passes its posted form, so the text the author typed stays
// on the page; a nil form shows the stored state.
func (s *Server) saveFailure(ctx context.Context, w http.ResponseWriter, id int64, locale string, status int,
	posted *editorForm, issues []article.Issue, msg string) {
	data, err := s.loadEditor(ctx, id, locale)
	if err != nil {
		s.editorError(w, err)
		return
	}
	if posted != nil {
		data.FTitle, data.FSummary = posted.Title, posted.Summary
		data.FMetaTitle, data.FMetaDesc = posted.MetaTitle, posted.MetaDescription
		data.FDocument = posted.Document
		data.Dirty = true
	}
	data.Issues, data.Message = issues, msg
	s.renderPage(w, status, "article_edit.html", data)
}

func (s *Server) editorError(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) || errors.Is(err, errNotModular) {
		http.Error(w, "Article not found.", http.StatusNotFound)
		return
	}
	s.log.Error("article editor failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

// failure maps a service error to an HTTP status, Russian text, and the issues to show. Raw error text is logged
// only as its kind, never sent to the browser.
func (s *Server) failure(err error) (int, []article.Issue, string) {
	var ve *article.ValidationError
	var ce *article.ConflictError
	var se *article.StateError
	switch {
	case errors.As(err, &ve):
		return http.StatusUnprocessableEntity, localizeIssues(ve.Issues), msgRefused
	case errors.As(err, &ce) && ce.Code == article.CodeSlugTaken:
		return http.StatusConflict, nil, "This slug is already in use."
	case errors.As(err, &ce):
		return http.StatusConflict, nil, "Several articles share this slug."
	case errors.As(err, &se):
		return http.StatusConflict, nil, "This action is not available right now."
	case errors.Is(err, article.ErrNotFound):
		return http.StatusNotFound, nil, "Article not found."
	}
	s.log.Error("article write failed", slog.String("kind", "internal"))
	return http.StatusInternalServerError, nil, msgInternal
}

// localizeIssues replaces each service message with its Russian text. An unknown code gets a generic line.
func localizeIssues(in []article.Issue) []article.Issue {
	out := make([]article.Issue, len(in))
	for i, is := range in {
		text, ok := issueText[is.Code]
		if !ok && is.Message != "" {
			out[i] = is // a message the caller already wrote in Russian
			continue
		}
		if !ok {
			text = "The value did not pass validation."
		}
		is.Message = text
		out[i] = is
	}
	return out
}

// Snippet is the search preview of the values in the form, with the public page's fallbacks: the SEO title, else the
// article title, then the site name; the SEO description, else the summary, else the default. The result is trimmed
// like the public description. The template escapes it; nothing here is HTML.
func (d editorData) Snippet() snippetText {
	cp := previewByLocale[d.Locale]
	base := d.FMetaTitle
	if base == "" {
		base = d.FTitle
	}
	title := cp.NoTitle
	if base != "" {
		title = base + " - " + cp.Suffix
	}
	desc := d.FMetaDesc
	if desc == "" {
		desc = d.FSummary
	}
	desc = strings.TrimSpace(desc)
	if desc == "" {
		desc = cp.Description
	}
	return snippetText{Title: title, Description: desc}
}

// ConfigJSON is the page config the template embeds for article-editor.js. encoding/json escapes <, > and &, so
// the value cannot close the script tag. Templates call it as a method, so no type switch is needed.
func (d editorData) ConfigJSON() template.JS {
	cfg := editorConfig{Locale: d.Locale, Editable: d.Editable, Dirty: d.Dirty, Labels: editorLabels,
		Preview: previewByLocale[d.Locale]}
	if json.Valid([]byte(d.FDocument)) {
		cfg.Doc = json.RawMessage(d.FDocument)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return template.JS("{}")
	}
	return template.JS(raw) //nolint:gosec // json.Marshal output with escaped <, > and &
}

// readForm parses the posted form before any field is read. A malformed or oversize body is refused with 400 or
// 413, even when it starts with a valid CSRF token. The caller stops when it returns false.
func readForm(w http.ResponseWriter, r *http.Request) bool {
	err := r.ParseForm()
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, msgTooLarge, http.StatusRequestEntityTooLarge)
	} else {
		http.Error(w, msgMalformed, http.StatusBadRequest)
	}
	return false
}

// csrfOK reports whether the parsed form carries the session's CSRF token. Call readForm first.
func (s *Server) csrfOK(r *http.Request) bool {
	return s.csrfValid(r.Context(), r.PostForm.Get("csrf_token"))
}

func editorParams(r *http.Request) (int64, string, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	locale := chi.URLParam(r, "locale")
	return id, locale, err == nil && model.IsSupportedLocale(locale)
}

func articlePath(id int64, locale string) string {
	return "/admin/articles/" + strconv.FormatInt(id, 10) + "/" + locale
}

func localeLabel(locale string) string {
	if locale == model.LocaleEN {
		return "EN"
	}
	return "RU"
}

// emptyDocument is the document of a locale that was never saved: one empty richText block.
func emptyDocument(locale string) string {
	return `{"schema_version":1,"locale":"` + locale + `","blocks":[{"id":"body","type":"richText","props":{"html":""}}]}`
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefText(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

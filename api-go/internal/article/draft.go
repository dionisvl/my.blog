package article

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"api-go/internal/model"
)

// Limits of the card and SEO fields (ArticleContract::MAX_*).
const (
	maxTitleChars           = 255
	maxSummaryChars         = 2000
	maxMetaTitleChars       = 255
	maxMetaDescriptionChars = 500
)

// slugRe is ArticleContract::SLUG_PATTERN.
var slugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Conflict codes returned in ConflictError.Code.
const (
	CodeSlugTaken     = "slug_taken"
	CodeSlugAmbiguous = "slug_ambiguous"
)

// ErrNotFound is returned when the anchor post or the requested locale row does not exist.
var ErrNotFound = errors.New("article: not found")

// ValidationError refuses a write. Nothing was stored; the transaction was rolled back.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("article: %d validation issue(s)", len(e.Issues))
}

// StateError refuses a transition that the current state does not allow.
type StateError struct {
	Message string
}

func (e *StateError) Error() string { return "article: " + e.Message }

// ConflictError refuses a slug that is taken or ambiguous.
type ConflictError struct {
	Code    string
	Message string
}

func (e *ConflictError) Error() string { return "article: " + e.Message }

// LocaleDraft is the editable content of one locale: card and SEO metadata plus the block document.
// Document keeps every field of the request, so unknown fields reach Validate and are refused there.
type LocaleDraft struct {
	Title           string
	Summary         string
	MetaTitle       *string
	MetaDescription *string
	Document        Document
}

var draftKeys = []string{"title", "summary", "meta_title", "meta_description", "document"}

// DecodeDraft reads an edit request body. Unknown top-level fields are refused with unknown_field, never
// dropped. A body that is not valid JSON is returned as a parse error (see Parse), not as an issue.
func DecodeDraft(body []byte) (LocaleDraft, error) {
	doc, err := Parse(body)
	if err != nil {
		return LocaleDraft{}, err
	}

	var issues []Issue
	for _, k := range sortedKeys(doc) {
		if !slices.Contains(draftKeys, k) {
			issues = append(issues, Issue{Path: "/" + k, Code: CodeUnknownField, Message: "Unknown request property."})
		}
	}

	var d LocaleDraft
	d.Title, issues = requiredString(doc, "title", issues)
	d.Summary, issues = requiredString(doc, "summary", issues)
	d.MetaTitle, issues = optionalString(doc, "meta_title", issues)
	d.MetaDescription, issues = optionalString(doc, "meta_description", issues)

	document, ok := objectItem(doc["document"])
	switch {
	case !ok && doc["document"] == nil:
		issues = append(issues, Issue{Path: "/document", Code: CodeMissingField, Message: "document is required."})
	case !ok:
		issues = append(issues, Issue{Path: "/document", Code: CodeInvalidType, Message: "document must be an object."})
	default:
		d.Document = document
	}

	if len(issues) > 0 {
		return LocaleDraft{}, &ValidationError{Issues: issues}
	}
	return d, nil
}

func requiredString(doc map[string]any, key string, issues []Issue) (string, []Issue) {
	raw, ok := doc[key]
	switch s, isStr := raw.(string); {
	case !ok:
		return "", append(issues, Issue{Path: "/" + key, Code: CodeMissingField, Message: key + " is required."})
	case !isStr:
		return "", append(issues, Issue{Path: "/" + key, Code: CodeInvalidType, Message: key + " must be a string."})
	default:
		return s, issues
	}
}

func optionalString(doc map[string]any, key string, issues []Issue) (*string, []Issue) {
	switch raw := doc[key].(type) {
	case nil:
		return nil, issues
	case string:
		return &raw, issues
	default:
		return nil, append(issues, Issue{Path: "/" + key, Code: CodeInvalidType, Message: key + " must be a string or null."})
	}
}

// metadataIssues checks the card and SEO fields. Empty title and summary are refused only when publishing.
func metadataIssues(title, summary string, metaTitle, metaDescription *string, forPublication bool) []Issue {
	type field struct {
		path     string
		value    *string
		max      int
		required bool
	}
	fields := []field{
		{"/title", &title, maxTitleChars, true},
		{"/summary", &summary, maxSummaryChars, true},
		{"/meta_title", metaTitle, maxMetaTitleChars, false},
		{"/meta_description", metaDescription, maxMetaDescriptionChars, false},
	}

	var issues []Issue
	for _, f := range fields {
		switch {
		case f.value == nil:
		case hasControl(*f.value):
			issues = append(issues, Issue{Path: f.path, Code: CodeControlCharacters, Message: "Control characters are not allowed."})
		case utf8.RuneCountInString(*f.value) > f.max:
			issues = append(issues, Issue{Path: f.path, Code: CodeTooLong, Message: fmt.Sprintf("At most %d characters are allowed.", f.max)})
		case forPublication && f.required && strings.TrimSpace(*f.value) == "":
			issues = append(issues, Issue{Path: f.path, Code: CodeEmptyValue, Message: "Must not be empty."})
		}
	}
	return issues
}

// checkLocale applies the rules of ArticlePublisher::assertModular to an anchor.
func checkLocale(a anchorRow, locale string) error {
	if !model.IsSupportedLocale(locale) {
		return &ValidationError{Issues: []Issue{{Path: "/locale", Code: CodeUnsupportedLocale, Message: "locale must be one of: ru, en."}}}
	}
	if !a.modular() && (a.Original == nil || *a.Original == locale) {
		return &StateError{Message: "Legacy posts need a classified original locale and can only add a different translation."}
	}
	return nil
}

// checkStoredSchema refuses to publish or overwrite a stored locale whose schema version this code does not
// know, so a newer row is never published or silently downgraded.
func checkStoredSchema(row localeRow, found bool) error {
	if !found || row.SchemaVersion == SchemaVersion {
		return nil
	}
	return &ValidationError{Issues: []Issue{{Path: "/schema_version", Code: CodeUnsupportedSchema,
		Message: fmt.Sprintf("Stored schema_version %d is not supported; only %d can be written.", row.SchemaVersion, SchemaVersion)}}}
}

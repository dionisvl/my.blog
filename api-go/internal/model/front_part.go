package model

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Component allowlist and public projection of front parts. Keys must match frontend-astro/src/lib/frontparts.ts.
const (
	FrontPartTitleMax    = 120
	FrontPartTextMax     = 500
	FrontPartPositionMax = 999
)

// frontPartComponents is the allowlist: key to the English label the admin shows. Nothing else is ever rendered.
var frontPartComponents = map[string]string{
	"local.notice": "Site notice",
}

// IsFrontPartComponent reports whether a key is an allowlisted component.
func IsFrontPartComponent(key string) bool {
	_, ok := frontPartComponents[key]
	return ok
}

// FrontPartComponentLabel is the label of a component, or the empty string for an unknown key.
func FrontPartComponentLabel(key string) string {
	return frontPartComponents[key]
}

// FrontPartComponentKeys lists the allowlisted keys in sorted order.
func FrontPartComponentKeys() []string {
	keys := make([]string, 0, len(frontPartComponents))
	for k := range frontPartComponents {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// FrontPartFieldsValid checks the two text fields a component uses: a title and a short text, both non-blank and within
// the limits.
func FrontPartFieldsValid(title, text string) bool {
	return validText(title, FrontPartTitleMax) && validText(text, FrontPartTextMax)
}

func validText(s string, max int) bool {
	s = strings.TrimSpace(s)
	return s != "" && utf8.RuneCountInString(s) <= max
}

// FrontPartRow is what the public query reads from an enabled row. It has only the fields a component can show.
type FrontPartRow struct {
	Component string `bun:"component_key"`
	Title     string `bun:"title"`
	Text      string `bun:"preview_text"`
}

// FrontPartComponent is the public projection of one row: typed fields only, no id, slug, status, URL or legacy text.
type FrontPartComponent struct {
	Component string `json:"component"`
	Title     string `json:"title"`
	Text      string `json:"text"`
}

// ProjectFrontParts keeps displayable rows in the given order: allowlisted, valid, and the first per component.
func ProjectFrontParts(rows []FrontPartRow) []FrontPartComponent {
	out := make([]FrontPartComponent, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if !IsFrontPartComponent(row.Component) || seen[row.Component] || !FrontPartFieldsValid(row.Title, row.Text) {
			continue
		}
		seen[row.Component] = true
		out = append(out, FrontPartComponent{
			Component: row.Component,
			Title:     strings.TrimSpace(row.Title),
			Text:      strings.TrimSpace(row.Text),
		})
	}
	return out
}

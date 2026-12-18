package admin

import (
	"sort"
	"strings"

	"api-go/internal/model"
)

type languageOption struct{ Code, Name string }

// Content languages currently supported by the publisher, not the admin's UI language.
var contentLanguages = []languageOption{{model.LocaleRU, "Russian"}, {model.LocaleEN, "English"}}

type translationCell struct {
	Locale, Code, State, Label, URL, EditURL string
}

func languageOptions(rows []articleRow) []languageOption {
	out := append([]languageOption(nil), contentLanguages...)
	seen := map[string]bool{}
	for _, l := range out {
		seen[l.Code] = true
	}
	var extra []string
	for _, row := range rows {
		for _, l := range row.Translations {
			if !seen[l.Locale] {
				seen[l.Locale] = true
				extra = append(extra, l.Locale)
			}
		}
	}
	sort.Strings(extra)
	for _, code := range extra {
		out = append(out, languageOption{code, strings.ToUpper(code)})
	}
	return out
}

func (p page) Languages() []languageOption           { return languageOptions(p.Rows) }
func (p newArticleData) Languages() []languageOption { return contentLanguages }
func (p editorData) Languages() []languageOption     { return contentLanguages }

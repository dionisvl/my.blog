package article

import "strings"

// searchSkipped are object keys that never carry reader-visible text.
var searchSkipped = setOf(
	"css", "js", "id", "type", "url", "learnMoreUrl", "variant", "rating", "sponsored", "sticky",
	"columnId", "targetBlockId", "defaultOptionId", "schema_version", "locale", "verified_at", "accessed_at",
)

// searchHTMLKeys hold markup, which is flattened to text before it is indexed.
var searchHTMLKeys = setOf("html", "answerHtml")

// SearchText flattens the reader-visible text of a document into one string for search: block labels and
// prose, rich text and FAQ answers as plain text. Ids, enums, URLs and custom code are skipped. Object keys
// are visited in sorted order, arrays in order, so the result is deterministic. Whitespace is collapsed to
// single spaces and the result is bounded to MaxSearchChars runes.
func SearchText(doc Document) string {
	if doc == nil {
		return ""
	}
	var parts []string
	collectText(doc["blocks"], &parts)

	text := phpTrim(collapseSpaces(strings.Join(parts, " ")))
	if runes := []rune(text); len(runes) > MaxSearchChars {
		text = string(runes[:MaxSearchChars])
	}
	return text
}

func collectText(v any, parts *[]string) {
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			collectItem("", item, parts)
		}
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if searchSkipped[k] {
				continue
			}
			collectItem(k, x[k], parts)
		}
	}
}

func collectItem(key string, v any, parts *[]string) {
	if s, ok := v.(string); ok {
		if searchHTMLKeys[key] {
			s = htmlToText(s)
		}
		*parts = append(*parts, s)
		return
	}
	collectText(v, parts)
}

// collapseSpaces replaces each run of ASCII whitespace (the set PCRE's \s matches without UCP) with one space.
func collapseSpaces(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\v' || r == '\f' || r == '\r' {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

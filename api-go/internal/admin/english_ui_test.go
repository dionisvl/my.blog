package admin

import (
	"api-go/internal/model"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdminEnglishDarkUI(t *testing.T) {
	c, _, _ := editorSession(t)
	createArticle(t, c, "Example article")
	for _, path := range []string{"/admin/", "/admin/users", "/admin/articles/new", "/admin/login"} {
		r := c.send(http.MethodGet, path, nil, nil)
		require.Equal(t, http.StatusOK, r.Code, path)
		require.Contains(t, r.Body.String(), `<html lang="en" class="dark">`, path)
		require.NotContains(t, r.Body.String(), "Админка", path)
	}
	list := c.send(http.MethodGet, "/admin/", nil, nil).Body.String()
	require.Contains(t, list, "<th>Translations</th>")
	require.NotContains(t, list, "<th>RU</th>")
	require.NotContains(t, list, "<th>EN</th>")
	require.Contains(t, list, "No translations yet")
}
func TestTranslationRowsAcceptAdditionalLanguages(t *testing.T) {
	rows := buildRows([]*articleRecord{{id: 1, title: "Example", slug: "example", route: model.RouteModeNeutral, locales: map[string]localeRecord{
		"ru": {published: true}, "en": {published: false}, "de": {published: true},
	}}})
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Translations, 3)
	codes := map[string]bool{}
	for _, entry := range rows[0].Translations {
		codes[entry.Locale] = true
	}
	require.True(t, codes["de"])
	opts := languageOptions(rows)
	require.Len(t, opts, 3)
	require.Equal(t, "de", opts[2].Code)
}

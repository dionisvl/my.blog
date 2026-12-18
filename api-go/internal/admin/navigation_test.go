package admin

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOatAdminShell(t *testing.T) {
	_, c, _ := usersSession(t)
	for _, path := range []string{"/admin/", "/admin/users", "/admin/users/new", "/admin/articles/new"} {
		r := c.send(http.MethodGet, path, nil, nil)
		require.Equal(t, http.StatusOK, r.Code, path)
		html := r.Body.String()
		require.Contains(t, html, `data-sidebar-layout`, path)
		require.Contains(t, html, `<aside data-sidebar`, path)
		require.Contains(t, html, `aria-controls="admin-navigation"`, path)
		require.NotContains(t, html, `class="topbar"`, path)
		for _, link := range []string{"/admin/portfolios", "/admin/documents", "/admin/frontparts", "/admin/users"} {
			require.Contains(t, html, `href="`+link+`"`, path)
		}
	}
	list := c.send(http.MethodGet, "/admin/users", nil, nil)
	require.Contains(t, list.Body.String(), `href="/admin/users/new"`)
	login := c.send(http.MethodGet, "/admin/login", nil, nil)
	require.NotContains(t, login.Body.String(), `<aside data-sidebar`)
	require.Contains(t, login.Body.String(), `/admin/assets/vendor/oat.min.css`)
	for _, name := range []string{"oat.min.css", "oat.min.js", "oat.LICENSE"} {
		r := c.send(http.MethodGet, "/admin/assets/vendor/"+name, nil, nil)
		require.Equal(t, http.StatusOK, r.Code, name)
		require.NotEmpty(t, r.Body.String(), name)
	}
}

package admin

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// embedded holds the page templates and static assets. assets/vendor exists only after `npm run build`.
//
//go:embed templates assets
var embedded embed.FS

var assetFS = mustSub(embedded, "assets")

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err) // a compile-time embedded directory cannot be invalid
	}
	return sub
}

// parsePages builds one template set per page: the shared layout plus the page's blocks.
func parsePages() (map[string]*template.Template, error) {
	pages := map[string]*template.Template{}
	for _, name := range []string{"login.html", "landing.html", "article_new.html", "article_edit.html", "article_delete.html", "post_form.html", "post_delete.html", "users.html", "user_form.html", "user_delete.html",
		"taxonomy_list.html", "taxonomy_form.html", "taxonomy_delete.html",
		"comments_list.html", "comment_view.html", "comment_delete.html",
		"portfolio_list.html", "portfolio_form.html", "portfolio_delete.html",
		"legal_list.html", "legal_form.html", "legal_delete.html",
		"frontpart_list.html", "frontpart_form.html", "frontpart_preview.html", "frontpart_delete.html"} {
		t, err := template.ParseFS(embedded, "templates/layout.html", "templates/"+name)
		if err != nil {
			return nil, err
		}
		pages[name] = t
	}
	return pages, nil
}

// serveAsset serves regular files under assets/ only. Directories and invalid paths are 404.
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "*")
	if name == "" || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(assetFS, name)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	http.ServeFileFS(w, r, assetFS, name)
}

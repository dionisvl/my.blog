package handler

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"api-go/internal/model"
	"api-go/internal/repository"
)

const (
	contentTypeText = "text/plain; charset=utf-8"
	contentTypeXML  = "application/xml; charset=utf-8"
)

// trainingBots collect pages for model training. AI search bots (OAI-SearchBot, Claude-SearchBot, PerplexityBot) are
// separate agents and stay allowed, so assistants can still find and cite the site.
var trainingBots = []string{"GPTBot", "ClaudeBot", "CCBot", "Bytespider", "meta-externalagent"}

// SEOHandler generates robots.txt and the sitemap from the database and serves the site's own llms.txt, which is
// deployment content kept outside the repository in seoDir.
type SEOHandler struct {
	seoDir      string
	host        string
	indexNowKey string
	logger      *slog.Logger
	sitemap     repository.SitemapRepository
}

func NewSEOHandler(seoDir, host, indexNowKey string, logger *slog.Logger, sitemap repository.SitemapRepository) *SEOHandler {
	return &SEOHandler{seoDir: seoDir, host: host, indexNowKey: indexNowKey, logger: logger, sitemap: sitemap}
}

// baseURL is the www mirror for a www request (it is self-referencing) and the main host for any other.
func (h *SEOHandler) baseURL(r *http.Request) string {
	if strings.EqualFold(strings.TrimSuffix(r.Host, "."), "www."+h.host) {
		return "https://www." + h.host
	}
	return "https://" + h.host
}

func (h *SEOHandler) Robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", contentTypeText)
	_, _ = fmt.Fprintf(w, "User-agent: *\nDisallow: /admin/\n\nUser-agent: %s\nDisallow: /\n\nSitemap: %s/sitemap.xml\n",
		strings.Join(trainingBots, "\nUser-agent: "), h.baseURL(r))
}

// IndexNowKey serves the public key search engines fetch to confirm that a change notice came from this site.
func (h *SEOHandler) IndexNowKey(w http.ResponseWriter, r *http.Request) {
	if h.indexNowKey == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentTypeText)
	_, _ = fmt.Fprint(w, h.indexNowKey)
}

func (h *SEOHandler) LLMs(w http.ResponseWriter, r *http.Request) {
	path := filepath.Join(h.seoDir, "llms.txt")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			http.NotFound(w, r)
			return
		}
		h.logger.Error("llms.txt read failed", slog.String("path", path), slog.String("error", err.Error()))
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if base := h.baseURL(r); base != "https://"+h.host {
		data = bytes.ReplaceAll(data, []byte("https://"+h.host), []byte(base))
	}
	w.Header().Set("Content-Type", contentTypeText)
	_, _ = w.Write(data)
}

func (h *SEOHandler) Sitemap(w http.ResponseWriter, r *http.Request) {
	pages, err := h.sitemap.FindSitemap(r.Context())
	if err != nil {
		h.logger.Error("sitemap query failed", slog.String("error", err.Error()))
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentTypeXML)
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(buildSitemap(h.baseURL(r), pages))
}

func buildSitemap(base string, s *model.Sitemap) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	page := func(path string, lastmod *time.Time, alternates string) {
		fmt.Fprintf(&b, "  <url><loc>%s</loc>", escapeXML(base+path))
		if lastmod != nil && !lastmod.IsZero() {
			fmt.Fprintf(&b, "<lastmod>%s</lastmod>", lastmod.UTC().Format(time.RFC3339))
		}
		b.WriteString(alternates)
		b.WriteString("</url>\n")
	}

	page("/", nil, "")
	page("/contacts", nil, "")
	for _, slug := range s.Categories {
		page("/category/"+url.PathEscape(slug), nil, "")
	}
	for _, slug := range s.Tags {
		page("/tag/"+url.PathEscape(slug), nil, "")
	}
	for _, post := range s.LegacyPosts {
		page("/post/"+url.PathEscape(post.Slug), post.UpdatedAt, "")
	}

	// Modular articles: one entry per published locale, each linking all published siblings.
	updated := make(map[string]map[string]time.Time)
	var slugs []string
	for _, item := range s.Articles {
		if item.Slug == "" || !model.IsSupportedLocale(item.Locale) || item.PublishedAt.IsZero() {
			continue
		}
		if updated[item.Slug] == nil {
			updated[item.Slug] = make(map[string]time.Time)
			slugs = append(slugs, item.Slug)
		}
		updated[item.Slug][item.Locale] = item.UpdatedAt
	}
	for _, slug := range slugs {
		var locales []string
		for _, locale := range []string{model.LocaleRU, model.LocaleEN} {
			if _, ok := updated[slug][locale]; ok {
				locales = append(locales, locale)
			}
		}
		articlePath := func(locale string) string { return "/" + locale + "/post/" + url.PathEscape(slug) }
		var alternates strings.Builder
		for _, locale := range locales {
			fmt.Fprintf(&alternates, `<xhtml:link rel="alternate" hreflang="%s" href="%s"/>`, locale, html.EscapeString(base+articlePath(locale)))
		}
		if len(locales) == 2 {
			fmt.Fprintf(&alternates, `<xhtml:link rel="alternate" hreflang="x-default" href="%s"/>`, html.EscapeString(base+articlePath(model.LocaleEN)))
		}
		for _, locale := range locales {
			updatedAt := updated[slug][locale]
			page(articlePath(locale), &updatedAt, alternates.String())
		}
	}
	b.WriteString("</urlset>\n")
	return b.Bytes()
}

func escapeXML(value string) string {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(value))
	return escaped.String()
}

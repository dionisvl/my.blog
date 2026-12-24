// Package admin serves the administrator sign-in and the protected article list at /admin/.
package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"

	"api-go/internal/article"
	"api-go/internal/indexnow"
	"api-go/internal/media"
)

const (
	sessionUserKey       = "user_id"
	sessionCredentialKey = "credential"
	sessionCSRFKey       = "csrf_token"
	sessionLifetime      = 8 * time.Hour
	maxAuthBodyBytes     = 4 << 10
	maxConcurrentAuth    = 4
	loginPath            = "/admin/login"
	landingPath          = "/admin/"
	httpsScheme          = "https://"
	contentSecurity      = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
		"connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
)

const (
	titleLogin = "Admin sign in"
	titleAdmin = "Admin"

	msgInvalid   = "Invalid email or password."
	msgThrottled = "Too many sign-in attempts. Try again later."
	msgCSRF      = "Your session has expired. Reload the page and try again."
	msgBadInput  = "Invalid request."
	msgInternal  = "Something went wrong. Try again later."
	msgForbidden = "Request rejected."
)

// account is the subset of users the console reads. Status is not read: its meaning is unverified.
type account struct {
	bun.BaseModel `bun:"table:users,alias:u"`

	ID       int     `bun:"id,pk"`
	Email    string  `bun:"email"`
	Password *string `bun:"password"`
	IsAdmin  bool    `bun:"is_admin"`
}

// Server holds the admin handlers, the session manager, the attempt throttle and the templates.
type Server struct {
	db       *bun.DB
	sessions *scs.SessionManager
	hosts    map[string]bool // allowed Host values, lowercase host[:port]
	throttle *throttle
	authSem  chan struct{} // bounds concurrent bcrypt work across all requests
	dummy    []byte
	pages    map[string]*template.Template
	articles *article.Service
	media    *media.Service
	indexNow *indexnow.Client
	log      *slog.Logger
	csp      string
}

// NewServer builds the admin server. origins are https://host[:port] values from ParseOrigins; mediaSvc stores covers;
// a nil indexNow announces nothing.
func NewServer(db *bun.DB, origins []string, log *slog.Logger, mediaSvc *media.Service, indexNow *indexnow.Client) (*Server, error) {
	if len(origins) == 0 {
		return nil, errors.New("at least one admin origin is required")
	}
	if mediaSvc == nil {
		return nil, errors.New("media storage is required")
	}
	hosts := make(map[string]bool, len(origins))
	for _, o := range origins {
		host, ok := strings.CutPrefix(o, httpsScheme)
		if !ok || host == "" || strings.ContainsAny(host, "/?#@") {
			return nil, errInvalidOrigins
		}
		hosts[strings.ToLower(host)] = true
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("timing-equalizer"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}

	sm := scs.New() // the in-memory store is the default
	sm.Lifetime = sessionLifetime
	sm.Cookie.Name = "__Host-admin_session"
	sm.Cookie.Path = "/"
	sm.Cookie.Secure = true
	sm.Cookie.HttpOnly = true
	sm.Cookie.SameSite = http.SameSiteLaxMode

	csp := contentSecurity
	if origin := mediaSvc.Origin(); origin != "" {
		csp = strings.Replace(csp, "img-src 'self';", "img-src 'self' "+origin+";", 1)
	}
	return &Server{
		db:       db,
		sessions: sm,
		hosts:    hosts,
		throttle: newThrottle(),
		authSem:  make(chan struct{}, maxConcurrentAuth),
		dummy:    dummy,
		pages:    pages,
		articles: article.NewService(db),
		indexNow: indexNow,
		media:    mediaSvc,
		log:      log,
		csp:      csp,
	}, nil
}

// Handler returns the admin router.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	r.Use(s.allowedHost)
	r.Use(s.sameOrigin)
	r.Use(s.sessions.LoadAndSave)

	r.Route("/admin", func(r chi.Router) {
		r.Get("/assets/*", s.serveAsset)
		r.Get("/login", s.loginForm)
		r.With(limitBody(maxAuthBodyBytes)).Post("/login", s.login)
		r.Group(func(r chi.Router) {
			r.Use(s.requireAdmin)
			r.Get("/", s.landing)
			r.With(limitBody(maxAuthBodyBytes)).Post("/logout", s.logout)
			r.Get("/articles/new", s.articleNew)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles", s.articleCreate)
			r.Get("/articles/{id}/{locale}", s.articleEdit)
			r.With(limitBody(maxEditorBodyBytes)).Post("/articles/{id}/{locale}", s.articleSave)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles/{id}/{locale}/publish", s.articlePublish)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles/{id}/{locale}/withdraw", s.articleWithdraw)
			r.With(limitBody(maxCoverBodyBytes)).Post("/articles/{id}/{locale}/cover", s.coverUpload)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles/{id}/{locale}/cover/remove", s.coverRemove)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles/{id}/{locale}/slug", s.articleSlug)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles/{id}/{locale}/metadata", s.articleMetadata)
			r.Get("/articles/{id}/{locale}/delete", s.articleDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/articles/{id}/{locale}/delete", s.articleDelete)
			r.Get("/posts/new", s.legacyNew)
			r.With(limitBody(legacyBodyBytes)).Post("/posts", s.legacyCreate)
			r.Get("/posts/{id}/edit", s.legacyEdit)
			r.With(limitBody(legacyBodyBytes)).Post("/posts/{id}", s.legacyUpdate)
			r.Get("/posts/{id}/delete", s.legacyDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/posts/{id}/delete", s.legacyDelete)
			r.Get("/users", s.usersList)
			r.Get("/users/new", s.userNew)
			r.With(limitBody(maxSmallBodyBytes)).Post("/users", s.userCreate)
			r.Get("/users/{id}", s.userCard)
			r.With(limitBody(maxSmallBodyBytes)).Post("/users/{id}", s.userUpdate)
			r.Get("/users/{id}/delete", s.userDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/users/{id}/delete", s.userDelete)
			r.Get("/categories", s.taxList(categoryKind))
			r.Get("/categories/new", s.taxNew(categoryKind))
			r.With(limitBody(maxSmallBodyBytes)).Post("/categories", s.taxCreate(categoryKind))
			r.Get("/categories/{id}", s.taxCard(categoryKind))
			r.With(limitBody(maxSmallBodyBytes)).Post("/categories/{id}", s.taxUpdate(categoryKind))
			r.Get("/categories/{id}/delete", s.taxDeleteConfirm(categoryKind))
			r.With(limitBody(maxSmallBodyBytes)).Post("/categories/{id}/delete", s.taxDelete(categoryKind))
			r.Get("/tags", s.taxList(tagKind))
			r.Get("/tags/new", s.taxNew(tagKind))
			r.With(limitBody(maxSmallBodyBytes)).Post("/tags", s.taxCreate(tagKind))
			r.Get("/tags/{id}", s.taxCard(tagKind))
			r.With(limitBody(maxSmallBodyBytes)).Post("/tags/{id}", s.taxUpdate(tagKind))
			r.Get("/tags/{id}/delete", s.taxDeleteConfirm(tagKind))
			r.With(limitBody(maxSmallBodyBytes)).Post("/tags/{id}/delete", s.taxDelete(tagKind))
			r.Get("/comments", s.commentsList)
			r.Get("/comments/{id}", s.commentCard)
			r.With(limitBody(maxSmallBodyBytes)).Post("/comments/{id}/toggle", s.commentToggle)
			r.Get("/comments/{id}/delete", s.commentDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/comments/{id}/delete", s.commentDelete)
			r.Get("/portfolios", s.portfoliosList)
			r.Get("/portfolios/new", s.portfolioNew)
			r.With(limitBody(portfolioBodyBytes)).Post("/portfolios", s.portfolioCreate)
			r.Get("/portfolios/{id}", s.portfolioCard)
			r.With(limitBody(portfolioBodyBytes)).Post("/portfolios/{id}", s.portfolioUpdate)
			r.Get("/portfolios/{id}/delete", s.portfolioDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/portfolios/{id}/delete", s.portfolioDelete)
			r.Get("/documents", s.legalList)
			r.Get("/documents/new", s.legalNew)
			r.With(limitBody(maxLegalBodyBytes)).Post("/documents", s.legalCreate)
			r.Get("/documents/{slug}/{locale}", s.legalCard)
			r.With(limitBody(maxLegalBodyBytes)).Post("/documents/{slug}/{locale}", s.legalUpdate)
			r.Get("/documents/{slug}/{locale}/delete", s.legalDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/documents/{slug}/{locale}/delete", s.legalDelete)
			r.Get("/frontparts", s.frontPartList)
			r.Get("/frontparts/new", s.frontPartNew)
			r.With(limitBody(frontPartBodyBytes)).Post("/frontparts", s.frontPartCreate)
			r.Get("/frontparts/{id}", s.frontPartCard)
			r.With(limitBody(frontPartBodyBytes)).Post("/frontparts/{id}", s.frontPartUpdate)
			r.Get("/frontparts/{id}/preview", s.frontPartPreview)
			r.With(limitBody(maxSmallBodyBytes)).Post("/frontparts/{id}/enable", s.frontPartEnable)
			r.With(limitBody(maxSmallBodyBytes)).Post("/frontparts/{id}/disable", s.frontPartDisable)
			r.Get("/frontparts/{id}/delete", s.frontPartDeleteConfirm)
			r.With(limitBody(maxSmallBodyBytes)).Post("/frontparts/{id}/delete", s.frontPartDelete)
		})
	})
	return r
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", s.csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// allowedHost rejects every request whose Host is not a configured admin host, for all methods.
func (s *Server) allowedHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[strings.ToLower(r.Host)] {
			http.Error(w, msgForbidden, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin requires unsafe methods to come from https://<Host> itself. Origin, or Referer when
// Origin is absent, must equal that value. Forwarding headers are never consulted.
func (s *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !sameOriginRequest(r) {
			http.Error(w, msgForbidden, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginRequest(r *http.Request) bool {
	self := httpsScheme + strings.ToLower(r.Host)
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return strings.ToLower(origin) == self
	}
	referer := r.Header.Get("Referer")
	return referer == self || strings.HasPrefix(referer, self+"/")
}

// limitBody caps the request body of one route. Each route gets the smallest cap that fits it.
func limitBody(n int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, n)
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id := s.sessions.GetInt(ctx, sessionUserKey)
		if id == 0 {
			http.Redirect(w, r, loginPath, http.StatusSeeOther)
			return
		}

		// is_admin is checked on every request, so revoking it ends the session at once.
		credential := s.sessions.GetString(ctx, sessionCredentialKey)
		ok, err := s.db.NewSelect().Model((*account)(nil)).Where("u.id = ?", id).Where("u.is_admin").
			Where("encode(sha256(convert_to(COALESCE(u.password, ''), 'UTF8')), 'hex') = ?", credential).Exists(ctx)
		if err != nil {
			s.log.Error("admin session check failed")
			s.renderPage(w, http.StatusInternalServerError, "login.html", page{Title: titleAdmin, Error: msgInternal, CSRF: s.csrfToken(ctx)})
			return
		}
		if !ok {
			if err := s.sessions.Destroy(ctx); err != nil {
				s.log.Error("session destroy failed")
			}
			http.Redirect(w, r, loginPath, http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, http.StatusOK, "login.html", page{Title: titleLogin, Login: true, CSRF: s.csrfToken(r.Context())})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loginPage := func(status int, msg string) {
		s.renderPage(w, status, "login.html", page{Title: titleLogin, Login: true, Error: msg, CSRF: s.csrfToken(ctx)})
	}

	if err := r.ParseForm(); err != nil {
		loginPage(http.StatusBadRequest, msgBadInput)
		return
	}
	if !s.csrfValid(ctx, r.PostFormValue("csrf_token")) {
		loginPage(http.StatusForbidden, msgCSRF)
		return
	}

	email := strings.TrimSpace(r.PostFormValue("email"))
	password := r.PostFormValue("password")

	// The attempt is reserved before any password work; a rejected reservation never reaches bcrypt.
	if !s.throttle.reserve(email, time.Now()) {
		s.log.Info("admin login throttled")
		loginPage(http.StatusTooManyRequests, msgThrottled)
		return
	}

	id, credential, err := s.authenticate(ctx, email, password)
	if err != nil {
		s.log.Error("admin login lookup failed")
		loginPage(http.StatusInternalServerError, msgInternal)
		return
	}
	if id == 0 {
		s.log.Info("admin login failed")
		loginPage(http.StatusUnauthorized, msgInvalid)
		return
	}

	s.throttle.success(email)
	if err := s.sessions.RenewToken(ctx); err != nil {
		s.log.Error("session renew failed")
		loginPage(http.StatusInternalServerError, msgInternal)
		return
	}
	s.sessions.Put(ctx, sessionUserKey, id)
	s.sessions.Put(ctx, sessionCredentialKey, credential)
	s.sessions.Put(ctx, sessionCSRFKey, rand.Text())
	s.log.Info("admin login succeeded")
	http.Redirect(w, r, landingPath, http.StatusSeeOther)
}

// authenticate returns the admin id only for exactly one account with this e-mail (case-insensitive),
// is_admin set, and a matching bcrypt hash. Ambiguous e-mails are denied.
func (s *Server) authenticate(ctx context.Context, email, password string) (int, string, error) {
	select {
	case s.authSem <- struct{}{}:
	case <-ctx.Done():
		return 0, "", ctx.Err()
	}
	defer func() { <-s.authSem }()

	var rows []account
	if len(email) <= maxEmailBytes && password != "" && len(password) <= maxPasswordBytes {
		if err := s.db.NewSelect().Model(&rows).Where("lower(u.email) = lower(?)", email).Limit(2).Scan(ctx); err != nil {
			return 0, "", err
		}
	}
	if len(rows) != 1 || !rows[0].IsAdmin || rows[0].Password == nil || *rows[0].Password == "" {
		_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password))
		return 0, "", nil
	}
	if err := bcrypt.CompareHashAndPassword([]byte(bcryptHash(*rows[0].Password)), []byte(password)); err != nil {
		return 0, "", nil
	}
	fingerprint := sha256.Sum256([]byte(*rows[0].Password))
	return rows[0].ID, hex.EncodeToString(fingerprint[:]), nil
}

// bcryptHash maps PHP's $2y$ prefix to $2a$. Both name the same bcrypt algorithm.
func bcryptHash(stored string) string {
	if strings.HasPrefix(stored, "$2y$") {
		return "$2a$" + stored[4:]
	}
	return stored
}

func (s *Server) landing(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sum, rows, err := s.loadDashboard(ctx)
	if err != nil {
		s.log.Error("article list query failed")
		s.renderPage(w, http.StatusInternalServerError, "login.html", page{Title: titleAdmin, Error: msgInternal, CSRF: s.csrfToken(ctx)})
		return
	}
	s.renderPage(w, http.StatusOK, "landing.html", page{Title: titleAdmin, CSRF: s.csrfToken(ctx), Summary: sum, Rows: rows})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil || !s.csrfValid(ctx, r.PostFormValue("csrf_token")) {
		s.renderPage(w, http.StatusForbidden, "login.html", page{Title: titleAdmin, Error: msgCSRF, CSRF: s.csrfToken(ctx)})
		return
	}
	if err := s.sessions.Destroy(ctx); err != nil {
		s.log.Error("session destroy failed")
		s.renderPage(w, http.StatusInternalServerError, "login.html", page{Title: titleAdmin, Error: msgInternal, CSRF: s.csrfToken(ctx)})
		return
	}
	http.Redirect(w, r, loginPath, http.StatusSeeOther)
}

// csrfToken returns the session's CSRF token, creating it when absent.
func (s *Server) csrfToken(ctx context.Context) string {
	tok := s.sessions.GetString(ctx, sessionCSRFKey)
	if tok == "" {
		tok = rand.Text()
		s.sessions.Put(ctx, sessionCSRFKey, tok)
	}
	return tok
}

func (s *Server) csrfValid(ctx context.Context, got string) bool {
	want := s.sessions.GetString(ctx, sessionCSRFKey)
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// page is the data every template receives. Login is set only on the sign-in form.
type page struct {
	Title   string
	Error   string
	CSRF    string
	Login   bool
	Summary summary
	Rows    []articleRow
}

// renderPage renders one page inside the shared layout. data is the template model of that page.
func (s *Server) renderPage(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[name].ExecuteTemplate(w, "layout", data); err != nil {
		s.log.Error("render failed")
	}
}

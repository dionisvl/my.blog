package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"

	"api-go/internal/media"
	"api-go/internal/repository/testhelper"
	"api-go/migrations"
)

const (
	testOrigin  = "https://admin.example.test"
	otherOrigin = "https://other.example.test"
)

var csrfRe = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

// migratedDB starts a disposable PostgreSQL and applies the blog migrations through goose.
func migratedDB(t *testing.T) *testhelper.TestDB {
	t.Helper()
	tdb := testhelper.NewBareTestDB(t)
	provider, err := goose.NewProvider(goose.DialectPostgres, tdb.SQLDB(), migrations.FS)
	require.NoError(t, err)
	_, err = provider.Up(context.Background())
	require.NoError(t, err)
	return tdb
}

type seed struct {
	email    string
	password string
	scheme   string // "$2a$", or PHP's "$2y$"
	admin    bool
}

func seedUser(t *testing.T, db *bun.DB, s seed) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(s.password), bcrypt.MinCost)
	require.NoError(t, err)
	stored := string(hash)
	if s.scheme == "$2y$" {
		stored = "$2y$" + stored[4:]
	}
	_, err = db.ExecContext(context.Background(),
		`INSERT INTO users (name, email, password, is_admin, created_at, updated_at)
		 VALUES ('Test', ?, ?, ?, now(), now())`, s.email, stored, s.admin)
	require.NoError(t, err)
}

func newTestServer(t *testing.T, db *bun.DB) *Server {
	t.Helper()
	srv, _ := newTestServerRoots(t, db)
	return srv
}

// mediaRoots are the temporary public and private directories a test server writes covers to.
type mediaRoots struct {
	public  string
	private string
}

// newTestServerRoots builds a server whose covers go to two fresh local directories, and returns those directories.
func newTestServerRoots(t *testing.T, db *bun.DB) (*Server, mediaRoots) {
	t.Helper()
	base := t.TempDir()
	roots := mediaRoots{public: filepath.Join(base, "public"), private: filepath.Join(base, "private")}
	store, err := media.NewLocalStore(roots.public, roots.private)
	require.NoError(t, err)
	svc, err := media.NewService(store, "/storage", media.DefaultConcurrency)
	require.NoError(t, err)
	srv, err := NewServer(db, []string{testOrigin, otherOrigin}, slog.New(slog.NewTextHandler(io.Discard, nil)), svc, nil)
	require.NoError(t, err)
	return srv, roots
}

// client keeps cookies between requests, as a browser would.
type client struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]*http.Cookie
}

func newClient(t *testing.T, h http.Handler) *client {
	return &client{t: t, h: h, cookies: map[string]*http.Cookie{}}
}

// send issues a request to testOrigin. Header values override the defaults; an empty value removes
// the header; the special key "Host" sets the request Host.
func (c *client) send(method, path string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, testOrigin+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", testOrigin)
	}
	for k, v := range headers {
		switch {
		case k == "Host":
			req.Host = v
		case v == "":
			req.Header.Del(k)
		default:
			req.Header.Set(k, v)
		}
	}
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		c.cookies[ck.Name] = ck
	}
	return rec
}

// csrfFromBody extracts the CSRF token without requiring a test context, so goroutines can use it.
func csrfFromBody(body string) (string, bool) {
	m := csrfRe.FindStringSubmatch(body)
	if len(m) != 2 {
		return "", false
	}
	return m[1], true
}

func (c *client) csrf(path string) string {
	c.t.Helper()
	tok, ok := csrfFromBody(c.send(http.MethodGet, path, nil, nil).Body.String())
	require.True(c.t, ok, "csrf token not found on %s", path)
	return tok
}

func (c *client) login(email, password string) *httptest.ResponseRecorder {
	tok := c.csrf("/admin/login")
	return c.send(http.MethodPost, "/admin/login",
		url.Values{"email": {email}, "password": {password}, "csrf_token": {tok}}, nil)
}

func TestLogin(t *testing.T) {
	db := migratedDB(t).DB

	tests := []struct {
		name     string
		seeds    []seed
		email    string
		password string
		origin   string
		omitCSRF bool
		prefail  int
		padBody  bool
		wantCode int
		wantMsg  string
	}{
		{name: "admin with bcrypt hash logs in", seeds: []seed{{"a1@ok.test", "correct-horse-1", "$2a$", true}},
			email: "a1@ok.test", password: "correct-horse-1", wantCode: http.StatusSeeOther},
		{name: "PHP $2y$ hash logs in", seeds: []seed{{"b@ok.test", "correct-horse-2", "$2y$", true}},
			email: "b@ok.test", password: "correct-horse-2", wantCode: http.StatusSeeOther},
		{name: "wrong password gets generic error", seeds: []seed{{"c@ok.test", "correct-horse-3", "$2a$", true}},
			email: "c@ok.test", password: "wrong", wantCode: http.StatusUnauthorized, wantMsg: "Invalid email or password."},
		{name: "non-admin account is denied", seeds: []seed{{"d@ok.test", "correct-horse-4", "$2a$", false}},
			email: "d@ok.test", password: "correct-horse-4", wantCode: http.StatusUnauthorized, wantMsg: "Invalid email or password."},
		{name: "ambiguous e-mail is denied even with the right password",
			seeds: []seed{{"e@ok.test", "correct-horse-5", "$2a$", true}, {"E@OK.test", "correct-horse-5", "$2a$", true}},
			email: "e@ok.test", password: "correct-horse-5", wantCode: http.StatusUnauthorized, wantMsg: "Invalid email or password."},
		{name: "missing CSRF token is forbidden", seeds: []seed{{"f@ok.test", "correct-horse-6", "$2a$", true}},
			email: "f@ok.test", password: "correct-horse-6", omitCSRF: true, wantCode: http.StatusForbidden},
		{name: "oversized body is rejected", seeds: []seed{{"i@ok.test", "correct-horse-9", "$2a$", true}},
			email: "i@ok.test", password: "x", padBody: true, wantCode: http.StatusBadRequest, wantMsg: "Invalid request."},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range tc.seeds {
				seedUser(t, db, s)
			}
			c := newClient(t, newTestServer(t, db).Handler())
			tok := c.csrf("/admin/login")

			form := url.Values{"email": {tc.email}, "password": {tc.password}, "csrf_token": {tok}}
			if tc.omitCSRF {
				form.Del("csrf_token")
			}
			if tc.padBody {
				form.Set("password", strings.Repeat("a", 8<<10))
			}
			headers := map[string]string{}
			if tc.origin != "" {
				headers["Origin"] = tc.origin
			}

			rec := c.send(http.MethodPost, "/admin/login", form, headers)
			require.Equal(t, tc.wantCode, rec.Code)
			if tc.wantCode == http.StatusSeeOther {
				require.Equal(t, "/admin/", rec.Header().Get("Location"))
			}
			if tc.wantMsg != "" {
				require.Contains(t, rec.Body.String(), tc.wantMsg)
			}
		})
	}
}

// TestSameOriginRules covers the strict Host and Origin/Referer rules, with and without Sec-Fetch-Site.
func TestSameOriginRules(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"origin@ok.test", "correct-horse-org", "$2a$", true})

	tests := []struct {
		name     string
		method   string
		headers  map[string]string
		wantCode int
	}{
		{"GET on the configured host is served", http.MethodGet, nil, http.StatusOK},
		{"GET with an unknown Host is rejected", http.MethodGet, map[string]string{"Host": "evil.example.test"}, http.StatusForbidden},
		{"POST with an unknown Host is rejected", http.MethodPost, map[string]string{"Host": "evil.example.test", "Origin": "https://evil.example.test"}, http.StatusForbidden},
		{"POST from another configured host is rejected without Sec-Fetch-Site", http.MethodPost, map[string]string{"Origin": otherOrigin}, http.StatusForbidden},
		{"POST with Origin null is rejected", http.MethodPost, map[string]string{"Origin": "null"}, http.StatusForbidden},
		{"POST with a suffixed Origin is rejected", http.MethodPost, map[string]string{"Origin": testOrigin + ".evil.test"}, http.StatusForbidden},
		{"POST with cross-site Sec-Fetch-Site is rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"POST with same-site Sec-Fetch-Site is rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"POST with same-origin Referer passes the origin check", http.MethodPost, map[string]string{"Origin": "", "Referer": testOrigin + "/admin/login"}, http.StatusUnauthorized},
		{"POST with other-host Referer is rejected", http.MethodPost, map[string]string{"Origin": "", "Referer": otherOrigin + "/admin/login"}, http.StatusForbidden},
		{"POST with same Origin passes the origin check", http.MethodPost, map[string]string{"Origin": testOrigin}, http.StatusUnauthorized},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, newTestServer(t, db).Handler())
			tok := c.csrf("/admin/login")
			form := url.Values{"email": {"nobody@ok.test"}, "password": {"x"}, "csrf_token": {tok}}

			var rec *httptest.ResponseRecorder
			if tc.method == http.MethodGet {
				rec = c.send(http.MethodGet, "/admin/login", nil, tc.headers)
			} else {
				rec = c.send(http.MethodPost, "/admin/login", form, tc.headers)
			}
			require.Equal(t, tc.wantCode, rec.Code)
		})
	}
}

func TestAdminAccessRechecksCurrentFlag(t *testing.T) {
	ctx := context.Background()
	db := migratedDB(t).DB
	seedUser(t, db, seed{"rev@ok.test", "correct-horse-rev", "$2a$", true})

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("rev@ok.test", "correct-horse-rev").Code)
	require.Equal(t, http.StatusOK, c.send(http.MethodGet, "/admin/", nil, nil).Code)

	_, err := db.ExecContext(ctx, `UPDATE users SET is_admin = FALSE WHERE lower(email) = 'rev@ok.test'`)
	require.NoError(t, err)

	rec := c.send(http.MethodGet, "/admin/", nil, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/admin/login", rec.Header().Get("Location"))
	require.Equal(t, http.StatusSeeOther, c.send(http.MethodGet, "/admin/", nil, nil).Code, "session must stay ended")
}

func TestLogoutNeedsTokenThenEndsSession(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"out@ok.test", "correct-horse-out", "$2a$", true})

	c := newClient(t, newTestServer(t, db).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("out@ok.test", "correct-horse-out").Code)
	tok := c.csrf("/admin/")

	require.Equal(t, http.StatusForbidden, c.send(http.MethodPost, "/admin/logout", url.Values{}, nil).Code)
	require.Equal(t, http.StatusOK, c.send(http.MethodGet, "/admin/", nil, nil).Code)

	rec := c.send(http.MethodPost, "/admin/logout", url.Values{"csrf_token": {tok}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/admin/login", rec.Header().Get("Location"))
	require.Equal(t, http.StatusSeeOther, c.send(http.MethodGet, "/admin/", nil, nil).Code)
}

func TestLoginRotatesSessionCookie(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"rot@ok.test", "correct-horse-rot", "$2a$", true})

	c := newClient(t, newTestServer(t, db).Handler())
	c.csrf("/admin/login")
	before := c.cookies["__Host-admin_session"].Value

	require.Equal(t, http.StatusSeeOther, c.login("rot@ok.test", "correct-horse-rot").Code)
	require.NotEqual(t, before, c.cookies["__Host-admin_session"].Value)
}

func TestSessionCookieAttributes(t *testing.T) {
	db := migratedDB(t).DB
	rec := newClient(t, newTestServer(t, db).Handler()).send(http.MethodGet, "/admin/login", nil, nil)

	var cookie *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "__Host-admin_session" {
			cookie = ck
		}
	}
	require.NotNil(t, cookie)
	require.True(t, cookie.Secure)
	require.True(t, cookie.HttpOnly)
	require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	require.Equal(t, "/", cookie.Path)
	require.Empty(t, cookie.Domain)
}

// TestLoginConcurrentAttemptsAreLimited sends 20 concurrent wrong passwords for one e-mail. Exactly
// five reservations succeed and reach the password check; the other fifteen get 429.
func TestLoginConcurrentAttemptsAreLimited(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"conc@ok.test", "correct-horse-conc", "$2a$", true})
	h := newTestServer(t, db).Handler()

	const n = 20
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := &client{h: h, cookies: map[string]*http.Cookie{}}
			rec := c.send(http.MethodGet, "/admin/login", nil, nil)
			tok, ok := csrfFromBody(rec.Body.String())
			if !ok {
				codes <- -1
				return
			}
			rec = c.send(http.MethodPost, "/admin/login",
				url.Values{"email": {"conc@ok.test"}, "password": {"wrong"}, "csrf_token": {tok}}, nil)
			codes <- rec.Code
		}()
	}
	wg.Wait()
	close(codes)

	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	require.Equal(t, 5, counts[http.StatusUnauthorized])
	require.Equal(t, n-5, counts[http.StatusTooManyRequests])
}

func TestSuccessfulLoginResetsAttempts(t *testing.T) {
	db := migratedDB(t).DB
	seedUser(t, db, seed{"reset@ok.test", "correct-horse-reset", "$2a$", true})

	c := newClient(t, newTestServer(t, db).Handler())
	tok := c.csrf("/admin/login")
	wrong := func() int {
		return c.send(http.MethodPost, "/admin/login",
			url.Values{"email": {"reset@ok.test"}, "password": {"wrong"}, "csrf_token": {tok}}, nil).Code
	}
	for i := 0; i < 4; i++ {
		require.Equal(t, http.StatusUnauthorized, wrong())
	}
	require.Equal(t, http.StatusSeeOther, c.login("reset@ok.test", "correct-horse-reset").Code)

	// The window was cleared, so five more failures are allowed again.
	tok = c.csrf("/admin/login")
	for i := 0; i < 5; i++ {
		require.Equal(t, http.StatusUnauthorized, wrong())
	}
	require.Equal(t, http.StatusTooManyRequests, wrong())
}

func TestBootstrapFirstAdmin(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, db *bun.DB)
		email   string
		pass    string
		wantErr error
		wantMsg string
	}{
		{name: "creates the first administrator", email: "first@ok.test", pass: "long-enough-pass"},
		{name: "trims surrounding whitespace", email: "  padded@ok.test  ", pass: "long-enough-pass"},
		{name: "refuses a second administrator",
			setup: func(t *testing.T, db *bun.DB) { seedUser(t, db, seed{"other@ok.test", "x", "$2a$", true}) },
			email: "second@ok.test", pass: "long-enough-pass", wantErr: ErrAdminExists},
		{name: "refuses an e-mail already in use",
			setup: func(t *testing.T, db *bun.DB) { seedUser(t, db, seed{"taken@ok.test", "x", "$2a$", false}) },
			email: "TAKEN@ok.test", pass: "long-enough-pass", wantErr: ErrEmailTaken},
		{name: "refuses a short password", email: "short@ok.test", pass: "short", wantMsg: "password must be"},
		{name: "refuses a display name", email: "Admin <admin@ok.test>", pass: "long-enough-pass", wantMsg: "invalid e-mail address"},
		{name: "refuses inner whitespace", email: "ad min@ok.test", pass: "long-enough-pass", wantMsg: "invalid e-mail address"},
		{name: "refuses two @ signs", email: "a@@ok.test", pass: "long-enough-pass", wantMsg: "invalid e-mail address"},
		{name: "refuses a domain without a dot", email: "admin@localhost", pass: "long-enough-pass", wantMsg: "invalid e-mail address"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tdb := migratedDB(t)
			if tc.setup != nil {
				tc.setup(t, tdb.DB)
			}
			id, err := BootstrapFirstAdmin(context.Background(), tdb.DB, tc.email, tc.pass)
			if tc.wantErr == nil && tc.wantMsg == "" {
				require.NoError(t, err)
				require.Positive(t, id)
				var isAdmin bool
				require.NoError(t, tdb.DB.NewRaw(`SELECT is_admin FROM users WHERE id = ?`, id).Scan(context.Background(), &isAdmin))
				require.True(t, isAdmin)
				return
			}
			require.Error(t, err)
			if tc.wantErr != nil {
				require.True(t, errors.Is(err, tc.wantErr), "got %v", err)
			}
			if tc.wantMsg != "" {
				require.Contains(t, err.Error(), tc.wantMsg)
			}
		})
	}
}

// TestBootstrapConcurrentSingleWinner runs concurrent bootstraps with different e-mails; exactly one
// may create an administrator, and every other attempt must be refused with ErrAdminExists.
func TestBootstrapConcurrentSingleWinner(t *testing.T) {
	tdb := migratedDB(t)

	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := BootstrapFirstAdmin(context.Background(), tdb.DB, fmt.Sprintf("race%d@ok.test", i), "long-enough-pass")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	winners := 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, ErrAdminExists):
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	require.Equal(t, 1, winners)

	var admins int
	require.NoError(t, tdb.DB.NewRaw(`SELECT count(*) FROM users WHERE is_admin`).Scan(context.Background(), &admins))
	require.Equal(t, 1, admins)
}

// TestFirstAdminCanLogin bootstraps an administrator and signs in through the HTTP flow.
func TestFirstAdminCanLogin(t *testing.T) {
	tdb := migratedDB(t)
	const pw = "long-enough-pass"
	_, err := BootstrapFirstAdmin(context.Background(), tdb.DB, "first-login@ok.test", pw)
	require.NoError(t, err)

	c := newClient(t, newTestServer(t, tdb.DB).Handler())
	require.Equal(t, http.StatusSeeOther, c.login("first-login@ok.test", pw).Code)
	require.Equal(t, http.StatusOK, c.send(http.MethodGet, "/admin/", nil, nil).Code)
}

func TestNormalizeEmail(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"admin@ok.test", "admin@ok.test", false},
		{"  admin@ok.test\t", "admin@ok.test", false},
		{"Admin <admin@ok.test>", "", true},
		{"admin@ok.test extra", "", true},
		{"a@@ok.test", "", true},
		{"@ok.test", "", true},
		{"admin@", "", true},
		{"admin@localhost", "", true},
		{"admin@.ok.test", "", true},
		{"", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, err := normalizeEmail(tc.in)
			if tc.wantErr {
				require.ErrorIs(t, err, errInvalidEmail)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestReadPassword(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"reads one line", "correct-horse-battery\n", "correct-horse-battery", false},
		{"strips CRLF", "pw-123456789012\r\n", "pw-123456789012", false},
		{"empty input is refused", "", "", true},
		{"blank line is refused", "\n", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadPassword(strings.NewReader(tc.in))
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseOrigins(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []string
		wantErr bool
	}{
		{"normalizes host case", "https://Admin.Example.test", []string{"https://admin.example.test"}, false},
		{"keeps a port", "https://admin.example.test:8443", []string{"https://admin.example.test:8443"}, false},
		{"rejects http", "http://admin.example.test", nil, true},
		{"rejects a path", "https://admin.example.test/admin", nil, true},
		{"rejects userinfo", "https://u@admin.example.test", nil, true},
		{"rejects a query", "https://admin.example.test?x=1", nil, true},
		{"rejects an empty list", " , ", nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOrigins(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "example.test", "error must not echo the input")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestThrottleReservesFiveAttemptsPerWindow(t *testing.T) {
	th := newThrottle()
	now := time.Now()
	for i := 0; i < maxLoginAttempts; i++ {
		require.True(t, th.reserve("a@x.test", now))
	}
	require.False(t, th.reserve("a@x.test", now))
	require.True(t, th.reserve("b@x.test", now), "limits are per e-mail")
	require.True(t, th.reserve("a@x.test", now.Add(loginWindow)), "window expires")
}

func TestThrottleMemoryIsBounded(t *testing.T) {
	th := newThrottle()
	now := time.Now()
	for i := 0; i < maxThrottleKeys+50; i++ {
		th.reserve(fmt.Sprintf("user%d@x.test", i), now)
	}
	require.LessOrEqual(t, len(th.entries), maxThrottleKeys)
}

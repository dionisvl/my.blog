package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/handler"
	"api-go/internal/model"
	"api-go/internal/repository"
)

// frontPartSession signs in an administrator on a fresh migrated database, with the migrations up to the component opt-in.
func frontPartSession(t *testing.T) (*Server, *client, *bun.DB) {
	t.Helper()
	db := migratedDB(t).DB
	seedUser(t, db, seed{"parts@ok.test", "correct-horse-parts", "$2a$", true})
	srv := newTestServer(t, db)
	c := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, c.login("parts@ok.test", "correct-horse-parts").Code)
	return srv, c, db
}

// insertLegacyFrontPart writes a row as the PHP admin stored it: no component key, and whatever status and type it had.
func insertLegacyFrontPart(t *testing.T, db *bun.DB, slug, status, typ string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`INSERT INTO front_parts (title, slug, status, type, category_name, url, detail_text,
			preview_text, created_at, updated_at)
		VALUES ('Старая запись', ?, ?, ?, 'Старая категория', 'https://legacy.example.invalid/page', 'Старый подробный текст',
			'Старый короткий текст', now(), now()) RETURNING id`, slug, status, typ).Scan(context.Background(), &id))
	return id
}

// frontPartColumn reads one column of one row as text, so a test can show a legacy field did not change.
func frontPartColumn(t *testing.T, db *bun.DB, id int64, column string) string {
	t.Helper()
	var v string
	require.NoError(t, db.NewRaw(`SELECT COALESCE(`+column+`::text, '') FROM front_parts WHERE id = ?`, id).
		Scan(context.Background(), &v))
	return v
}

func frontPartCount(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM front_parts`).Scan(context.Background(), &n))
	return n
}

// frontPartIDOf finds a row by its title, which the tests keep unique.
func frontPartIDOf(t *testing.T, db *bun.DB, title string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM front_parts WHERE title = ?`, title).Scan(context.Background(), &id))
	return id
}

// frontPartCreateForm posts the create form.
func frontPartCreateForm(c *client, title, component, text, position string) *httptest.ResponseRecorder {
	return c.send(http.MethodPost, "/admin/frontparts", url.Values{"csrf_token": {c.csrf("/admin/frontparts/new")},
		"title": {title}, "component": {component}, "preview_text": {text}, "position": {position}}, nil)
}

// frontPartAction posts a form to one row's action (enable, disable or delete), with a token from the card page.
func frontPartAction(c *client, id int64, action string) *httptest.ResponseRecorder {
	path := frontPartPath(id)
	return c.send(http.MethodPost, path+"/"+action, url.Values{"csrf_token": {c.csrf(path)}}, nil)
}

type frontPartPublic struct {
	status int
	cache  string
	parts  []model.FrontPartComponent
	body   string
}

// frontPartRead calls the public route through the real handler, the same way the site does.
func frontPartRead(t *testing.T, db *bun.DB) frontPartPublic {
	t.Helper()
	h := handler.NewFrontPartHandler(repository.NewFrontPartRepository(db), slog.New(slog.NewTextHandler(io.Discard, nil)))
	return frontPartServe(t, h)
}

func frontPartServe(t *testing.T, h *handler.FrontPartHandler) frontPartPublic {
	t.Helper()
	router := chi.NewRouter()
	router.Get("/api/front-parts", h.ServeHTTP)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/front-parts", nil))
	out := frontPartPublic{status: rec.Code, cache: rec.Header().Get("Cache-Control"), body: rec.Body.String()}
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out.parts))
	}
	return out
}

// Legacy rows never show, whatever their status or type says, and the public projection carries only typed fields.
func TestFrontPartLegacyRowsNeverShow(t *testing.T) {
	_, _, db := frontPartSession(t)
	insertLegacyFrontPart(t, db, "staraya-1", "1", "local.notice")
	insertLegacyFrontPart(t, db, "staraya-2", "1", "")
	insertLegacyFrontPart(t, db, "staraya-3", "0", "local.notice")

	got := frontPartRead(t, db)
	require.Equal(t, http.StatusOK, got.status)
	assert.Empty(t, got.parts, "legacy status and type never opt in")
	assert.Equal(t, "no-store", got.cache, "the answer is never cached")
	for _, leak := range []string{"legacy.example", "Старый", "staraya"} {
		assert.NotContains(t, got.body, leak)
	}

	// A row that is disabled, even with a component key, does not show either.
	_, err := db.NewRaw(`UPDATE front_parts SET component_key = 'local.notice', preview_text = 'Текст', title = 'Заметка'
		WHERE slug = 'staraya-1'`).Exec(context.Background())
	require.NoError(t, err)
	assert.Empty(t, frontPartRead(t, db).parts, "a key alone does not opt in")
}

// Create, preview, enable, read, disable, read, enable again, read: the site shows exactly what is enabled, at once.
func TestFrontPartLifecycleAndPublicRead(t *testing.T) {
	_, c, db := frontPartSession(t)
	rec := frontPartCreateForm(c, "Заметка о сайте", "local.notice", "Текст заметки", "10")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	id := frontPartIDOf(t, db, "Заметка о сайте")
	assert.Equal(t, "false", frontPartColumn(t, db, id, "component_enabled"), "a new component is not shown")
	assert.Empty(t, frontPartRead(t, db).parts)

	preview := c.send(http.MethodGet, frontPartPath(id)+"/preview", nil, nil)
	require.Equal(t, http.StatusOK, preview.Code)
	assert.Contains(t, preview.Body.String(), "The fragment is not displayed")

	require.Equal(t, http.StatusSeeOther, frontPartAction(c, id, "enable").Code)
	got := frontPartRead(t, db)
	require.Len(t, got.parts, 1)
	assert.Equal(t, model.FrontPartComponent{Component: "local.notice", Title: "Заметка о сайте", Text: "Текст заметки"},
		got.parts[0])
	assert.Contains(t, c.send(http.MethodGet, frontPartPath(id)+"/preview", nil, nil).Body.String(), "The following fragment will appear")

	require.Equal(t, http.StatusSeeOther, frontPartAction(c, id, "disable").Code)
	assert.Empty(t, frontPartRead(t, db).parts, "a disabled component is gone on the next request")

	require.Equal(t, http.StatusSeeOther, frontPartAction(c, id, "enable").Code)
	assert.Len(t, frontPartRead(t, db).parts, 1, "enabling again shows it again")
}

// Only one enabled row shows a component. The second enable is refused, and the public list still has one entry.
func TestFrontPartDuplicateComponentIsRefused(t *testing.T) {
	_, c, db := frontPartSession(t)
	require.Equal(t, http.StatusSeeOther, frontPartCreateForm(c, "First", "local.notice", "Text", "0").Code)
	require.Equal(t, http.StatusSeeOther, frontPartCreateForm(c, "Вторая", "local.notice", "Другой", "1").Code)
	first := frontPartIDOf(t, db, "First")
	second := frontPartIDOf(t, db, "Вторая")

	require.Equal(t, http.StatusSeeOther, frontPartAction(c, first, "enable").Code)
	rec := frontPartAction(c, second, "enable")
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), msgFrontPartTaken)
	assert.Equal(t, "false", frontPartColumn(t, db, second, "component_enabled"))

	got := frontPartRead(t, db)
	require.Len(t, got.parts, 1)
	assert.Equal(t, "First", got.parts[0].Title)

	// The projection drops a repeated component even if the rows were ever written that way.
	dup := model.ProjectFrontParts([]model.FrontPartRow{
		{Component: "local.notice", Title: "Один", Text: "а"},
		{Component: "local.notice", Title: "Два", Text: "б"},
		{Component: "unknown.key", Title: "Чужой", Text: "в"},
	})
	assert.Equal(t, []model.FrontPartComponent{{Component: "local.notice", Title: "Один", Text: "а"}}, dup)
}

func TestFrontPartValidationRefusesAndWritesNothing(t *testing.T) {
	_, c, db := frontPartSession(t)
	long := strings.Repeat("я", model.FrontPartTextMax+1)
	cases := []struct {
		name, title, component, text, position string
	}{
		{"empty title", "", "local.notice", "Text", "0"},
		{"long text", "Name", "local.notice", long, "0"},
		{"position too big", "Name", "local.notice", "Text", "1000"},
		{"position not a number", "Name", "local.notice", "Text", "x"},
		{"component not allowlisted", "Name", "https://evil.example", "Text", "0"},
		{"component with markup", "Name", "local.notice<script>", "Text", "0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := frontPartCount(t, db)
			rec := frontPartCreateForm(c, tc.title, tc.component, tc.text, tc.position)
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			assert.Equal(t, before, frontPartCount(t, db))
		})
	}
}

// An enabled component keeps its key, and an edit never touches the legacy columns.
func TestFrontPartEditKeepsLegacyColumnsAndEnabledKey(t *testing.T) {
	_, c, db := frontPartSession(t)
	legacy := insertLegacyFrontPart(t, db, "staraya-edit", "1", "local.notice")
	legacyBefore := []string{frontPartColumn(t, db, legacy, "type"), frontPartColumn(t, db, legacy, "category_name"),
		frontPartColumn(t, db, legacy, "url"), frontPartColumn(t, db, legacy, "status"),
		frontPartColumn(t, db, legacy, "detail_text"), frontPartColumn(t, db, legacy, "slug")}

	path := frontPartPath(legacy)
	save := map[string]string{"csrf_token": c.csrf(path), "title": "Правка", "component": "local.notice",
		"preview_text": "Новый короткий", "position": "5"}
	rec := c.send(http.MethodPost, path, urlValues(save), nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "Правка", frontPartColumn(t, db, legacy, "title"))
	assert.Equal(t, legacyBefore, []string{frontPartColumn(t, db, legacy, "type"), frontPartColumn(t, db, legacy, "category_name"),
		frontPartColumn(t, db, legacy, "url"), frontPartColumn(t, db, legacy, "status"),
		frontPartColumn(t, db, legacy, "detail_text"), frontPartColumn(t, db, legacy, "slug")},
		"legacy columns are never written")

	require.Equal(t, http.StatusSeeOther, frontPartAction(c, legacy, "enable").Code)
	save["component"] = "other.key"
	rec = c.send(http.MethodPost, path, urlValues(save), nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "an enabled component cannot change its key")
	assert.Contains(t, rec.Body.String(), msgFrontPartLockedKey)
	assert.Equal(t, "local.notice", frontPartColumn(t, db, legacy, "component_key"))
}

// Enabling checks the fields the component shows, so an invalid row is refused and nothing is shown.
func TestFrontPartEnableRefusesInvalidRow(t *testing.T) {
	_, c, db := frontPartSession(t)
	_, err := db.NewRaw(`INSERT INTO front_parts (title, slug, preview_text, component_key, created_at, updated_at)
		VALUES ('Без текста', 'bez-teksta', '', 'local.notice', now(), now())`).Exec(context.Background())
	require.NoError(t, err)
	id := frontPartIDOf(t, db, "Без текста")

	rec := frontPartAction(c, id, "enable")
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), msgFrontPartInvalid)
	assert.Equal(t, "false", frontPartColumn(t, db, id, "component_enabled"))
	assert.Empty(t, frontPartRead(t, db).parts)
}

// Every route needs a signed-in administrator, and every change needs a valid token.
func TestFrontPartAuthorizationAndCSRF(t *testing.T) {
	srv, c, db := frontPartSession(t)
	require.Equal(t, http.StatusSeeOther, frontPartCreateForm(c, "Охраняемая", "local.notice", "Text", "0").Code)
	id := frontPartIDOf(t, db, "Охраняемая")
	path := frontPartPath(id)
	before := frontPartCount(t, db)

	anon := newClient(t, srv.Handler())
	for _, p := range []string{"/admin/frontparts", "/admin/frontparts/new", path, path + "/preview", path + "/delete"} {
		rec := anon.send(http.MethodGet, p, nil, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, p)
		assert.Equal(t, "/admin/login", rec.Header().Get("Location"), p)
	}
	rec := anon.send(http.MethodPost, "/admin/frontparts", url.Values{"csrf_token": {"x"}, "title": {"Чужая"},
		"component": {"local.notice"}, "preview_text": {"Text"}, "position": {"0"}}, nil)
	assert.Equal(t, "/admin/login", rec.Header().Get("Location"))

	bad := url.Values{"csrf_token": {"wrong"}}
	assert.Equal(t, http.StatusForbidden, c.send(http.MethodPost, "/admin/frontparts", url.Values{"csrf_token": {"wrong"},
		"title": {"Чужая"}, "component": {"local.notice"}, "preview_text": {"Text"}, "position": {"0"}}, nil).Code)
	assert.Equal(t, http.StatusForbidden, c.send(http.MethodPost, path, urlValues(map[string]string{"csrf_token": "wrong",
		"title": "Изменена", "component": "local.notice", "preview_text": "Text", "position": "0"}), nil).Code)
	assert.Equal(t, http.StatusForbidden, c.send(http.MethodPost, path+"/enable", bad, nil).Code)
	assert.Equal(t, http.StatusForbidden, c.send(http.MethodPost, path+"/disable", bad, nil).Code)
	assert.Equal(t, http.StatusForbidden, c.send(http.MethodPost, path+"/delete", bad, nil).Code)

	assert.Equal(t, before, frontPartCount(t, db), "refused requests add and remove nothing")
	assert.Equal(t, "Охраняемая", frontPartColumn(t, db, id, "title"))
	assert.Equal(t, "false", frontPartColumn(t, db, id, "component_enabled"))
}

// A failed or slow read answers 503 at once, so the page renders without components.
func TestFrontPartPublicReadFailsOpenAndIsBounded(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	failing := handler.NewFrontPartHandler(frontPartRepoFunc(func(context.Context, int) ([]model.FrontPartRow, error) {
		return nil, errors.New("database unavailable")
	}), logger)
	got := frontPartServe(t, failing)
	assert.Equal(t, http.StatusServiceUnavailable, got.status)
	assert.Equal(t, "no-store", got.cache)
	assert.NotContains(t, got.body, "database unavailable", "the database error is not shown")

	slow := handler.NewFrontPartHandler(frontPartRepoFunc(func(ctx context.Context, _ int) ([]model.FrontPartRow, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}), logger)
	started := time.Now()
	got = frontPartServe(t, slow)
	assert.Equal(t, http.StatusServiceUnavailable, got.status)
	assert.Less(t, time.Since(started), time.Second, "a slow read is cut off by the handler's own timeout")
}

// frontPartRepoFunc adapts a function to the read the handler needs.
type frontPartRepoFunc func(ctx context.Context, limit int) ([]model.FrontPartRow, error)

func (f frontPartRepoFunc) EnabledComponents(ctx context.Context, limit int) ([]model.FrontPartRow, error) {
	return f(ctx, limit)
}

// The display scope is shown above the content of the card and the preview.
func TestFrontPartDisplayScopeAboveContent(t *testing.T) {
	_, c, db := frontPartSession(t)
	require.Equal(t, http.StatusSeeOther, frontPartCreateForm(c, "Видимость", "local.notice", "Text", "0").Code)
	id := frontPartIDOf(t, db, "Видимость")

	card := c.send(http.MethodGet, frontPartPath(id), nil, nil).Body.String()
	scope := strings.Index(card, "Shown above the main content")
	content := strings.Index(card, `<form method="post" action="/admin/frontparts/`)
	require.Greater(t, scope, 0)
	assert.Less(t, scope, content, "the scope is above the content form")

	preview := c.send(http.MethodGet, frontPartPath(id)+"/preview", nil, nil).Body.String()
	assert.Contains(t, preview, "Shown above the main content")
	assert.Less(t, strings.Index(preview, "Shown above the main content"), strings.Index(preview, "State:"))
}

// Legacy text is shown escaped, its URL is never a link, and the public read carries none of it.
func TestFrontPartLegacyTextIsEscapedAndNeverALink(t *testing.T) {
	_, c, db := frontPartSession(t)
	var id int64
	require.NoError(t, db.NewRaw(`INSERT INTO front_parts (title, slug, status, type, category_name, url, detail_text,
			preview_text, created_at, updated_at)
		VALUES ('Старая <script>alert(1)</script>', 'staraya-xss', '1', '<img src=x onerror=alert(1)>', 'Раздел',
			'javascript:alert(1)', '<script>alert(2)</script>', 'Коротко', now(), now())
		RETURNING id`).Scan(context.Background(), &id))

	// The card edits the detail text, so it shows it escaped. The preview shows only the typed fields, so the detail text
	// is absent there, escaped or not.
	for _, page := range []string{frontPartPath(id), frontPartPath(id) + "/preview"} {
		rec := c.send(http.MethodGet, page, nil, nil)
		require.Equal(t, http.StatusOK, rec.Code, page)
		body := rec.Body.String()
		assert.NotContains(t, body, "<script>alert(", page)
		assert.NotContains(t, body, "<img src=x", page)
		assert.NotContains(t, body, `href="javascript:`, page)
		if strings.HasSuffix(page, "/preview") {
			assert.NotContains(t, body, "alert(2)", page, "the preview carries no detail text")
			continue
		}
		assert.Contains(t, body, "&lt;script&gt;alert(2)&lt;/script&gt;", page)
	}
	assert.Empty(t, frontPartRead(t, db).parts)
}

// urlValues turns a map into form values.
func urlValues(m map[string]string) url.Values {
	v := url.Values{}
	for k, s := range m {
		v.Set(k, s)
	}
	return v
}

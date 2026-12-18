package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"
)

// usersSession logs in the administrator alpha on a fresh database.
func usersSession(t *testing.T) (*Server, *client, *bun.DB) {
	t.Helper()
	db := migratedDB(t).DB
	seedUser(t, db, seed{"alpha@ok.test", "correct-horse-alpha", "$2a$", true})
	srv, _ := newTestServerRoots(t, db)
	c := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, c.login("alpha@ok.test", "correct-horse-alpha").Code)
	return srv, c, db
}

// userIDOf finds an account by e-mail, ignoring case.
func userIDOf(t *testing.T, db *bun.DB, email string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM users WHERE lower(email) = lower(?)`, email).Scan(context.Background(), &id))
	return id
}

func adminCount(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM users WHERE is_admin`).Scan(context.Background(), &n))
	return n
}

func storedPassword(t *testing.T, db *bun.DB, id int64) string {
	t.Helper()
	var hash string
	require.NoError(t, db.NewRaw(`SELECT password FROM users WHERE id = ?`, id).Scan(context.Background(), &hash))
	return hash
}

// createUser posts the create form as the signed-in administrator and returns the new account's id.
func createUser(t *testing.T, c *client, db *bun.DB, name, email, password string, admin bool) int64 {
	t.Helper()
	form := url.Values{"csrf_token": {c.csrf("/admin/users/new")}, "name": {name}, "email": {email}, "password": {password}}
	if admin {
		form.Set("is_admin", "1")
	}
	rec := c.send(http.MethodPost, "/admin/users", form, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	return userIDOf(t, db, email)
}

// updateUser posts the card form. Leave is_admin out to demote; leave password empty to keep it.
func updateUser(c *client, id int64, name, email string, admin bool, password string) *httptest.ResponseRecorder {
	form := url.Values{"csrf_token": {c.csrf(userPath(id))}, "name": {name}, "email": {email}, "password": {password}}
	if admin {
		form.Set("is_admin", "1")
	}
	return c.send(http.MethodPost, userPath(id), form, nil)
}

func TestUsersListAndCardShowAccountsWithoutHashes(t *testing.T) {
	_, c, db := usersSession(t)
	id := userIDOf(t, db, "alpha@ok.test")

	list := c.send(http.MethodGet, "/admin/users", nil, nil)
	require.Equal(t, http.StatusOK, list.Code)
	body := list.Body.String()
	assert.Contains(t, body, `id="users"`, "the list is a DataTables table")
	assert.Contains(t, body, `/admin/assets/app.js`)
	assert.Contains(t, body, `data-datatable`)
	assert.Contains(t, body, `<th data-orderable="false">Details</th>`, "the action column is not sortable")
	assert.NotContains(t, body, `users.js`)
	assert.Contains(t, body, "alpha@ok.test")
	assert.NotContains(t, body, "$2a$", "no password hash is shown")

	card := c.send(http.MethodGet, userPath(id), nil, nil)
	require.Equal(t, http.StatusOK, card.Code)
	assert.Contains(t, card.Body.String(), `name="password"`)
	assert.NotContains(t, card.Body.String(), "$2a$")
	assert.Contains(t, c.send(http.MethodGet, "/admin/", nil, nil).Body.String(), `href="/admin/users"`, "navigation link")
}

func TestUserCreateHashesThePasswordAndRefusesBadInput(t *testing.T) {
	_, c, db := usersSession(t)
	id := createUser(t, c, db, "New Writer", "New@Ok.Test", "long-enough-pass", true)

	assert.Equal(t, "New@Ok.Test", func() string {
		var email string
		require.NoError(t, db.NewRaw(`SELECT email FROM users WHERE id = ?`, id).Scan(context.Background(), &email))
		return email
	}(), "the e-mail is stored as typed")
	hash := storedPassword(t, db, id)
	assert.True(t, strings.HasPrefix(hash, "$2a$"))
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte("long-enough-pass")))

	// Logging in uses the address ignoring case, and the new administrator can sign in.
	login := newClient(t, c.h).login("new@ok.test", "long-enough-pass")
	assert.Equal(t, http.StatusSeeOther, login.Code)

	duplicate := c.send(http.MethodPost, "/admin/users", url.Values{"csrf_token": {c.csrf("/admin/users/new")},
		"name": {"Other"}, "email": {"NEW@ok.test"}, "password": {"another-long-pass"}}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, duplicate.Code)
	assert.Contains(t, duplicate.Body.String(), msgUserEmailTaken, "the e-mail is unique ignoring case")

	short := c.send(http.MethodPost, "/admin/users", url.Values{"csrf_token": {c.csrf("/admin/users/new")},
		"name": {"Short"}, "email": {"short@ok.test"}, "password": {"short"}}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, short.Code)
	assert.Contains(t, short.Body.String(), "between 12 and 72 bytes")

	none := c.send(http.MethodPost, "/admin/users", url.Values{"csrf_token": {c.csrf("/admin/users/new")},
		"name": {"Nopass"}, "email": {"nopass@ok.test"}}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, none.Code)
	assert.Contains(t, none.Body.String(), msgUserPasswordEmpty)
}

func TestUserEditWithoutPasswordKeepsTheHash(t *testing.T) {
	_, c, db := usersSession(t)
	id := createUser(t, c, db, "Writer", "writer@ok.test", "first-password-1", false)
	before := storedPassword(t, db, id)

	rec := updateUser(c, id, "Renamed Writer", "writer@ok.test", false, "")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, before, storedPassword(t, db, id), "an empty password field keeps the stored hash")

	var name string
	require.NoError(t, db.NewRaw(`SELECT name FROM users WHERE id = ?`, id).Scan(context.Background(), &name))
	assert.Equal(t, "Renamed Writer", name)
}

func TestPasswordChangeLogsInWithTheNewPasswordOnly(t *testing.T) {
	srv, c, db := usersSession(t)
	id := createUser(t, c, db, "Changer", "changer@ok.test", "old-password-123", true)

	rec := updateUser(c, id, "Changer", "changer@ok.test", true, "new-password-456")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	assert.Equal(t, http.StatusUnauthorized, newClient(t, srv.Handler()).login("changer@ok.test", "old-password-123").Code)
	assert.Equal(t, http.StatusSeeOther, newClient(t, srv.Handler()).login("changer@ok.test", "new-password-456").Code)

	// A valid password on an account without admin rights is refused by login itself.
	plain := createUser(t, c, db, "Plain", "plain@ok.test", "plain-password-123", false)
	assert.Equal(t, http.StatusUnauthorized, newClient(t, srv.Handler()).login("plain@ok.test", "plain-password-123").Code)
	assert.Positive(t, plain)
}

func TestUserEmailChangeRefusesAnotherAccountsAddress(t *testing.T) {
	_, c, db := usersSession(t)
	id := createUser(t, c, db, "Writer", "writer@ok.test", "first-password-1", false)
	createUser(t, c, db, "Other", "other@ok.test", "second-password-2", false)

	rec := updateUser(c, id, "Writer", "OTHER@ok.test", false, "")
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), msgUserEmailTaken)
	var email string
	require.NoError(t, db.NewRaw(`SELECT email FROM users WHERE id = ?`, id).Scan(context.Background(), &email))
	assert.Equal(t, "writer@ok.test", email, "a refused change stores nothing")
}

func TestAdministratorIsProtectedFromHerOwnDemotionAndDeletion(t *testing.T) {
	_, c, db := usersSession(t)
	self := userIDOf(t, db, "alpha@ok.test")

	rec := updateUser(c, self, "Alpha", "alpha@ok.test", false, "")
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), msgUsersSelf)
	assert.Equal(t, int64(1), adminCount(t, db), "the demotion did not happen")

	// Ordinary edits of the own account still work.
	rec = updateUser(c, self, "Alpha Renamed", "alpha@ok.test", true, "")
	assert.Equal(t, http.StatusSeeOther, rec.Code)

	confirm := c.send(http.MethodGet, userPath(self)+"/delete", nil, nil)
	assert.Contains(t, confirm.Body.String(), "your own account")
	assert.NotContains(t, confirm.Body.String(), "btn-danger", "no delete button for the own account")
	rec = c.send(http.MethodPost, userPath(self)+"/delete", url.Values{"csrf_token": {c.csrf(userPath(self))}}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), msgUsersSelf)
	assert.Equal(t, self, userIDOf(t, db, "alpha@ok.test"), "the own account still exists")
}

// Two administrators demote each other at the same time. Without the lock both checks would see the other one as
// present, and both demotions would pass, leaving the blog with no administrator. Exactly one may pass.
func TestLastAdministratorIsProtectedUnderConcurrentDemotions(t *testing.T) {
	srv, cA, db := usersSession(t)
	bID := createUser(t, cA, db, "Bravo", "bravo@ok.test", "correct-horse-bravo", true)
	aID := userIDOf(t, db, "alpha@ok.test")
	cB := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, cB.login("bravo@ok.test", "correct-horse-bravo").Code)

	// Tokens are read before the requests start: a GET inside a goroutine could not fail the test.
	tokA := cA.csrf(userPath(bID))
	tokB := cB.csrf(userPath(aID))
	demote := func(c *client, target int64, tok, name, email string) *httptest.ResponseRecorder {
		return c.send(http.MethodPost, userPath(target),
			url.Values{"csrf_token": {tok}, "name": {name}, "email": {email}, "password": {""}}, nil)
	}

	start := make(chan struct{})
	results := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		results[0] = demote(cA, bID, tokA, "Bravo", "bravo@ok.test")
	}()
	go func() {
		defer wg.Done()
		<-start
		results[1] = demote(cB, aID, tokB, "Alpha", "alpha@ok.test")
	}()
	close(start)
	wg.Wait()

	passed := 0
	for _, rec := range results {
		if strings.Contains(rec.Header().Get("Location"), "saved=1") {
			passed++
		}
	}
	assert.Equal(t, 1, passed, "exactly one demotion passes; the other is refused or finds its session revoked")
	assert.Equal(t, int64(1), adminCount(t, db), "one administrator is left")
}

func TestDeleteWithReassignmentMovesAuthorshipAndKeepsCommentText(t *testing.T) {
	_, c, db := usersSession(t)
	ctx := context.Background()
	aID := userIDOf(t, db, "alpha@ok.test")
	writer := createUser(t, c, db, "Writer", "writer@ok.test", "first-password-1", false)
	post := insertLegacyPost(t, db, "writer-post", "Writer post", "<p>w</p>", writer)
	_, err := db.NewRaw(`INSERT INTO portfolios (title, slug, user_id, created_at, updated_at)
		VALUES ('Portfolio', 'writer-portfolio', ?, now(), now())`, writer).Exec(ctx)
	require.NoError(t, err)
	_, err = db.NewRaw(`INSERT INTO comments (author_name, text, user_id, post_id, status, created_at, updated_at)
		VALUES ('Reader', 'hello', ?, ?, 1, now(), now())`, writer, post).Exec(ctx)
	require.NoError(t, err)

	confirm := c.send(http.MethodGet, userPath(writer)+"/delete", nil, nil).Body.String()
	assert.Contains(t, confirm, "Articles: 1")
	assert.Contains(t, confirm, "Portfolio: 1")
	assert.Contains(t, confirm, "Comments written using this account: 1")
	assert.Contains(t, confirm, `name="reassign_to"`)
	assert.Contains(t, confirm, "Articles and portfolio entries will be assigned to the selected user.")

	// Without a new owner the delete is refused and nothing changes.
	rec := c.send(http.MethodPost, userPath(writer)+"/delete", url.Values{"csrf_token": {c.csrf(userPath(writer))}}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), msgUserReassign)
	assert.Equal(t, writer, userIDOf(t, db, "writer@ok.test"))

	rec = c.send(http.MethodPost, userPath(writer)+"/delete", url.Values{
		"csrf_token": {c.csrf(userPath(writer))}, "reassign_to": {strconv.FormatInt(aID, 10)}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	var gone bool
	require.NoError(t, db.NewRaw(`SELECT NOT EXISTS (SELECT 1 FROM users WHERE id = ?)`, writer).Scan(ctx, &gone))
	assert.True(t, gone, "the account is deleted")

	var postOwner, portfolioOwner int64
	require.NoError(t, db.NewRaw(`SELECT user_id FROM posts WHERE id = ?`, post).Scan(ctx, &postOwner))
	require.NoError(t, db.NewRaw(`SELECT user_id FROM portfolios WHERE slug = 'writer-portfolio'`).Scan(ctx, &portfolioOwner))
	assert.Equal(t, aID, postOwner, "the article moves to the chosen account")
	assert.Equal(t, aID, portfolioOwner, "the portfolio moves to the chosen account")

	var detached int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM comments WHERE post_id = ? AND user_id IS NULL AND author_name = 'Reader' AND text = 'hello'`,
		post).Scan(ctx, &detached))
	assert.Equal(t, int64(1), detached, "the comment loses the account link (NULL) and keeps its author name and text")
}

func TestDeletingAnAuthorlessAccountNeedsNoReassignment(t *testing.T) {
	_, c, db := usersSession(t)
	id := createUser(t, c, db, "Lonely", "lonely@ok.test", "first-password-1", false)
	rec := c.send(http.MethodPost, userPath(id)+"/delete", url.Values{"csrf_token": {c.csrf(userPath(id))}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	assert.Equal(t, "/admin/users?deleted=1", rec.Header().Get("Location"))
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM users WHERE id = ?`, id).Scan(context.Background(), &n))
	assert.Zero(t, n)
}

// A demoted or deleted account loses its open session on its next request: requireAdmin checks is_admin each time.
func TestDemotionAndDeletionEndOpenSessions(t *testing.T) {
	srv, c, db := usersSession(t)
	bravo := createUser(t, c, db, "Bravo", "bravo@ok.test", "correct-horse-bravo", true)
	cB := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, cB.login("bravo@ok.test", "correct-horse-bravo").Code)
	require.Equal(t, http.StatusOK, cB.send(http.MethodGet, "/admin/", nil, nil).Code)

	rec := updateUser(c, bravo, "Bravo", "bravo@ok.test", false, "")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	after := cB.send(http.MethodGet, "/admin/", nil, nil)
	assert.Equal(t, http.StatusSeeOther, after.Code, "a demoted account is sent to sign-in")
	assert.Equal(t, "/admin/login", after.Header().Get("Location"))

	deleted := createUser(t, c, db, "Delta", "delta@ok.test", "correct-horse-delta", true)
	cD := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, cD.login("delta@ok.test", "correct-horse-delta").Code)
	rec = c.send(http.MethodPost, userPath(deleted)+"/delete", url.Values{"csrf_token": {c.csrf(userPath(deleted))}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	gone := cD.send(http.MethodGet, "/admin/", nil, nil)
	assert.Equal(t, "/admin/login", gone.Header().Get("Location"), "a deleted account loses its session")
}

func TestUsersAuthorizationAndCSRF(t *testing.T) {
	srv, c, db := usersSession(t)
	id := createUser(t, c, db, "Guarded", "guarded@ok.test", "first-password-1", false)
	before := userCount(t, db)

	anon := newClient(t, srv.Handler())
	for _, p := range []string{"/admin/users", "/admin/users/new", userPath(id), userPath(id) + "/delete"} {
		rec := anon.send(http.MethodGet, p, nil, nil)
		assert.Equal(t, http.StatusSeeOther, rec.Code, p)
		assert.Equal(t, "/admin/login", rec.Header().Get("Location"), p)
	}

	create := c.send(http.MethodPost, "/admin/users", url.Values{"csrf_token": {"wrong"}, "name": {"X"},
		"email": {"x@ok.test"}, "password": {"another-long-pass"}}, nil)
	assert.Equal(t, http.StatusForbidden, create.Code)
	update := updateUser(c, id, "Changed", "guarded@ok.test", false, "")
	assert.Equal(t, http.StatusSeeOther, update.Code, "a valid update still works")
	badUpdate := c.send(http.MethodPost, userPath(id), url.Values{"csrf_token": {"wrong"}, "name": {"Hacked"},
		"email": {"guarded@ok.test"}}, nil)
	assert.Equal(t, http.StatusForbidden, badUpdate.Code)
	del := c.send(http.MethodPost, userPath(id)+"/delete", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, del.Code)

	assert.Equal(t, before, userCount(t, db), "refused requests create and delete nothing")
	assert.Equal(t, "Changed", userName(t, db, id), "the refused update changed nothing")
}

func userCount(t *testing.T, db *bun.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.NewRaw(`SELECT count(*) FROM users`).Scan(context.Background(), &n))
	return n
}

func userName(t *testing.T, db *bun.DB, id int64) string {
	t.Helper()
	var name string
	require.NoError(t, db.NewRaw(`SELECT name FROM users WHERE id = ?`, id).Scan(context.Background(), &name))
	return name
}

package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"

	"api-go/internal/article"
)

// Accounts of the blog. Only is_admin grants access, and requireAdmin checks it on every request, so demoting or
// deleting an account ends its open sessions on the next request. status is stored as the PHP form stored it; nothing
// in this code reads it for access.

// usersLockKey serializes every change to users, so two requests cannot both pass the last-administrator check.
const usersLockKey = article.UsersLockKey

const (
	msgUserName          = "Enter a name (up to 255 characters)."
	msgUserEmail         = "Enter a valid email address."
	msgUserEmailTaken    = "This email address is already in use."
	msgUserPasswordEmpty = "Enter a password."
	msgUsersSelf         = "You cannot remove your own admin access or delete your account."
	msgUsersNoAdmin      = "You cannot remove or delete the last administrator."
	msgUserReassign      = "Choose a user to receive the articles and portfolio entries."
	msgUserReassignGone  = "The selected replacement author was not found."
)

var errUserRefused = errors.New("admin: user change refused")

// userColumns are the list and card columns. posts counts the articles the account wrote.
const userColumns = `u.id, u.name, u.email, u.is_admin, u.status, (SELECT count(*) FROM posts p WHERE p.user_id = u.id) AS posts`

// userRow is one account.
type userRow struct {
	ID      int64  `bun:"id"`
	Name    string `bun:"name"`
	Email   string `bun:"email"`
	IsAdmin bool   `bun:"is_admin"`
	Status  int    `bun:"status"`
	Posts   int64  `bun:"posts"`
}

// userInput is what the form posted. Checkboxes are on only when they were sent as 1.
type userInput struct {
	name     string
	email    string
	password string
	reassign string
	isAdmin  bool
	status   bool
}

func userInputFrom(r *http.Request) userInput {
	return userInput{
		name:     r.PostForm.Get("name"),
		email:    r.PostForm.Get("email"),
		password: r.PostForm.Get("password"),
		reassign: r.PostForm.Get("reassign_to"),
		isAdmin:  r.PostForm.Get("is_admin") == "1",
		status:   r.PostForm.Get("status") == "1",
	}
}

// checkUserFields checks what needs no database: the name, the e-mail format and the password length. An empty
// password keeps the current one on an existing account, and is required on a new one.
func checkUserFields(in userInput, create bool) (name, email string, issues []article.Issue) {
	name = strings.TrimSpace(in.name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 255 {
		issues = append(issues, article.Issue{Path: "/name", Message: msgUserName})
	}
	email, err := normalizeEmail(in.email)
	if err != nil {
		issues = append(issues, article.Issue{Path: "/email", Message: msgUserEmail})
	}
	switch n := len(in.password); {
	case in.password == "" && create:
		issues = append(issues, article.Issue{Path: "/password", Message: msgUserPasswordEmpty})
	case in.password != "" && (n < minBootstrapPassword || n > maxPasswordBytes):
		issues = append(issues, article.Issue{Path: "/password",
			Message: fmt.Sprintf("Password must be between %d and %d bytes.", minBootstrapPassword, maxPasswordBytes)})
	}
	return name, email, issues
}

// statusValue stores the checkbox as the PHP form did: 1 when ticked, 0 otherwise.
func statusValue(on bool) int {
	if on {
		return 1
	}
	return 0
}

// lockUsers takes the users lock until the transaction ends.
func lockUsers(ctx context.Context, tx bun.Tx) error {
	_, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, usersLockKey).Exec(ctx)
	return err
}

// lockUser reads an account for update. The caller holds the users lock.
func lockUser(ctx context.Context, tx bun.Tx, id int64) (userRow, error) {
	var row userRow
	err := tx.NewRaw(`SELECT id, name, email, is_admin, status FROM users WHERE id = ? FOR UPDATE`, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return row, article.ErrNotFound
	}
	return row, err
}

// emailTaken reports whether another account has the address, ignoring case.
func emailTaken(ctx context.Context, db rawer, email string, exceptID int64) (bool, error) {
	var taken bool
	err := db.NewRaw(`SELECT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower(?) AND id <> ?)`,
		email, exceptID).Scan(ctx, &taken)
	return taken, err
}

// countOtherAdmins counts the administrators other than id. The caller holds the users lock.
func countOtherAdmins(ctx context.Context, tx bun.Tx, id int64) (int64, error) {
	var n int64
	err := tx.NewRaw(`SELECT count(*) FROM users WHERE is_admin AND id <> ?`, id).Scan(ctx, &n)
	return n, err
}

// actorID is the signed-in administrator.
func (s *Server) actorID(ctx context.Context) int64 {
	return int64(s.sessions.GetInt(ctx, sessionUserKey))
}

func userPath(id int64) string {
	return "/admin/users/" + strconv.FormatInt(id, 10)
}

// usersPage is the page model of the list.
type usersPage struct {
	Title   string
	CSRF    string
	Message string
	Rows    []userRow
}

// userFormPage is the page model of the create form and of an account card.
type userFormPage struct {
	Title   string
	CSRF    string
	ID      int64
	Name    string
	Email   string
	IsAdmin bool
	Status  bool
	Self    bool
	Posts   int64
	Issues  []article.Issue
	Message string
}

// userDeletePage is the page model of the delete confirmation.
type userDeletePage struct {
	Title      string
	CSRF       string
	ID         int64
	Name       string
	Self       bool
	Posts      int64
	Portfolios int64
	Comments   int64
	Reassign   []option
	Issues     []article.Issue
	Message    string
}

// userLoadFailed answers a request about one account.
func (s *Server) userLoadFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, article.ErrNotFound) {
		http.Error(w, "User not found.", http.StatusNotFound)
		return
	}
	s.log.Error("user request failed")
	http.Error(w, msgInternal, http.StatusInternalServerError)
}

// usersList shows every account with its article count. DataTables sorts and searches on the client.
func (s *Server) usersList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var rows []userRow
	if err := s.db.NewRaw(`SELECT `+userColumns+` FROM users u ORDER BY u.id`).Scan(ctx, &rows); err != nil {
		s.log.Error("users list failed")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	page := usersPage{Title: "Users", CSRF: s.csrfToken(ctx), Rows: rows}
	if r.URL.Query().Get("deleted") == "1" {
		page.Message = "User deleted."
	}
	s.renderPage(w, http.StatusOK, "users.html", page)
}

func (s *Server) userNew(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, http.StatusOK, "user_form.html",
		userFormPage{Title: "New user", CSRF: s.csrfToken(r.Context())})
}

// userFormRefused shows the form again with the typed values and the reasons.
func (s *Server) userFormRefused(ctx context.Context, w http.ResponseWriter, status int, draft userFormPage,
	issues []article.Issue, msg string) {
	draft.CSRF = s.csrfToken(ctx)
	draft.Issues = issues
	draft.Message = msg
	s.renderPage(w, status, "user_form.html", draft)
}

// userCreate adds an account. The e-mail is unique ignoring case; the password is hashed with bcrypt.
func (s *Server) userCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !readForm(w, r) {
		return
	}
	in := userInputFrom(r)
	draft := userFormPage{Title: "New user", Name: in.name, Email: in.email, IsAdmin: in.isAdmin, Status: in.status}
	if !s.csrfOK(r) {
		s.userFormRefused(ctx, w, http.StatusForbidden, draft, nil, msgCSRF)
		return
	}
	name, email, issues := checkUserFields(in, true)
	if len(issues) > 0 {
		s.userFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues, "")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.password), bcrypt.DefaultCost)
	if err != nil {
		s.log.Error("password hash failed")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}

	var id int64
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockUsers(ctx, tx); err != nil {
			return err
		}
		taken, err := emailTaken(ctx, tx, email, 0)
		if err != nil {
			return err
		}
		if taken {
			issues = append(issues, article.Issue{Path: "/email", Message: msgUserEmailTaken})
			return errUserRefused
		}
		return tx.NewRaw(`INSERT INTO users (name, email, password, is_admin, status, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, now(), now()) RETURNING id`,
			name, email, string(hash), in.isAdmin, statusValue(in.status)).Scan(ctx, &id)
	})
	if errors.Is(err, errUserRefused) {
		s.userFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues, "")
		return
	}
	if err != nil {
		s.log.Error("user not created")
		http.Error(w, msgInternal, http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, userPath(id)+"?saved=1", http.StatusSeeOther)
}

// userCard shows one account for editing.
func (s *Server) userCard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var row userRow
	err := s.db.NewRaw(`SELECT `+userColumns+` FROM users u WHERE u.id = ?`, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		s.userLoadFailed(w, article.ErrNotFound)
		return
	}
	if err != nil {
		s.userLoadFailed(w, err)
		return
	}
	page := userFormPage{Title: row.Name, CSRF: s.csrfToken(ctx), ID: id, Name: row.Name, Email: row.Email,
		IsAdmin: row.IsAdmin, Status: row.Status == 1, Self: id == s.actorID(ctx), Posts: row.Posts}
	if r.URL.Query().Get("saved") == "1" {
		page.Message = "Saved."
	}
	s.renderPage(w, http.StatusOK, "user_form.html", page)
}

// userUpdate saves an account. An empty password keeps the stored hash. A demotion is refused for the signed-in
// administrator and for the last remaining administrator.
func (s *Server) userUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	in := userInputFrom(r)
	actor := s.actorID(ctx)
	draft := userFormPage{Title: in.name, ID: id, Name: in.name, Email: in.email, IsAdmin: in.isAdmin, Status: in.status,
		Self: id == actor}
	if !s.csrfOK(r) {
		s.userFormRefused(ctx, w, http.StatusForbidden, draft, nil, msgCSRF)
		return
	}
	name, email, issues := checkUserFields(in, false)
	if len(issues) > 0 {
		s.userFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues, "")
		return
	}
	var hash []byte
	if in.password != "" {
		var err error
		if hash, err = bcrypt.GenerateFromPassword([]byte(in.password), bcrypt.DefaultCost); err != nil {
			s.log.Error("password hash failed")
			http.Error(w, msgInternal, http.StatusInternalServerError)
			return
		}
	}

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockUsers(ctx, tx); err != nil {
			return err
		}
		cur, err := lockUser(ctx, tx, id)
		if err != nil {
			return err
		}
		taken, err := emailTaken(ctx, tx, email, id)
		if err != nil {
			return err
		}
		if taken {
			issues = append(issues, article.Issue{Path: "/email", Message: msgUserEmailTaken})
		}
		if cur.IsAdmin && !in.isAdmin {
			if id == actor {
				issues = append(issues, article.Issue{Path: "/is_admin", Message: msgUsersSelf})
			} else if others, err := countOtherAdmins(ctx, tx, id); err != nil {
				return err
			} else if others == 0 {
				issues = append(issues, article.Issue{Path: "/is_admin", Message: msgUsersNoAdmin})
			}
		}
		if len(issues) > 0 {
			return errUserRefused
		}
		if hash == nil {
			_, err = tx.NewRaw(`UPDATE users SET name = ?, email = ?, is_admin = ?, status = ?, updated_at = now()
				WHERE id = ?`, name, email, in.isAdmin, statusValue(in.status), id).Exec(ctx)
		} else {
			_, err = tx.NewRaw(`UPDATE users SET name = ?, email = ?, is_admin = ?, status = ?, password = ?,
				updated_at = now() WHERE id = ?`, name, email, in.isAdmin, statusValue(in.status), string(hash), id).Exec(ctx)
		}
		return err
	})
	switch {
	case err == nil:
		http.Redirect(w, r, userPath(id)+"?saved=1", http.StatusSeeOther)
	case errors.Is(err, errUserRefused):
		s.userFormRefused(ctx, w, http.StatusUnprocessableEntity, draft, issues, "")
	default:
		s.userLoadFailed(w, err)
	}
}

// userDeletePageFor loads what the delete page shows: the account, its authored items, and the accounts that could take
// over the articles and portfolios.
func (s *Server) userDeletePageFor(ctx context.Context, id int64) (userDeletePage, error) {
	var row userRow
	err := s.db.NewRaw(`SELECT `+userColumns+` FROM users u WHERE u.id = ?`, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return userDeletePage{}, article.ErrNotFound
	}
	if err != nil {
		return userDeletePage{}, err
	}
	var counts struct {
		Portfolios int64 `bun:"portfolios"`
		Comments   int64 `bun:"comments"`
	}
	err = s.db.NewRaw(`SELECT (SELECT count(*) FROM portfolios WHERE user_id = ?) AS portfolios,
		(SELECT count(*) FROM comments WHERE user_id = ?) AS comments`, id, id).Scan(ctx, &counts)
	if err != nil {
		return userDeletePage{}, err
	}
	var others []optionRow
	if err := s.db.NewRaw(`SELECT id, name AS label FROM users WHERE id <> ? ORDER BY name, id`, id).Scan(ctx, &others); err != nil {
		return userDeletePage{}, err
	}
	return userDeletePage{Title: "Delete user", CSRF: "", ID: id, Name: row.Name, Self: id == s.actorID(ctx),
		Posts: row.Posts, Portfolios: counts.Portfolios, Comments: counts.Comments,
		Reassign: pick(others, func(int64) bool { return false })}, nil
}

func (s *Server) userDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	page, err := s.userDeletePageFor(ctx, id)
	if err != nil {
		s.userLoadFailed(w, err)
		return
	}
	page.CSRF = s.csrfToken(ctx)
	s.renderPage(w, http.StatusOK, "user_delete.html", page)
}

// userDelete removes an account in one transaction. Articles and portfolios it wrote go to the chosen account first;
// comments keep their text and lose the account link, since they may have been anonymous. The signed-in administrator
// and the last administrator cannot be deleted.
func (s *Server) userDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := legacyID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	in := userInputFrom(r)
	target, _ := strconv.ParseInt(in.reassign, 10, 64)
	actor := s.actorID(ctx)
	if !s.csrfOK(r) {
		s.userDeleteRefused(ctx, w, http.StatusForbidden, id, nil, msgCSRF)
		return
	}

	var issues []article.Issue
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockUsers(ctx, tx); err != nil {
			return err
		}
		cur, err := lockUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if id == actor {
			issues = append(issues, article.Issue{Path: "/id", Message: msgUsersSelf})
		} else if cur.IsAdmin {
			others, err := countOtherAdmins(ctx, tx, id)
			if err != nil {
				return err
			}
			if others == 0 {
				issues = append(issues, article.Issue{Path: "/id", Message: msgUsersNoAdmin})
			}
		}

		var posts, portfolios int64
		if err := tx.NewRaw(`SELECT (SELECT count(*) FROM posts WHERE user_id = ?),
			(SELECT count(*) FROM portfolios WHERE user_id = ?)`, id, id).Scan(ctx, &posts, &portfolios); err != nil {
			return err
		}
		if posts+portfolios > 0 {
			switch target {
			case 0, id:
				issues = append(issues, article.Issue{Path: "/reassign_to", Message: msgUserReassign})
			default:
				var exists bool
				if err := tx.NewRaw(`SELECT EXISTS (SELECT 1 FROM users WHERE id = ?)`, target).Scan(ctx, &exists); err != nil {
					return err
				}
				if !exists {
					issues = append(issues, article.Issue{Path: "/reassign_to", Message: msgUserReassignGone})
				}
			}
		}
		if len(issues) > 0 {
			return errUserRefused
		}

		if posts > 0 {
			if _, err := tx.NewRaw(`UPDATE posts SET user_id = ? WHERE user_id = ?`, target, id).Exec(ctx); err != nil {
				return err
			}
		}
		if portfolios > 0 {
			if _, err := tx.NewRaw(`UPDATE portfolios SET user_id = ? WHERE user_id = ?`, target, id).Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.NewRaw(`UPDATE comments SET user_id = NULL WHERE user_id = ?`, id).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewRaw(`DELETE FROM users WHERE id = ?`, id).Exec(ctx)
		return err
	})
	switch {
	case err == nil:
		http.Redirect(w, r, "/admin/users?deleted=1", http.StatusSeeOther)
	case errors.Is(err, errUserRefused):
		s.userDeleteRefused(ctx, w, http.StatusUnprocessableEntity, id, issues, "")
	default:
		s.userLoadFailed(w, err)
	}
}

// userDeleteRefused shows the delete page again with the reasons.
func (s *Server) userDeleteRefused(ctx context.Context, w http.ResponseWriter, status int, id int64,
	issues []article.Issue, msg string) {
	page, err := s.userDeletePageFor(ctx, id)
	if err != nil {
		s.userLoadFailed(w, err)
		return
	}
	page.CSRF = s.csrfToken(ctx)
	page.Issues = issues
	page.Message = msg
	s.renderPage(w, status, "user_delete.html", page)
}

package admin

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPasswordResetRevokesExistingSession(t *testing.T) {
	_, c, db := usersSession(t)
	other := newClient(t, c.h)
	require.Equal(t, http.StatusSeeOther, other.login("alpha@ok.test", "correct-horse-alpha").Code)
	id := userIDOf(t, db, "alpha@ok.test")
	require.Equal(t, http.StatusSeeOther, updateUser(c, id, "alpha", "alpha@ok.test", true, "new-long-password-123").Code)
	require.Equal(t, http.StatusSeeOther, other.send(http.MethodGet, "/admin/", nil, nil).Code)
}

func TestLegacySaveRejectsDeletedAuthorAfterValidation(t *testing.T) {
	s, c, db := usersSession(t)
	author := createUser(t, c, db, "writer", "probe@example.test", "long-password-probe", false)
	vals := map[string]string{}
	for _, p := range legacyFields(c.csrf("/admin/posts/new"), author, "Review stale author", "<p>Text</p>") {
		vals[p.name] = p.value
	}
	v, issues, err := s.legacyCheck(context.Background(), nil, legacyInput{vals: vals})
	require.NoError(t, err)
	require.Empty(t, issues)
	r := c.send(http.MethodPost, userPath(author)+"/delete", url.Values{"csrf_token": {c.csrf(userPath(author) + "/delete")}}, nil)
	require.Equal(t, http.StatusSeeOther, r.Code)
	_, _, err = s.writeLegacy(context.Background(), nil, v, nil)
	require.Error(t, err, "stale validated author must not be written")
}

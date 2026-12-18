package admin

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModularSharedMetadata(t *testing.T) {
	c, db, actor := editorSession(t)
	ctx := context.Background()
	id := createArticle(t, c, "shared-meta")
	require.Equal(t, http.StatusSeeOther, saveRU(c, id, "Content stays", editorDoc).StatusCode)
	author := createUser(t, c, db, "Writer", "writer-meta@example.test", "long-password-meta", false)
	var category, tag int64
	require.NoError(t, db.NewRaw(`INSERT INTO categories(title,slug) VALUES('Category','category') RETURNING id`).Scan(ctx, &category))
	require.NoError(t, db.NewRaw(`INSERT INTO tags(title,slug) VALUES('Tag','tag') RETURNING id`).Scan(ctx, &tag))
	path := articlePath(id, "ru")
	token := c.csrf(path)
	var before string
	require.NoError(t, db.NewRaw(`SELECT document::text FROM post_locales WHERE post_id=?`, id).Scan(ctx, &before))
	fields := url.Values{"csrf_token": {token}, "author_id": {strconv.FormatInt(author, 10)}, "category_id": {strconv.FormatInt(category, 10)}, "tag_id": {strconv.FormatInt(tag, 10)}, "is_featured": {"1"}}
	r := c.send(http.MethodPost, path+"/metadata", fields, nil)
	require.Equal(t, http.StatusSeeOther, r.Code, r.Body.String())
	var gotAuthor, gotCategory int64
	var featured bool
	require.NoError(t, db.NewRaw(`SELECT user_id,category_id,is_featured FROM posts WHERE id=?`, id).Scan(ctx, &gotAuthor, &gotCategory, &featured))
	require.Equal(t, author, gotAuthor)
	require.Equal(t, category, gotCategory)
	require.True(t, featured)
	var after string
	require.NoError(t, db.NewRaw(`SELECT document::text FROM post_locales WHERE post_id=?`, id).Scan(ctx, &after))
	require.Equal(t, before, after)
	fields.Set("author_id", "999999")
	require.Equal(t, http.StatusUnprocessableEntity, c.send(http.MethodPost, path+"/metadata", fields, nil).Code)
	fields.Set("author_id", strconv.FormatInt(actor, 10))
	fields.Set("category_id", "")
	fields.Del("tag_id")
	fields.Del("is_featured")
	require.Equal(t, http.StatusSeeOther, c.send(http.MethodPost, path+"/metadata", fields, nil).Code)
	var cleared bool
	require.NoError(t, db.NewRaw(`SELECT category_id IS NULL AND NOT is_featured AND NOT EXISTS(SELECT 1 FROM post_tags WHERE post_id=?) FROM posts WHERE id=?`, id, id).Scan(ctx, &cleared))
	require.True(t, cleared)
	fields.Set("csrf_token", "bad")
	require.Equal(t, http.StatusForbidden, c.send(http.MethodPost, path+"/metadata", fields, nil).Code)
}

func TestModularDeleteWithRelations(t *testing.T) {
	c, db, actor := editorSession(t)
	ctx := context.Background()
	id := createArticle(t, c, "delete-modular")
	other := createArticle(t, c, "keep-modular")
	require.Equal(t, http.StatusSeeOther, saveRU(c, id, "Remove me", editorDoc).StatusCode)
	_, err := db.NewRaw(`INSERT INTO post_locales(post_id,locale,schema_version,title,summary,document) VALUES(?,'en',1,'English','summary',CAST(? AS jsonb))`, id, `{"schema_version":1,"locale":"en","blocks":[]}`).Exec(ctx)
	require.NoError(t, err)
	_, err = db.NewRaw(`INSERT INTO comments(text,post_id,user_id) VALUES('comment',?,?)`, id, actor).Exec(ctx)
	require.NoError(t, err)
	_, err = db.NewRaw(`INSERT INTO posts_likes(post_id) VALUES(?)`, id).Exec(ctx)
	require.NoError(t, err)
	_, err = db.NewRaw(`INSERT INTO post_tags(post_id,tag_id) VALUES(?,123)`, id).Exec(ctx)
	require.NoError(t, err)
	path := articlePath(id, "ru") + "/delete"
	r := c.send(http.MethodGet, path, nil, nil)
	require.Equal(t, http.StatusOK, r.Code, r.Body.String())
	require.Equal(t, http.StatusForbidden, c.send(http.MethodPost, path, url.Values{"csrf_token": {"bad"}}, nil).Code)
	r = c.send(http.MethodPost, path, url.Values{"csrf_token": {c.csrf(path)}}, nil)
	require.Equal(t, http.StatusSeeOther, r.Code, r.Body.String())
	var n int
	for _, table := range []string{"post_locales", "post_tags", "posts_likes", "comments"} {
		require.NoError(t, db.NewRaw(`SELECT count(*) FROM `+table+` WHERE post_id=?`, id).Scan(ctx, &n))
		require.Zero(t, n, table)
	}
	require.False(t, postExists(t, db, id))
	require.True(t, postExists(t, db, other))
}

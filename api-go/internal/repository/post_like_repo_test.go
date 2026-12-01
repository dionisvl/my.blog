package repository_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/repository"
	"api-go/internal/repository/testhelper"
)

func TestPostLikeRepository_ToggleSameIP(t *testing.T) {
	tdb := testhelper.NewTestDB(t)
	tdb.Truncate(t, "post_tags", "posts_likes", "comments", "posts", "users", "categories")

	ctx := context.Background()
	userID := insertUser(t, tdb, "like-author@test.com")
	postID := insertPost(t, tdb, "Like target", "like-target", false, userID)

	repo := repository.NewPostLikeRepository(tdb.DB)

	liked, err := repo.Toggle(ctx, postID, "127.0.0.1", nil)
	require.NoError(t, err)
	assert.True(t, liked)

	liked, err = repo.Toggle(ctx, postID, "127.0.0.1", nil)
	require.NoError(t, err)
	assert.False(t, liked, "an existing like from the same IP is removed")

	var count int
	err = tdb.SQLDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM posts_likes WHERE post_id = $1", postID).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}

func TestPostLikeRepository_Toggle(t *testing.T) {
	tdb := testhelper.NewTestDB(t)
	tdb.Truncate(t, "post_tags", "posts_likes", "comments", "posts", "users", "categories")

	ctx := context.Background()
	userID := insertUser(t, tdb, "like-author2@test.com")
	postID := insertPost(t, tdb, "Like target 2", "like-target-2", false, userID)
	repo := repository.NewPostLikeRepository(tdb.DB)
	count := func() int {
		var n int
		require.NoError(t, tdb.SQLDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM posts_likes WHERE post_id = $1", postID).Scan(&n))
		return n
	}

	// Concurrent clicks from one IP never leave two likes.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.Toggle(ctx, postID, "203.0.113.7", nil)
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, 0, count(), "an even number of toggles cancels out")

	liked, err := repo.Toggle(ctx, postID, "203.0.113.7", nil)
	require.NoError(t, err)
	assert.True(t, liked)
	liked, err = repo.Toggle(ctx, postID, "198.51.100.9", nil)
	require.NoError(t, err)
	assert.True(t, liked, "another IP likes independently")
	assert.Equal(t, 2, count())

	// A like older than 24 hours stays; a new click adds a fresh one.
	_, err = tdb.SQLDB().ExecContext(ctx, "UPDATE posts_likes SET created_at = now() - interval '2 days' WHERE post_id = $1", postID)
	require.NoError(t, err)
	liked, err = repo.Toggle(ctx, postID, "203.0.113.7", nil)
	require.NoError(t, err)
	assert.True(t, liked)
	assert.Equal(t, 3, count())
}

func TestPostLikeRepository_PostExists(t *testing.T) {
	tdb := testhelper.NewTestDB(t)
	tdb.Truncate(t, "post_tags", "posts_likes", "comments", "posts", "users", "categories")

	ctx := context.Background()
	userID := insertUser(t, tdb, "like-author3@test.com")
	postID := insertPost(t, tdb, "Exists for like", "exists-for-like", false, userID)

	repo := repository.NewPostLikeRepository(tdb.DB)

	exists, err := repo.PostExists(ctx, postID)
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = repo.PostExists(ctx, 99999)
	require.NoError(t, err)
	assert.False(t, exists)
}

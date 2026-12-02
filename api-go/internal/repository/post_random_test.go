package repository_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/repository"
	"api-go/internal/repository/testhelper"
)

func TestPostRepository_FindRandomPublishedSkipsHidden(t *testing.T) {
	tdb := testhelper.NewTestDB(t)
	tdb.Truncate(t, "post_tags", "posts_likes", "comments", "posts", "users", "categories")

	ctx := context.Background()
	repo := repository.NewPostRepository(tdb.DB)

	post, err := repo.FindRandomPublished(ctx)
	require.NoError(t, err)
	assert.Nil(t, post, "no posts")

	userID := insertUser(t, tdb, "random-author@test.com")
	insertPost(t, tdb, "Hidden", "random-hidden", true, userID)
	post, err = repo.FindRandomPublished(ctx)
	require.NoError(t, err)
	assert.Nil(t, post, "a hidden post is not picked")

	insertPost(t, tdb, "Visible", "random-visible", false, userID)
	post, err = repo.FindRandomPublished(ctx)
	require.NoError(t, err)
	require.NotNil(t, post)
	assert.Equal(t, "random-visible", post.Slug)
}

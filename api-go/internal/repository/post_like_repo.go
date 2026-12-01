package repository

import (
	"context"
	"time"

	"github.com/uptrace/bun"

	"api-go/internal/model"
)

type PostLikeRepository interface {
	Create(ctx context.Context, postID int, ip *string, deviceMemory *int) (*model.PostLike, error)
	// DeleteRecentByIP removes this IP's like on the post from the last 24 hours; reports whether one existed.
	DeleteRecentByIP(ctx context.Context, postID int, ip string) (bool, error)
	PostExists(ctx context.Context, postID int) (bool, error)
}

type postLikeRepository struct {
	db *bun.DB
}

func NewPostLikeRepository(db *bun.DB) PostLikeRepository {
	return &postLikeRepository{db: db}
}

func (r *postLikeRepository) Create(ctx context.Context, postID int, ip *string, deviceMemory *int) (*model.PostLike, error) {
	now := time.Now()
	like := &model.PostLike{
		PostID:       postID,
		IP:           ip,
		DeviceMemory: deviceMemory,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	_, err := r.db.NewInsert().Model(like).Exec(ctx)
	if err != nil {
		return nil, err
	}
	return like, nil
}

func (r *postLikeRepository) DeleteRecentByIP(ctx context.Context, postID int, ip string) (bool, error) {
	res, err := r.db.NewDelete().
		TableExpr("posts_likes").
		Where("post_id = ?", postID).
		Where("ip = ?", ip).
		Where("created_at > ?", time.Now().Add(-24*time.Hour)).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (r *postLikeRepository) PostExists(ctx context.Context, postID int) (bool, error) {
	exists, err := r.db.NewSelect().
		TableExpr("posts").
		Where("id = ?", postID).
		Exists(ctx)
	return exists, err
}

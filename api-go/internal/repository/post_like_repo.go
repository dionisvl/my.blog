package repository

import (
	"context"
	"time"

	"github.com/uptrace/bun"

	"api-go/internal/model"
)

type PostLikeRepository interface {
	// Toggle removes this IP's like on the post from the last 24 hours, or adds one; reports whether the post is now liked.
	Toggle(ctx context.Context, postID int, ip string, deviceMemory *int) (bool, error)
	PostExists(ctx context.Context, postID int) (bool, error)
}

type postLikeRepository struct {
	db *bun.DB
}

func NewPostLikeRepository(db *bun.DB) PostLikeRepository {
	return &postLikeRepository{db: db}
}

func (r *postLikeRepository) Toggle(ctx context.Context, postID int, ip string, deviceMemory *int) (bool, error) {
	liked := false
	err := r.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?, hashtext(?))", postID, ip); err != nil {
			return err
		}
		res, err := tx.NewDelete().
			TableExpr("posts_likes").
			Where("post_id = ?", postID).
			Where("ip = ?", ip).
			Where("created_at > ?", time.Now().Add(-24*time.Hour)).
			Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			return nil // unliked
		}
		now := time.Now()
		_, err = tx.NewInsert().Model(&model.PostLike{
			PostID: postID, IP: &ip, DeviceMemory: deviceMemory, CreatedAt: now, UpdatedAt: now,
		}).Exec(ctx)
		liked = err == nil
		return err
	})
	return liked, err
}

func (r *postLikeRepository) PostExists(ctx context.Context, postID int) (bool, error) {
	exists, err := r.db.NewSelect().
		TableExpr("posts").
		Where("id = ?", postID).
		Exists(ctx)
	return exists, err
}

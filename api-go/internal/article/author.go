package article

import (
	"context"

	"github.com/uptrace/bun"
)

// UsersLockKey coordinates author assignment with account deletion and reassignment.
const UsersLockKey = 726349203

// LockAuthor keeps a validated author alive until the transaction commits.
func LockAuthor(ctx context.Context, tx bun.Tx, id int64) error {
	if _, err := tx.NewRaw(`SELECT pg_advisory_xact_lock_shared(?)`, UsersLockKey).Exec(ctx); err != nil {
		return err
	}
	var exists bool
	if err := tx.NewRaw(`SELECT EXISTS(SELECT 1 FROM users WHERE id=?)`, id).Scan(ctx, &exists); err != nil {
		return err
	}
	if !exists {
		return &ValidationError{Issues: []Issue{{Path: "/author_id", Code: "author_missing", Message: "The author no longer exists."}}}
	}
	return nil
}

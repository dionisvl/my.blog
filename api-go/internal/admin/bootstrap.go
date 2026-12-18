package admin

import (
	"context"
	"errors"
	"fmt"

	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"
)

// bootstrapLockKey serializes bootstrap attempts against each other.
const bootstrapLockKey int64 = 726349202

var (
	// ErrAdminExists is returned when an administrator already exists.
	ErrAdminExists = errors.New("an administrator already exists; bootstrap refused")
	// ErrEmailTaken is returned when another account already uses the e-mail.
	ErrEmailTaken = errors.New("e-mail is already used by another account")

	errDatabase = errors.New("database operation failed")
)

// BootstrapFirstAdmin creates the first administrator. It refuses when any administrator exists or
// the e-mail is already used (case-insensitively). The check and the insert run in one transaction
// under a transaction-scoped advisory lock, so concurrent bootstraps produce exactly one winner.
func BootstrapFirstAdmin(ctx context.Context, db *bun.DB, rawEmail, password string) (int, error) {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return 0, err
	}
	if n := len(password); n < minBootstrapPassword || n > maxPasswordBytes {
		return 0, fmt.Errorf("password must be %d to %d bytes", minBootstrapPassword, maxPasswordBytes)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, errDatabase
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, errDatabase
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, bootstrapLockKey).Exec(ctx); err != nil {
		return 0, errDatabase
	}

	var admins, sameEmail int
	if err := tx.NewRaw(`
		SELECT count(*) FILTER (WHERE is_admin),
		       count(*) FILTER (WHERE lower(email) = lower(?))
		FROM users`, email).Scan(ctx, &admins, &sameEmail); err != nil {
		return 0, errDatabase
	}
	if admins > 0 {
		return 0, ErrAdminExists
	}
	if sameEmail > 0 {
		return 0, ErrEmailTaken
	}

	var id int
	if err := tx.NewRaw(`
		INSERT INTO users (name, email, password, is_admin, created_at, updated_at)
		VALUES (?, ?, ?, TRUE, now(), now())
		RETURNING id`, "Administrator", email, string(hash)).Scan(ctx, &id); err != nil {
		return 0, errDatabase
	}
	if err := tx.Commit(); err != nil {
		return 0, errDatabase
	}
	return id, nil
}

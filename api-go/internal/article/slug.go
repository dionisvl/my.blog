package article

import (
	"context"
	"fmt"
	"strconv"

	"github.com/gosimple/slug"
	"github.com/uptrace/bun"
)

// slugLockKey serializes every slug write: creation, generation and rename. Two posts cannot take one address.
const slugLockKey = 726349202

const (
	maxSlugBytes    = 255
	maxSlugAttempts = 1000

	// CodeSlugFromTitle is refused when a title yields no usable slug.
	CodeSlugFromTitle = "slug_from_title"
	// CodeInvalidSlug is refused when a slug breaks the format rule.
	CodeInvalidSlug = "invalid_slug"
)

// ValidSlug reports whether s is a slug the public URLs accept: lower-case latin words and digits joined by single
// hyphens, at most 255 bytes. Modular and legacy posts use the same rule.
func ValidSlug(s string) bool {
	return len(s) <= maxSlugBytes && slugRe.MatchString(s)
}

// SlugFromTitle transliterates a title into a slug candidate. The result may be empty or invalid; ValidSlug decides.
func SlugFromTitle(title string) string {
	return slug.Make(title)
}

// UniqueSlug returns the slug of a title, with -2, -3, ... appended while another post uses it. It takes the slug lock,
// so it must run in the transaction that inserts the post.
func UniqueSlug(ctx context.Context, tx bun.Tx, title string) (string, error) {
	base := SlugFromTitle(title)
	if !ValidSlug(base) {
		return "", &ValidationError{Issues: []Issue{{Path: "/title", Code: CodeSlugFromTitle,
			Message: "The title cannot form a slug."}}}
	}
	if err := lockSlugs(ctx, tx); err != nil {
		return "", err
	}
	for n := 1; n <= maxSlugAttempts; n++ {
		candidate := base
		if n > 1 {
			candidate = base + "-" + strconv.Itoa(n)
		}
		if len(candidate) > maxSlugBytes {
			break
		}
		taken, err := slugTaken(ctx, tx, candidate, 0)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return "", &ValidationError{Issues: []Issue{{Path: "/title", Code: CodeSlugFromTitle,
		Message: "No free slug was found for this title."}}}
}

// SetSlug gives an existing post a new slug, if the slug is valid and no other post has it. The caller holds the post's
// row lock in the same transaction; the slug lock is taken here, after the row lock, everywhere.
func SetSlug(ctx context.Context, tx bun.Tx, postID int64, newSlug string) error {
	if !ValidSlug(newSlug) {
		return &ValidationError{Issues: []Issue{{Path: "/slug", Code: CodeInvalidSlug,
			Message: "Slug must be lower-case latin words and digits separated by single hyphens (max 255 chars)."}}}
	}
	if err := lockSlugs(ctx, tx); err != nil {
		return err
	}
	taken, err := slugTaken(ctx, tx, newSlug, postID)
	if err != nil {
		return err
	}
	if taken {
		return &ConflictError{Code: CodeSlugTaken, Message: fmt.Sprintf("Slug %q is already used by another post.", newSlug)}
	}
	_, err = tx.NewRaw(`UPDATE posts SET slug = ? WHERE id = ?`, newSlug, postID).Exec(ctx)
	return err
}

// ChangeAnchorSlug renames a modular anchor under its row lock. The public URLs follow the stored slug; nothing is
// redirected. Legacy posts are renamed in the legacy form, not here.
func (s *Service) ChangeAnchorSlug(ctx context.Context, postID int64, newSlug string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockAnchor(ctx, tx, postID)
		if err != nil {
			return err
		}
		if !a.modular() {
			return &StateError{Message: "Only modular articles are renamed here."}
		}
		if a.Slug == newSlug {
			return nil
		}
		return SetSlug(ctx, tx, postID, newSlug)
	})
}

// requireFreeSlug refuses a slug that another post already has. It is used for an explicitly given slug.
func requireFreeSlug(ctx context.Context, tx bun.Tx, s string) error {
	if err := lockSlugs(ctx, tx); err != nil {
		return err
	}
	taken, err := slugTaken(ctx, tx, s, 0)
	if err != nil {
		return err
	}
	if taken {
		return &ConflictError{Code: CodeSlugTaken, Message: fmt.Sprintf("Slug %q is already used by another post.", s)}
	}
	return nil
}

func lockSlugs(ctx context.Context, tx bun.Tx) error {
	_, err := tx.NewRaw(`SELECT pg_advisory_xact_lock(?)`, slugLockKey).Exec(ctx)
	return err
}

// slugTaken reports whether a post other than exceptID has the slug. exceptID 0 means no post is excepted.
func slugTaken(ctx context.Context, tx bun.Tx, s string, exceptID int64) (bool, error) {
	var taken bool
	err := tx.NewRaw(`SELECT EXISTS (SELECT 1 FROM posts WHERE slug = ? AND id <> ?)`, s, exceptID).Scan(ctx, &taken)
	return taken, err
}

// Package e2e holds the CI publication fixture: the Go writer publishes one article from the shared contract example,
// and the API and Astro then read it. Without E2E_DATABASE_URL the test is skipped, so ordinary test runs never write.
package e2e

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"api-go/internal/article"
	"api-go/internal/config"
	"api-go/internal/repository"
)

const (
	fixtureSlug  = "ci-publication"
	fixtureTitle = "CI публикация"
	// The shared contract example, read from the repository root.
	fixtureFile = "../../../contracts/article-blocks/v1/fixtures/valid/cards-ru.json"
)

func TestPublishFixtureForCI(t *testing.T) {
	dsn := os.Getenv("E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("E2E_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db := repository.NewDB(config.DatabaseConfig{URL: dsn, MaxOpenConns: 2, MaxIdleConns: 1})
	t.Cleanup(func() { _ = db.Close() })

	var author int64
	require.NoError(t, db.NewRaw(`INSERT INTO users (name, email, is_admin, created_at, updated_at)
		VALUES ('CI publisher', 'ci-publisher@example.invalid', TRUE, now(), now()) RETURNING id`).Scan(ctx, &author))

	raw, err := os.ReadFile(fixtureFile)
	require.NoError(t, err)
	doc, err := article.Parse(raw)
	require.NoError(t, err)

	svc := article.NewService(db)
	id, err := svc.CreateAnchor(ctx, article.AnchorInput{Slug: fixtureSlug, PrimaryLocale: "ru",
		WorkingTitle: fixtureTitle, AuthorID: author})
	require.NoError(t, err)
	require.NoError(t, svc.SaveDraft(ctx, id, "ru", article.LocaleDraft{Title: fixtureTitle,
		Summary: "Пример публикации из CI.", Document: doc}, &author))
	require.NoError(t, svc.Publish(ctx, id, "ru"))
}

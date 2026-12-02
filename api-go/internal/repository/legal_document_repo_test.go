package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/repository"
	"api-go/internal/repository/testhelper"
)

func TestLegalDocumentRepository_FindBySlug(t *testing.T) {
	tdb := testhelper.NewTestDB(t)
	tdb.Truncate(t, "legal_documents")
	ctx := context.Background()

	_, err := tdb.SQLDB().ExecContext(ctx, `INSERT INTO legal_documents (slug, locale, title, body_md, version, updated_at) VALUES
		('privacy', 'ru', 'Политика', 'Текст', 3, '2026-12-02 12:00:00+03'),
		('privacy', 'en', 'Privacy Policy', 'Text [link](https://example.com)', 1, '2026-12-02 12:00:00+03')`)
	require.NoError(t, err)

	repo := repository.NewLegalDocumentRepository(tdb.DB)

	doc, err := repo.FindBySlug(ctx, "privacy", "ru")
	require.NoError(t, err)
	require.NotNil(t, doc)
	assert.Equal(t, "privacy", doc.Slug)
	assert.Equal(t, "ru", doc.Locale)
	assert.Equal(t, "Политика", doc.Title)
	assert.Equal(t, "Текст", doc.BodyMD)
	assert.Equal(t, 3, doc.Version)
	assert.True(t, doc.UpdatedAt.Equal(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)), "updated_at %s", doc.UpdatedAt)

	doc, err = repo.FindBySlug(ctx, "privacy", "en")
	require.NoError(t, err)
	require.NotNil(t, doc)
	assert.Equal(t, "Privacy Policy", doc.Title)

	doc, err = repo.FindBySlug(ctx, "privacy", "de")
	require.NoError(t, err)
	assert.Nil(t, doc, "unknown locale")

	doc, err = repo.FindBySlug(ctx, "offer", "en")
	require.NoError(t, err)
	assert.Nil(t, doc, "unknown slug")
}

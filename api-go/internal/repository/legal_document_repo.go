package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/uptrace/bun"

	"api-go/internal/model"
)

type LegalDocumentRepository interface {
	// FindBySlug returns nil, nil when the document does not exist in that locale.
	FindBySlug(ctx context.Context, slug, locale string) (*model.LegalDocument, error)
}

type legalDocumentRepository struct {
	db *bun.DB
}

func NewLegalDocumentRepository(db *bun.DB) LegalDocumentRepository {
	return &legalDocumentRepository{db: db}
}

func (r *legalDocumentRepository) FindBySlug(ctx context.Context, slug, locale string) (*model.LegalDocument, error) {
	doc := new(model.LegalDocument)
	err := r.db.NewSelect().
		Model(doc).
		Where("slug = ?", slug).
		Where("locale = ?", locale).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return doc, nil
}

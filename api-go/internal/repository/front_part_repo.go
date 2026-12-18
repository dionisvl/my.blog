package repository

import (
	"context"

	"github.com/uptrace/bun"

	"api-go/internal/model"
)

type FrontPartRepository interface {
	// EnabledComponents returns up to limit explicitly enabled rows in display order. Only the component key and the two
	// text fields are read; legacy columns are never selected.
	EnabledComponents(ctx context.Context, limit int) ([]model.FrontPartRow, error)
}

type frontPartRepository struct {
	db *bun.DB
}

func NewFrontPartRepository(db *bun.DB) FrontPartRepository {
	return &frontPartRepository{db: db}
}

func (r *frontPartRepository) EnabledComponents(ctx context.Context, limit int) ([]model.FrontPartRow, error) {
	var rows []model.FrontPartRow
	err := r.db.NewRaw(`SELECT component_key, COALESCE(title, '') AS title, COALESCE(preview_text, '') AS preview_text
		FROM front_parts
		WHERE component_enabled AND component_key IS NOT NULL
		ORDER BY component_position, id
		LIMIT ?`, limit).Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

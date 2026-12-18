package handler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/model"
)

// nilHomePostRepo and nilHomeCategoryRepo mimic bun leaving destination slices nil on an empty database.
type nilHomePostRepo struct {
	fakePostRepo
}

func (f *nilHomePostRepo) FindPublishedPaginated(ctx context.Context, page, perPage int) ([]model.Post, int, error) {
	return nil, 0, nil
}

func (f *nilHomePostRepo) FindFeatured(ctx context.Context, limit int) ([]model.Post, error) {
	return nil, nil
}

func (f *nilHomePostRepo) FindRecentPublished(ctx context.Context, limit int) ([]model.Post, error) {
	return nil, nil
}

type nilHomeCategoryRepo struct {
	fakeCategoryRepo
}

func (f *nilHomeCategoryRepo) FindWithPostCounts(ctx context.Context) ([]model.CategoryWithCount, error) {
	return nil, nil
}

// An empty blog renders: every collection the sidebar maps over is [] rather than null.
func TestHomeEmptyDatabaseMarshalsArrays(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewHomeHandler(&nilHomePostRepo{}, &nilHomeCategoryRepo{}, logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/home", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	for _, field := range []string{`"posts":[]`, `"featured_posts":[]`, `"recent_posts":[]`, `"categories":[]`} {
		assert.Contains(t, rec.Body.String(), field)
	}
}

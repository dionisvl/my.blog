package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/model"
)

type fakeLegalDocumentRepo struct {
	docs       map[string]*model.LegalDocument // key: slug + "/" + locale
	err        error
	lastLocale string
}

func (f *fakeLegalDocumentRepo) FindBySlug(ctx context.Context, slug, locale string) (*model.LegalDocument, error) {
	f.lastLocale = locale
	if f.err != nil {
		return nil, f.err
	}
	return f.docs[slug+"/"+locale], nil
}

func serveLegal(repo *fakeLegalDocumentRepo, target string) *httptest.ResponseRecorder {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := chi.NewRouter()
	router.Get("/api/legal/{slug}", NewLegalDocumentHandler(repo, logger).ServeHTTP)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestLegalDocumentHandler(t *testing.T) {
	updated := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	repo := &fakeLegalDocumentRepo{docs: map[string]*model.LegalDocument{
		"privacy/ru": {Slug: "privacy", Locale: "ru", Title: "Политика", BodyMD: "Текст", Version: 2, UpdatedAt: updated},
		"privacy/en": {Slug: "privacy", Locale: "en", Title: "Privacy Policy", BodyMD: "Text", Version: 1, UpdatedAt: updated},
	}}

	tests := []struct {
		name       string
		target     string
		wantStatus int
		wantLocale string
	}{
		{name: "russian", target: "/api/legal/privacy?lang=ru", wantStatus: http.StatusOK, wantLocale: "ru"},
		{name: "english", target: "/api/legal/privacy?lang=en", wantStatus: http.StatusOK, wantLocale: "en"},
		{name: "missing lang is english", target: "/api/legal/privacy", wantStatus: http.StatusOK, wantLocale: "en"},
		{name: "unknown lang is english", target: "/api/legal/privacy?lang=de", wantStatus: http.StatusOK, wantLocale: "en"},
		{name: "unknown slug", target: "/api/legal/offer?lang=ru", wantStatus: http.StatusNotFound, wantLocale: "ru"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serveLegal(repo, tt.target)

			require.Equal(t, tt.wantStatus, rec.Code)
			assert.Equal(t, tt.wantLocale, repo.lastLocale)
			if tt.wantStatus != http.StatusOK {
				return
			}

			var body map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, "privacy", body["slug"])
			assert.Equal(t, tt.wantLocale, body["locale"])
			assert.NotEmpty(t, body["title"])
			assert.NotEmpty(t, body["body_md"])
			assert.NotNil(t, body["version"])
			assert.Equal(t, "2026-12-02T09:00:00Z", body["updated_at"])
		})
	}
}

func TestLegalDocumentHandlerMissingLocaleIsNotFound(t *testing.T) {
	repo := &fakeLegalDocumentRepo{docs: map[string]*model.LegalDocument{
		"privacy/en": {Slug: "privacy", Locale: "en", Title: "Privacy Policy", BodyMD: "Text", Version: 1},
	}}

	rec := serveLegal(repo, "/api/legal/privacy?lang=ru")

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestLegalDocumentHandlerRepositoryError(t *testing.T) {
	rec := serveLegal(&fakeLegalDocumentRepo{err: errors.New("db down")}, "/api/legal/privacy?lang=en")

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "db down")
}

package handler

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"api-go/internal/model"
	"api-go/internal/repository"
)

// LegalDocumentHandler serves a legal text (e.g. the privacy policy) in the requested language.
type LegalDocumentHandler struct {
	docs   repository.LegalDocumentRepository
	logger *slog.Logger
}

func NewLegalDocumentHandler(docs repository.LegalDocumentRepository, logger *slog.Logger) *LegalDocumentHandler {
	return &LegalDocumentHandler{docs: docs, logger: logger}
}

// ServeHTTP handles GET /api/legal/{slug}?lang=ru|en; a missing or unknown lang means English.
func (h *LegalDocumentHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	locale := r.URL.Query().Get("lang")
	if !model.IsSupportedLocale(locale) {
		locale = model.LocaleEN
	}

	doc, err := h.docs.FindBySlug(r.Context(), chi.URLParam(r, "slug"), locale)
	if err != nil {
		h.logger.Error("legal document fetch failed", slog.String("error", err.Error()))
		RespondError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if doc == nil {
		RespondError(w, http.StatusNotFound, "document not found")
		return
	}
	RespondJSON(w, http.StatusOK, doc)
}

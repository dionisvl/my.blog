package handler

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"api-go/internal/model"
	"api-go/internal/repository"
)

// frontPartTimeout bounds the read, so a slow database cannot hold up a page render.
const (
	frontPartTimeout = 300 * time.Millisecond
	frontPartLimit   = 20
)

// FrontPartHandler serves the enabled page components as typed projections.
type FrontPartHandler struct {
	parts  repository.FrontPartRepository
	logger *slog.Logger
}

func NewFrontPartHandler(parts repository.FrontPartRepository, logger *slog.Logger) *FrontPartHandler {
	return &FrontPartHandler{parts: parts, logger: logger}
}

// ServeHTTP handles GET /api/front-parts. The answer is never cached, so a disabled component disappears on the next
// request. A failed or slow read answers 503, and the site renders its pages without components.
func (h *FrontPartHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), frontPartTimeout)
	defer cancel()

	w.Header().Set("Cache-Control", "no-store")
	rows, err := h.parts.EnabledComponents(ctx, frontPartLimit)
	if err != nil {
		h.logger.Warn("front parts unavailable", slog.String("error", err.Error()))
		RespondError(w, http.StatusServiceUnavailable, "front parts unavailable")
		return
	}
	RespondJSON(w, http.StatusOK, model.ProjectFrontParts(rows))
}

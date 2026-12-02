package handler

import (
	"log/slog"
	"net/http"

	"api-go/internal/model"
	"api-go/internal/repository"
)

// RandomPostHandler serves the footer's random article.
type RandomPostHandler struct {
	posts  repository.PostRepository
	logger *slog.Logger
}

func NewRandomPostHandler(posts repository.PostRepository, logger *slog.Logger) *RandomPostHandler {
	return &RandomPostHandler{posts: posts, logger: logger}
}

type randomPostResponse struct {
	Post *model.Post `json:"post"`
}

func (h *RandomPostHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	post, err := h.posts.FindRandomPublished(requestContext(r))
	if err != nil {
		h.logger.Error("random post fetch failed", slog.String("error", err.Error()))
		RespondError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	RespondJSON(w, http.StatusOK, randomPostResponse{Post: post})
}

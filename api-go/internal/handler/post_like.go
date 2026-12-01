package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"api-go/internal/repository"
)

// PostLikeHandler toggles a like per client IP: a second click within 24 hours removes it.
// No cookies: the IP comes from the trusted proxy chain (Cloudflare -> Traefik -> Astro).
type PostLikeHandler struct {
	likes  repository.PostLikeRepository
	logger *slog.Logger
}

func NewPostLikeHandler(likes repository.PostLikeRepository, logger *slog.Logger) *PostLikeHandler {
	return &PostLikeHandler{likes: likes, logger: logger}
}

type postLikeRequest struct {
	DeviceMemory *int `json:"device_memory"`
}

type postLikeResponse struct {
	Status string `json:"status"`
	Data   string `json:"data"`
}

func (h *PostLikeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	postID, err := strconv.Atoi(chi.URLParam(r, "postId"))
	if err != nil || postID <= 0 {
		RespondJSON(w, http.StatusOK, postLikeResponse{Status: "error", Data: "empty post_id"})
		return
	}

	exists, err := h.likes.PostExists(r.Context(), postID)
	if err != nil {
		h.logger.Error("post exists check failed", slog.String("error", err.Error()))
		RespondError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !exists {
		RespondJSON(w, http.StatusOK, postLikeResponse{Status: "error", Data: "post not found"})
		return
	}

	clientIP := middleware.GetClientIP(r.Context())
	if clientIP == "" {
		RespondJSON(w, http.StatusOK, postLikeResponse{Status: "error", Data: "client address unknown"})
		return
	}

	var req postLikeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		req.DeviceMemory = nil
	}
	// One like per IP: visitors behind a shared address (office, CGNAT) share it.
	liked, err := h.likes.Toggle(r.Context(), postID, clientIP, req.DeviceMemory)
	if err != nil {
		h.logger.Error("toggle like failed", slog.String("error", err.Error()))
		RespondError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	state := "unliked"
	if liked {
		state = "liked"
	}
	RespondJSON(w, http.StatusOK, postLikeResponse{Status: "ok", Data: state})
}

package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"api-go/internal/repository"
)

// PostLikeHandler toggles a like per client IP: a second click within 24 hours removes it.
// No cookies: the IP comes from the trusted proxy chain (Cloudflare -> Traefik -> Astro).
// Only HMAC-SHA256(key, IP) is stored, and the repository erases it after 24 hours.
type PostLikeHandler struct {
	likes   repository.PostLikeRepository
	hashKey []byte
	logger  *slog.Logger
}

func NewPostLikeHandler(likes repository.PostLikeRepository, hashKey []byte, logger *slog.Logger) *PostLikeHandler {
	return &PostLikeHandler{likes: likes, hashKey: hashKey, logger: logger}
}

// ipHash returns the hex HMAC-SHA256 of post ID and client IP: likes on different posts are not linkable.
func (h *PostLikeHandler) ipHash(postID int, ip string) string {
	mac := hmac.New(sha256.New, h.hashKey)
	mac.Write([]byte(strconv.Itoa(postID) + "|" + ip))
	return hex.EncodeToString(mac.Sum(nil))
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

	// One like per IP: visitors behind a shared address (office, CGNAT) share it.
	liked, err := h.likes.Toggle(r.Context(), postID, h.ipHash(postID, clientIP))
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

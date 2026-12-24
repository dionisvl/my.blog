package server

import (
	"log/slog"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"api-go/internal/config"
	"api-go/internal/handler"
	"api-go/internal/indexnow"
	mw "api-go/internal/middleware"
	"api-go/internal/model"
	"api-go/internal/repository"
)

func NewRouter(
	logger *slog.Logger,
	cfg *config.Config,
	postRepo repository.PostRepository,
	categoryRepo repository.CategoryRepository,
	tagRepo repository.TagRepository,
	aphorismRepo repository.AphorismRepository,
	commentRepo repository.CommentRepository,
	postLikeRepo repository.PostLikeRepository,
	articleRepo repository.ArticleRepository,
	legalDocumentRepo repository.LegalDocumentRepository,
	frontPartRepo repository.FrontPartRepository,
	sitemapRepo repository.SitemapRepository,
) *chi.Mux {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	if len(cfg.Server.TrustedProxies) > 0 {
		r.Use(middleware.ClientIPFromXFF(cfg.Server.TrustedProxies...))
	} else {
		r.Use(middleware.ClientIPFromRemoteAddr)
	}
	r.Use(mw.Logging(logger))
	r.Use(mw.Recovery(logger))
	r.Use(middleware.Timeout(30 * time.Second))

	if len(cfg.Server.CORSOrigins) > 0 {
		r.Use(cors.Handler(cors.Options{
			AllowedOrigins:   cfg.Server.CORSOrigins,
			AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
			AllowedHeaders:   []string{"Content-Type", "X-API-Key"},
			AllowCredentials: true,
			MaxAge:           300,
		}))
	}

	healthHandler := handler.NewHealthHandler()
	homeHandler := handler.NewHomeHandler(postRepo, categoryRepo, logger)
	randomPostHandler := handler.NewRandomPostHandler(postRepo, logger)
	postHandler := handler.NewPostHandler(postRepo, categoryRepo, aphorismRepo, logger)
	articleHandler := handler.NewArticleHandler(postRepo, articleRepo, categoryRepo, aphorismRepo, logger)
	searchHandler := handler.NewSearchHandler(postRepo, logger)
	tagHandler := handler.NewTagHandler(postRepo, tagRepo, logger)
	categoryHandler := handler.NewCategoryHandler(postRepo, categoryRepo, logger)
	contactsHandler := handler.NewContactsHandler(cfg.App.MainHost, cfg.App.ContactEmail)
	legalDocumentHandler := handler.NewLegalDocumentHandler(legalDocumentRepo, logger)
	frontPartHandler := handler.NewFrontPartHandler(frontPartRepo, logger)
	commentHandler := handler.NewCommentHandler(commentRepo, logger)
	postLikeHandler := handler.NewPostLikeHandler(postLikeRepo, []byte(cfg.Auth.LikeHashSecret), logger)
	seoHandler := handler.NewSEOHandler(cfg.Files.SeoDir, cfg.App.MainHost, cfg.App.IndexNowKey, logger, sitemapRepo)
	model.MediaBaseURL = cfg.Files.MediaBaseURL
	storageHandler := handler.NewStorageHandler(cfg.Files.StorageDir)

	r.Get("/sitemap.xml", seoHandler.Sitemap)
	r.Get("/robots.txt", seoHandler.Robots)
	r.Get("/llms.txt", seoHandler.LLMs)
	r.Get(indexnow.KeyPath, seoHandler.IndexNowKey)
	r.Handle("/storage/*", storageHandler)

	r.Route("/api", func(r chi.Router) {
		r.Get("/health", healthHandler.ServeHTTP)

		r.Group(func(r chi.Router) {
			r.Use(mw.APIKeyAuth(cfg.Auth.APIKey))

			r.Get("/", homeHandler.ServeHTTP)
			r.Get("/random-post", randomPostHandler.ServeHTTP)
			r.Get("/post/{slug}", postHandler.ServeHTTP)
			r.Get("/post/{slug}/resolve", articleHandler.Resolve)
			r.Get("/post/{slug}/locale/{locale}", articleHandler.Locale)
			r.Get("/search", searchHandler.ServeHTTP)
			r.Get("/tag/{slug}", tagHandler.ServeHTTP)
			r.Get("/category/{slug}", categoryHandler.ServeHTTP)
			r.Get("/contacts", contactsHandler.ServeHTTP)
			r.Get("/legal/{slug}", legalDocumentHandler.ServeHTTP)
			r.Get("/front-parts", frontPartHandler.ServeHTTP)
			r.Post("/comment", commentHandler.ServeHTTP)
			r.Post("/postlike/{postId}", postLikeHandler.ServeHTTP)
		})
	})

	return r
}

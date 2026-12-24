// Command admin serves the administrator sign-in or creates the first administrator.
// It runs only when invoked explicitly and never migrates the database.
//
//	DATABASE_URL=... ADMIN_ORIGINS=https://admin.example.com admin serve
//	DATABASE_URL=... ADMIN_BOOTSTRAP_EMAIL=... admin bootstrap-first-admin < password.txt
//
// serve also needs the media settings (internal/media/config.go): MEDIA_DRIVER=local with MEDIA_LOCAL_PUBLIC_DIR and
// MEDIA_LOCAL_PRIVATE_DIR, or MEDIA_DRIVER=s3 with the MEDIA_S3_* variables; and MEDIA_BASE_URL. None has a default.
// With INDEXNOW_KEY and MAIN_HOST set, serve announces changed public pages to search engines.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"

	"api-go/internal/admin"
	"api-go/internal/indexnow"
	"api-go/internal/media"
)

const (
	envDatabaseURL    = "DATABASE_URL"
	envOrigins        = "ADMIN_ORIGINS"
	envListen         = "ADMIN_LISTEN"
	envBootstrapEmail = "ADMIN_BOOTSTRAP_EMAIL"
	envMainHost       = "MAIN_HOST"
	envIndexNowKey    = "INDEXNOW_KEY"
	defaultListen     = "127.0.0.1:8082"
)

var errUsage = errors.New("usage: admin serve | admin bootstrap-first-admin")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, logger); err != nil {
		logger.Error("admin failed", slog.String("reason", err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, out io.Writer, logger *slog.Logger) error {
	if len(args) != 1 || (args[0] != "serve" && args[0] != "bootstrap-first-admin") {
		return errUsage
	}

	db, err := openDB(ctx, getenv(envDatabaseURL))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if args[0] == "bootstrap-first-admin" {
		password, err := admin.ReadPassword(stdin)
		if err != nil {
			return err
		}
		id, err := admin.BootstrapFirstAdmin(ctx, db, getenv(envBootstrapEmail), password)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "first administrator created (id %d)\n", id)
		return err
	}

	origins, err := admin.ParseOrigins(getenv(envOrigins))
	if err != nil {
		return err
	}
	mediaCfg, err := media.ConfigFromEnv(getenv)
	if err != nil {
		return err
	}
	mediaSvc, err := mediaCfg.Open()
	if err != nil {
		return err
	}
	handler, err := admin.NewServer(db, origins, logger, mediaSvc,
		indexnow.New(getenv(envIndexNowKey), getenv(envMainHost), logger))
	if err != nil {
		return err
	}

	listen := getenv(envListen)
	if listen == "" {
		listen = defaultListen
	}
	srv := &http.Server{
		Addr:              listen,
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()
	logger.Info("admin listening", slog.String("addr", listen))

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// openDB connects without panicking on a malformed URL. Errors never contain the URL.
func openDB(ctx context.Context, dsn string) (*bun.DB, error) {
	if dsn == "" {
		return nil, errors.New(envDatabaseURL + " is not set")
	}
	connector, err := pgdriver.Driver{}.OpenConnector(dsn)
	if err != nil {
		return nil, errors.New(envDatabaseURL + " is invalid")
	}
	sqldb := sql.OpenDB(connector)
	sqldb.SetMaxOpenConns(5)
	db := bun.NewDB(sqldb, pgdialect.New())
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, errors.New("database unreachable")
	}
	return db, nil
}

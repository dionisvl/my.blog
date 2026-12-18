# api-go

Go backend of the blog: two binaries from one module.

- `cmd/api` — JSON API for the Astro site, `/storage/*`, `/sitemap.xml`, `/robots.txt`, `/llms.txt`.
  It applies pending database migrations at start.
- `cmd/admin` — the admin panel under `/admin`.

## Stack

chi, bun with `pgdriver` (PostgreSQL 18), goose migrations, `log/slog`, viper config,
testify and testcontainers-go.

## Database

Migrations live in `migrations/` and are embedded in the API binary. They contain the schema only; content such as
legal documents is data and lives in the database and its backups.

## SEO

The sitemap is generated from the database on each request: home, contacts, categories and tags with public posts,
legacy posts, and every published locale of a modular article with hreflang. `robots.txt` is generated too. Both are
self-referencing on the `www.` mirror. `llms.txt` is site content: put it into `SEO_DIR` (outside Git); without it the
route answers 404.

## Media

The admin re-encodes covers to WebP and keeps originals privately (local disk or S3). Build and test with the
`nodynamic` tag, which keeps the image codecs statically linked:

```bash
CGO_ENABLED=0 go build -tags nodynamic ./cmd/admin
```

## Configuration

`config.yaml` holds the defaults; environment variables override them. See `.env.example` and `internal/config`.

## Running and tests

```bash
make up        # from the repo root: the whole stack
make test-go   # all Go tests; needs Docker for testcontainers
```

## Project structure

```
cmd/api, cmd/admin   entry points
migrations/          goose SQL migrations (embedded)
internal/
  admin/             admin handlers, templates, assets
  article/           modular article service (drafts, publishing, slugs, sanitizing)
  media/             image pipeline and storage drivers
  config/ model/ repository/ handler/ middleware/ server/
```

<div align="center">

# Blog Platform — Go API + Go Admin + Astro Frontend

[![CI](https://github.com/dionisvl/my.blog/actions/workflows/ci.yml/badge.svg)](https://github.com/dionisvl/my.blog/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Astro](https://img.shields.io/badge/Astro-7-BC52EE?logo=astro&logoColor=white)](https://astro.build)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18-4169E1?logo=postgresql&logoColor=white)](https://postgresql.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

</div>

A multilingual blog. Astro renders the public site server-side from a Go REST API, a Go admin panel edits the
content, and Traefik routes between them by path on one domain.

## Architecture

```
                          ┌──────────────┐
   HTTPS ────────────────▶│   Traefik    │  TLS (Let's Encrypt)
                          └──────┬───────┘  routes by host + path
              ┌──────────────────┼──────────────────┐
              ▼                  ▼                  ▼
           /admin       /storage, /sitemap.xml   everything else
              │          /robots.txt, /llms.txt         │
       ┌──────▼──────┐    ┌──────▼──────┐        ┌───────▼───────┐
       │    admin    │    │   api-go    │◀───────│  Astro (SSR)  │
       │  Go, chi    │    │  chi + bun  │  REST  │   Node 26     │
       └──────┬──────┘    └──────┬──────┘        └───────────────┘
              └────────┬─────────┘
                       ▼
                ┌─────────────┐
                │ PostgreSQL  │
                └─────────────┘
```

Astro never touches the database: it calls `api-go` over the internal Docker network with an API key, so the browser
never sees the key. The API applies pending migrations at start.

## Services

| Directory         | Role                                                    | Details                            |
| ----------------- | ------------------------------------------------------- | ---------------------------------- |
| `api-go/`         | Public REST API and the admin panel (two binaries)      | [Readme](api-go/Readme.md)         |
| `frontend-astro/` | SSR public site: Astro 7, Node adapter, Tailwind CSS v4 | [Readme](frontend-astro/Readme.md) |

Articles are stored as typed blocks validated against a shared [JSON contract](contracts/article-blocks/v1/CONTRACT.md).

## Quick start

```bash
cp .env.example .env
cp api-go/.env.example api-go/.env
cp frontend-astro/.env.example frontend-astro/.env
make up
```

Create the first administrator:

```bash
docker compose -f compose.yml -f compose.override.dev.yaml run --rm admin admin bootstrap-first-admin
```

## Commands

```bash
make up         # start the dev stack
make down       # stop it
make build      # rebuild and start
make test-go    # Go tests (testcontainers starts its own PostgreSQL)
```

## Tests and CI

- **Go:** repository and handler tests against a real PostgreSQL started by testcontainers-go.
- **Astro:** `node --test` unit tests, lint, format and `astro check`.
- **Publication chain:** CI starts the API on an empty database, publishes an article with the Go publisher and
  checks the API answer and the rendered Astro page.

## Deployment

```bash
docker compose -f compose.yml -f compose.override.prod.yaml up -d --build
```

Image versions are pinned in `.env`.

## License

MIT — see [LICENSE](LICENSE).

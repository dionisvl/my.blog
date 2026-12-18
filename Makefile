-include .env

COMPOSE_DEV=docker compose -f compose.yml -f compose.override.dev.yaml
COMPOSE_PROD=docker compose -f compose.yml -f compose.override.prod.yaml
MONITORING=.devops/monitoring/docker-compose.monitoring

.PHONY: up up-prod down build rebuild astro-build-local \
	admin-assets test-go vet-go monitoring-up monitoring-up-prod monitoring-down

# Stack. The API applies pending migrations at start.
up:
	$(COMPOSE_DEV) up -d
up-prod:
	$(COMPOSE_PROD) up -d
down:
	$(COMPOSE_DEV) down -t 0 --remove-orphans
build:
	$(COMPOSE_DEV) up --build -d
rebuild:
	$(COMPOSE_DEV) down -t 0 && $(COMPOSE_DEV) up --build

astro-build-local:
	$(COMPOSE_DEV) stop astro-frontend
	$(COMPOSE_DEV) run --rm \
		--env-from-file ./frontend-astro/.env \
		-p 4321:4321 \
		astro-frontend \
		sh -c "pnpm install --frozen-lockfile --store-dir /pnpm/store && pnpm build && node dist/server/entry.mjs"

# The admin binary embeds assets/vendor, so the assets are built before any Go build, test, vet or lint.
admin-assets:
	cd api-go/internal/admin && npm ci --ignore-scripts && npm run build

# Go checks run on the host; testcontainers starts its own PostgreSQL. The nodynamic tag matches the images.
test-go: admin-assets
	cd api-go && GOTOOLCHAIN=auto go test -tags nodynamic -count=1 ./...
vet-go: admin-assets
	cd api-go && GOTOOLCHAIN=auto go vet -tags nodynamic ./...

# Monitoring stack
monitoring-up:
	docker compose -f compose.yml -f $(MONITORING).yml -f $(MONITORING).traefik-dev.yml up -d
monitoring-up-prod:
	$(COMPOSE_PROD) -f $(MONITORING).yml -f $(MONITORING).traefik-prod.yml up -d
monitoring-down:
	docker compose -f compose.yml -f $(MONITORING).yml down
